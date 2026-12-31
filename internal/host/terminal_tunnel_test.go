package host

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/terminal"
	"lanremote/internal/tunnel"
)

func TestToolsPolicyDefaultsPersistenceAndIsolationFromAccessJSON(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, toolsPolicyFileName)

	// Fresh store starts with AllowTerminal=false, AllowTunnel=true.
	store := newToolsPolicyStoreAt(policyPath)
	got := store.read()
	if got.AllowTerminal || !got.AllowTunnel {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	// Update and reload from disk.
	enableTerm := true
	disableTun := false
	updated, err := store.update(&ToolsPolicyChange{
		AllowTerminal: &enableTerm,
		AllowTunnel:   &disableTun,
	})
	if err != nil {
		t.Fatalf("update tools policy: %v", err)
	}
	if !updated.AllowTerminal || updated.AllowTunnel {
		t.Fatalf("unexpected updated policy: %+v", updated)
	}

	reloaded := newToolsPolicyStoreAt(policyPath).read()
	if reloaded != updated {
		t.Fatalf("reloaded policy = %+v, want %+v", reloaded, updated)
	}

	// Verify access.json is untouched and still parses cleanly.
	if _, err := os.Stat(filepath.Join(dir, "access.json")); !os.IsNotExist(err) {
		t.Fatalf("tools policy must never touch access.json (err=%v)", err)
	}
}

func TestHandleTerminalAuthPolicyUpgradeAndTLSStream(t *testing.T) {
	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := newToolsPolicyStoreAt(filepath.Join(t.TempDir(), toolsPolicyFileName))
	h := &host{
		ctx:    ctx,
		invite: invite,
		options: Options{
			toolsPolicy: store,
		},
	}

	// 1. Restricted host rejects with 403.
	restricted := &host{ctx: ctx, invite: invite, options: Options{restrictedHost: true, toolsPolicy: store}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, terminal.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	restricted.handleTerminal(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted host status = %d, want 403", rec.Code)
	}

	// 2. Unauthorized caller rejects with 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, terminal.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer wrong")
	h.handleTerminal(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec.Code)
	}

	// 3. Default allowTerminal=false rejects with 403 and exact Chinese guidance.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, terminal.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	h.handleTerminal(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled terminal status = %d, want 403", rec.Code)
	}
	var errPayload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errPayload); err != nil {
		t.Fatalf("decode error json: %v", err)
	}
	if errPayload.Error != errRemoteTerminalDisabled {
		t.Fatalf("disabled error = %q, want %q", errPayload.Error, errRemoteTerminalDisabled)
	}

	// 4. Enable allowTerminal; missing Upgrade header rejects with 426.
	enable := true
	if _, err := store.update(&ToolsPolicyChange{AllowTerminal: &enable}); err != nil {
		t.Fatalf("enable terminal: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, terminal.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	h.handleTerminal(rec, req)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("missing upgrade status = %d, want 426", rec.Code)
	}

	// 5. Full TLS 1.3 HTTP/1.1 hijacked PTY round-trip via terminal.DialStream.
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+terminal.StreamPath, h.handleTerminal)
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

	var (
		mu     sync.Mutex
		outBuf bytes.Buffer
	)
	client, err := terminal.DialStream(ctx, liveInvite, terminal.ClientOptions{
		Cols:              100,
		Rows:              30,
		HeartbeatInterval: 200 * time.Millisecond,
		HeartbeatTimeout:  3 * time.Second,
		OnStdout: func(chunk []byte) {
			mu.Lock()
			outBuf.Write(chunk)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("terminal.DialStream: %v", err)
	}

	if err := client.SendInput([]byte("echo LINZHUO_HOST_TERM_OK\r\n")); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	deadline := time.Now().Add(12 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		mu.Lock()
		text := outBuf.String()
		mu.Unlock()
		if strings.Contains(text, "LINZHUO_HOST_TERM_OK") {
			found = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !found {
		mu.Lock()
		got := outBuf.String()
		mu.Unlock()
		t.Fatalf("expected LINZHUO_HOST_TERM_OK in output, got %q", got)
	}
	_ = client.Close()
	select {
	case <-client.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("terminal client hung after Close()")
	}
}

func TestHandleTunnelSecurityPolicyAndTLSProxy(t *testing.T) {
	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start a local echo server on 127.0.0.1 to act as a remote host service.
	echoLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	echoPort := uint16(echoLn.Addr().(*net.TCPAddr).Port)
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

	store := newToolsPolicyStoreAt(filepath.Join(t.TempDir(), toolsPolicyFileName))
	h := &host{
		ctx:    ctx,
		invite: invite,
		options: Options{
			toolsPolicy:        store,
			tunnelBlockedPorts: []uint16{55555},
		},
	}

	// 1. Restricted host rejects with 403.
	restricted := &host{ctx: ctx, invite: invite, options: Options{restrictedHost: true, toolsPolicy: store}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, tunnel.ConnectPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	restricted.handleTunnel(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted status = %d, want 403", rec.Code)
	}

	// 2. Bad token rejects with 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, tunnel.ConnectPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer invalid")
	h.handleTunnel(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec.Code)
	}

	// 3. Invalid port header rejects with 400.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, tunnel.ConnectPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(tunnel.PortHeader, "not-a-port")
	h.handleTunnel(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid port status = %d, want 400", rec.Code)
	}

	// 4. Blocked Linzhuo MCP port (48738), desktop UI port (48733), and caller-blocked port reject with 403.
	for _, blocked := range []string{"48738", "48733", "55555"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, tunnel.ConnectPath, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+invite.Token)
		req.Header.Set(tunnel.PortHeader, blocked)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", tunnel.UpgradeHeaderValue)
		h.handleTunnel(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("blocked port %s status = %d, want 403", blocked, rec.Code)
		}
	}

	// 5. Disabling AllowTunnel rejects with 403.
	disable := false
	if _, err := store.update(&ToolsPolicyChange{AllowTunnel: &disable}); err != nil {
		t.Fatalf("disable tunnel: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, tunnel.ConnectPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(tunnel.PortHeader, "8188")
	h.handleTunnel(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled tunnel status = %d, want 403", rec.Code)
	}

	// 6. Re-enable and run full TLS 1.3 tunnel proxy round-trip!
	enable := true
	if _, err := store.update(&ToolsPolicyChange{AllowTunnel: &enable}); err != nil {
		t.Fatalf("enable tunnel: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+tunnel.ConnectPath, h.handleTunnel)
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

	tunConn, err := tunnel.DialTunnel(ctx, liveInvite, echoPort)
	if err != nil {
		t.Fatalf("DialTunnel: %v", err)
	}
	want := []byte("HELLO_ENCRYPTED_TUNNEL_TCP")
	if _, err := tunConn.Write(want); err != nil {
		_ = tunConn.Close()
		t.Fatalf("Write tunnel: %v", err)
	}
	_ = tunnel.CloseWriteConn(tunConn)
	got, err := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if err != nil {
		t.Fatalf("ReadAll tunnel: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("tunnel echo mismatch: got %q, want %q", string(got), string(want))
	}
}
