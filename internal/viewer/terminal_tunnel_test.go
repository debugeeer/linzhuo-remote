package viewer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/terminal"
	"lanremote/internal/tunnel"
)

func TestViewerToolsPolicyTerminalAndTunnelsEndToEnd(t *testing.T) {
	isolateDesktopProfile(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Start a mock remote host supporting /terminal/stream (with toggleable allowTerminal)
	//    and /tunnel/connect (pointing to a local echo server).
	echoLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen echo: %v", err)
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

	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	allowRemoteTerm := false

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("POST "+terminal.StreamPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+invite.Token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		if !allowRemoteTerm {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"被控端未开启「允许远程终端」，请先在对方设置 → 被控中开启"}`))
			return
		}
		hj, _ := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		_ = conn.SetDeadline(time.Time{})
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: " + terminal.UpgradeHeaderValue + "\r\nConnection: Upgrade\r\nContent-Type: " + terminal.ContentTypeNDJSON + "\r\n\r\n")
		if err := rw.Flush(); err != nil {
			_ = conn.Close()
			return
		}
		_ = terminal.ServeStream(ctx, conn, rw, terminal.ServeOptions{ReadTimeout: 10 * time.Second})
	})
	remoteMux.HandleFunc("POST "+tunnel.ConnectPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+invite.Token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		port, err := tunnel.ParseTargetPort(r.Header.Get(tunnel.PortHeader))
		if err != nil {
			http.Error(w, `{"error":"bad port"}`, http.StatusBadRequest)
			return
		}
		targetConn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
		if err != nil {
			http.Error(w, `{"error":"dial failed"}`, http.StatusBadGateway)
			return
		}
		hj, _ := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			_ = targetConn.Close()
			return
		}
		_ = conn.SetDeadline(time.Time{})
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: " + tunnel.UpgradeHeaderValue + "\r\nConnection: Upgrade\r\n\r\n")
		if err := rw.Flush(); err != nil {
			_ = conn.Close()
			_ = targetConn.Close()
			return
		}
		tunnel.ProxyBidirectional(ctx, rw.Reader, conn, targetConn, nil, nil)
	})

	remoteTS := httptest.NewUnstartedServer(remoteMux)
	remoteTS.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	remoteTS.StartTLS()
	defer remoteTS.Close()

	liveInvite, err := invite.WithEndpoint(remoteTS.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	devID := hex.EncodeToString(invite.Fingerprint[:])[:12]

	// 2. Start local desktopEndpoints wired to the mock remote peer.
	dHost := host.NewDesktop(ctx)
	defer dHost.Close()

	resolveFn := func(id string) (pairing.Invite, bool) {
		if strings.EqualFold(id, devID) {
			return liveInvite, true
		}
		return pairing.Invite{}, false
	}
	listFn := func() []host.HubSyncPeerInfo {
		return []host.HubSyncPeerInfo{{
			ID:             devID,
			FullID:         hex.EncodeToString(invite.Fingerprint[:]),
			Name:           "Lab-PC",
			OS:             "windows",
			Address:        liveInvite.Authority(),
			Online:         true,
			HasOwnerInvite: true,
		}}
	}

	cfgDir := t.TempDir()
	desktop := &desktopEndpoints{
		key:      "viewer-test-desktop-key-0123456789",
		host:     dHost,
		terminal: newTerminalManagerWithOptions(ctx, dHost, terminalManagerOptions{configDir: cfgDir, resolveInvite: resolveFn, listPeers: listFn}),
		tunnels:  newTunnelEndpointsWithOptions(ctx, dHost, tunnelEndpointsOptions{configDir: cfgDir, resolveInvite: resolveFn, listPeers: listFn}),
	}
	defer desktop.tunnels.Close()
	defer desktop.terminal.Close()

	server, listener, origin, err := localServer(0, desktop)
	if err != nil {
		t.Fatalf("localServer: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- serveLocal(ctx, server, listener) }()
	defer func() {
		cancel()
		<-done
	}()

	doReq := func(method, path, body string) *http.Response {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, origin+path, r)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-LanRemote-Desktop", desktop.key)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 3. Verify GET/POST /api/host/tools-policy defaults and updates.
	resp := doReq(http.MethodGet, "/api/host/tools-policy", "")
	var policy host.ToolsPolicy
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&policy) != nil {
		t.Fatalf("GET tools-policy failed: %d", resp.StatusCode)
	}
	resp.Body.Close()
	if policy.AllowTerminal || !policy.AllowTunnel {
		t.Fatalf("unexpected default tools policy: %+v", policy)
	}

	resp = doReq(http.MethodPost, "/api/host/tools-policy", `{"allowTerminal":true,"allowTunnel":false}`)
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&policy) != nil {
		t.Fatalf("POST tools-policy failed: %d", resp.StatusCode)
	}
	resp.Body.Close()
	if !policy.AllowTerminal || policy.AllowTunnel {
		t.Fatalf("unexpected updated tools policy: %+v", policy)
	}

	// 4. Verify POST /api/terminal/open returns 403 terminal_disabled when remote host has it off.
	resp = doReq(http.MethodPost, "/api/terminal/open", fmt.Sprintf(`{"deviceId":%q,"cols":100,"rows":30}`, devID))
	var disabledBody struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&disabledBody)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || disabledBody.Code != "terminal_disabled" {
		t.Fatalf("disabled remote terminal: status=%d body=%+v", resp.StatusCode, disabledBody)
	}

	// 5. Enable remote terminal and test open -> SSE events -> input -> resize -> close!
	allowRemoteTerm = true
	resp = doReq(http.MethodPost, "/api/terminal/open", fmt.Sprintf(`{"deviceId":%q,"cols":90,"rows":25}`, devID))
	var opened struct {
		SessionID  string `json:"sessionId"`
		DeviceName string `json:"deviceName"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&opened) != nil || opened.SessionID == "" {
		t.Fatalf("open terminal failed: status=%d body=%+v", resp.StatusCode, opened)
	}
	resp.Body.Close()

	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, origin+"/api/terminal/events?id="+opened.SessionID, nil)
	sseReq.Header.Set("Origin", origin)
	sseReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sseReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE connect failed: err=%v resp=%v", err, sseResp)
	}
	defer sseResp.Body.Close()

	markerFound := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		scanner.Buffer(make([]byte, 64<<10), 256<<10)
		var acc strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev terminalSSEEvent
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) == nil && ev.Type == "stdout" {
				acc.WriteString(ev.Data)
				if strings.Contains(acc.String(), "LINZHUO_VIEWER_SSE_OK") {
					close(markerFound)
					return
				}
			}
		}
	}()

	resp = doReq(http.MethodPost, "/api/terminal/resize", fmt.Sprintf(`{"id":%q,"cols":100,"rows":30}`, opened.SessionID))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resize failed: %d", resp.StatusCode)
	}

	resp = doReq(http.MethodPost, "/api/terminal/input", fmt.Sprintf(`{"id":%q,"data":"echo LINZHUO_VIEWER_SSE_OK\r\n"}`, opened.SessionID))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("input failed: %d", resp.StatusCode)
	}

	select {
	case <-markerFound:
	case <-time.After(12 * time.Second):
		t.Fatal("timed out waiting for LINZHUO_VIEWER_SSE_OK over SSE")
	}

	resp = doReq(http.MethodPost, "/api/terminal/close", fmt.Sprintf(`{"id":%q}`, opened.SessionID))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close failed: %d", resp.StatusCode)
	}
	sseCancel()

	// 6. Verify /api/tunnels create -> TCP echo proxy -> toggle -> delete!
	freeLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	localPort := freeLn.Addr().(*net.TCPAddr).Port
	_ = freeLn.Close()

	resp = doReq(http.MethodPost, "/api/tunnels", fmt.Sprintf(
		`{"deviceId":%q,"label":"ComfyUI","localPort":%d,"remotePort":%d}`,
		devID, localPort, echoPort,
	))
	var tunResp TunnelsResponse
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&tunResp) != nil || tunResp.Rule == nil {
		t.Fatalf("POST /api/tunnels failed: status=%d resp=%+v", resp.StatusCode, tunResp)
	}
	resp.Body.Close()

	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local forwarded port: %v", err)
	}
	want := []byte("VIEWER_TUNNEL_ROUNDTRIP")
	_, _ = conn.Write(want)
	_ = tunnel.CloseWriteConn(conn)
	got, _ := io.ReadAll(conn)
	_ = conn.Close()
	if !bytes.Equal(got, want) {
		t.Fatalf("tunnel payload = %q, want %q", string(got), string(want))
	}

	resp = doReq(http.MethodPost, "/api/tunnels/toggle", fmt.Sprintf(`{"id":%q,"enabled":false}`, tunResp.Rule.ID))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle tunnel failed: %d", resp.StatusCode)
	}

	resp = doReq(http.MethodDelete, "/api/tunnels?id="+tunResp.Rule.ID, "")
	var delResp TunnelsResponse
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&delResp) != nil {
		t.Fatalf("DELETE /api/tunnels failed: status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	if len(delResp.Rules) != 0 {
		t.Fatalf("expected 0 rules after DELETE, got %d", len(delResp.Rules))
	}
}
