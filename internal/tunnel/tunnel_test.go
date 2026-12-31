package tunnel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func TestPortValidationAndBlockedPorts(t *testing.T) {
	if p, err := ParseTargetPort("8188"); err != nil || p != 8188 {
		t.Fatalf("ParseTargetPort(8188) = (%d, %v)", p, err)
	}
	for _, bad := range []string{"", "0", "-1", "65536", "abc", "+80", "8080a"} {
		if _, err := ParseTargetPort(bad); err == nil {
			t.Fatalf("expected error for invalid port %q", bad)
		}
	}
	if !IsBlockedTargetPort(BlockedLocalMCPPort, nil) {
		t.Fatal("expected 48738 MCP bridge port to be blocked")
	}
	if !IsBlockedTargetPort(BlockedDesktopUIPort, nil) {
		t.Fatal("expected 48733 desktop UI port to be blocked")
	}
	if !IsBlockedTargetPort(9999, []uint16{9999}) {
		t.Fatal("expected extra blocked port to be blocked")
	}
	if IsBlockedTargetPort(8188, nil) {
		t.Fatal("expected 8188 ComfyUI port to be allowed")
	}
}

func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestManagerValidationPersistenceAndEncryptedProxy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start a mock remote loopback echo service (representing e.g. ComfyUI / Ollama).
	echoLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen echo server: %v", err)
	}
	defer echoLn.Close()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			c, err := echoLn.AcceptTCP()
			if err != nil {
				return
			}
			go func(conn *net.TCPConn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Start a mock TLS 1.3 host server speaking POST /tunnel/connect.
	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ConnectPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+invite.Token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		port, err := ParseTargetPort(r.Header.Get(PortHeader))
		if err != nil {
			http.Error(w, `{"error":"bad port"}`, http.StatusBadRequest)
			return
		}
		targetConn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
		if err != nil {
			http.Error(w, `{"error":"dial failed"}`, http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = targetConn.Close()
			http.Error(w, `{"error":"no hijack"}`, http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			_ = targetConn.Close()
			return
		}
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: " + UpgradeHeaderValue + "\r\nConnection: Upgrade\r\n\r\n")
		if err := rw.Flush(); err != nil {
			_ = conn.Close()
			_ = targetConn.Close()
			return
		}
		ProxyBidirectional(ctx, rw.Reader, conn, targetConn, nil, nil)
	})

	ts := httptest.NewUnstartedServer(mux)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	ts.StartTLS()
	defer ts.Close()

	liveInvite, err := invite.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	devID := hex.EncodeToString(invite.Fingerprint[:])[:12]

	cfgDir := t.TempDir()
	mgr := NewManager(ctx, ManagerOptions{
		ConfigDir: cfgDir,
		ResolveInvite: func(id string) (pairing.Invite, bool) {
			if strings.EqualFold(id, devID) {
				return liveInvite, true
			}
			return pairing.Invite{}, false
		},
	})
	defer mgr.Close()

	// Validation checks.
	if _, err := mgr.Create(CreateRequest{DeviceID: devID, LocalPort: 80, RemotePort: echoPort}); err == nil {
		t.Fatal("expected localPort < 1024 to be rejected")
	}
	if _, err := mgr.Create(CreateRequest{DeviceID: devID, LocalPort: freeLocalPort(t), RemotePort: int(BlockedLocalMCPPort)}); err == nil {
		t.Fatal("expected blocked remote port 48738 to be rejected")
	}

	localPort := freeLocalPort(t)
	created, err := mgr.Create(CreateRequest{
		DeviceID:   devID,
		DeviceName: "Studio-PC",
		Label:      "EchoService",
		LocalPort:  localPort,
		RemotePort: echoPort,
	})
	if err != nil {
		t.Fatalf("Create rule: %v", err)
	}
	if !created.Listening || !created.Enabled {
		t.Fatalf("expected created rule to be listening, got %+v", created)
	}

	// Duplicate localPort must be rejected.
	if _, err := mgr.Create(CreateRequest{
		DeviceID:   devID,
		LocalPort:  localPort,
		RemotePort: echoPort,
	}); err == nil {
		t.Fatal("expected duplicate localPort to be rejected")
	}

	// Verify tunnels.json contains zero secrets/tokens.
	rawSaved, err := os.ReadFile(filepath.Join(cfgDir, ConfigFileName))
	if err != nil {
		t.Fatalf("read tunnels.json: %v", err)
	}
	if strings.Contains(string(rawSaved), invite.Token) || strings.Contains(string(rawSaved), "lanremote://") {
		t.Fatalf("tunnels.json leaked secret material: %s", string(rawSaved))
	}

	// Connect to local 127.0.0.1:<localPort> and verify end-to-end encrypted echo!
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local tunnel listener: %v", err)
	}
	payload := []byte("LINZHUO_TUNNEL_PAYLOAD_1234567890")
	if _, err := conn.Write(payload); err != nil {
		_ = conn.Close()
		t.Fatalf("write payload: %v", err)
	}
	_ = CloseWriteConn(conn)
	got, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo mismatch: got %q, want %q", string(got), string(payload))
	}

	// Verify traffic counters updated cleanly.
	deadline := time.Now().Add(2 * time.Second)
	var snap RuleStatus
	for time.Now().Before(deadline) {
		list := mgr.List()
		if len(list) == 1 && list[0].BytesIn >= int64(len(payload)) && list[0].BytesOut >= int64(len(payload)) && list[0].ActiveConns == 0 {
			snap = list[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap.BytesIn < int64(len(payload)) || snap.BytesOut < int64(len(payload)) {
		t.Fatalf("expected traffic counters >= %d, got %+v", len(payload), snap)
	}

	// Toggle off stops listener; toggle on resumes listener.
	stopped, err := mgr.Toggle(created.ID, false)
	if err != nil || stopped.Listening || stopped.Enabled {
		t.Fatalf("Toggle(false) = (%+v, %v)", stopped, err)
	}
	if c, dialErr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", localPort), 250*time.Millisecond); dialErr == nil {
		_ = c.Close()
		t.Fatal("expected local port to stop listening after Toggle(false)")
	}

	resumed, err := mgr.Toggle(created.ID, true)
	if err != nil || !resumed.Listening || !resumed.Enabled {
		t.Fatalf("Toggle(true) = (%+v, %v)", resumed, err)
	}

	// Delete stops listener and removes persistence entry.
	if err := mgr.Delete(created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("expected 0 rules after Delete, got %d", len(mgr.List()))
	}
}
