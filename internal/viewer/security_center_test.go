package viewer

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/tunnel"
)

func newTestSecurityDesktop(t *testing.T) (*desktopEndpoints, *http.Server, string, *atomic.Int32) {
	t.Helper()
	isolateDesktopProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	dHost := host.NewDesktop(ctx)
	t.Cleanup(func() { dHost.Close() })

	var lockCalls atomic.Int32
	// CRITICAL: always inject a mock lock function so tests NEVER lock the workstation.
	dHost.SetLockScreenFunc(func(serviceMode bool) error {
		lockCalls.Add(1)
		return nil
	})

	cfgDir := t.TempDir()
	hub := newHubManagerWithOptions(ctx, dHost, hubManagerOptions{configDir: cfgDir})
	t.Cleanup(func() { hub.Close() })

	tunnels := newTunnelEndpointsWithOptions(ctx, dHost, tunnelEndpointsOptions{
		configDir: cfgDir,
		resolveInvite: func(deviceID string) (pairing.Invite, bool) {
			return pairing.Invite{}, false
		},
		dialFn: func(ctx context.Context, inv pairing.Invite, remotePort uint16) (net.Conn, error) {
			return nil, errors.New("not dialed in test")
		},
	})
	t.Cleanup(func() { tunnels.Close() })

	termMgr := newTerminalManagerWithOptions(ctx, dHost, terminalManagerOptions{configDir: cfgDir})
	t.Cleanup(func() { termMgr.Close() })

	d := &desktopEndpoints{
		key:      "test-security-desktop-key",
		host:     dHost,
		hub:      hub,
		tunnels:  tunnels,
		terminal: termMgr,
	}
	server, listener, origin, err := localServer(0, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return d, server, origin, &lockCalls
}

func findFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestSecurityCenterAuthEnforcement(t *testing.T) {
	d, server, origin, lockCalls := newTestSecurityDesktop(t)

	cases := []struct {
		name, method, path, key, reqOrigin, fetchSite, body string
		want                                                int
	}{
		{"overview missing key", http.MethodGet, "/api/security/overview", "", origin, "same-origin", "", http.StatusForbidden},
		{"overview wrong key", http.MethodGet, "/api/security/overview", "wrong-key", origin, "same-origin", "", http.StatusForbidden},
		{"overview cross-origin", http.MethodGet, "/api/security/overview", d.key, "https://evil.example", "same-origin", "", http.StatusForbidden},
		{"overview cross-site", http.MethodGet, "/api/security/overview", d.key, origin, "cross-site", "", http.StatusForbidden},
		{"overview authorized", http.MethodGet, "/api/security/overview", d.key, origin, "same-origin", "", http.StatusOK},
		{"revoke missing key", http.MethodPost, "/api/security/revoke-peer", "", origin, "same-origin", `{"id":"aaaaaaaaaaaa"}`, http.StatusForbidden},
		{"revoke cross-origin", http.MethodPost, "/api/security/revoke-peer", d.key, "https://evil.example", "same-origin", `{"id":"aaaaaaaaaaaa"}`, http.StatusForbidden},
		{"lockdown missing key", http.MethodPost, "/api/security/emergency-lockdown", "", origin, "same-origin", `{"lockScreen":true}`, http.StatusForbidden},
		{"lockdown wrong key", http.MethodPost, "/api/security/emergency-lockdown", "bad", origin, "same-origin", `{"lockScreen":true}`, http.StatusForbidden},
		{"lockdown missing origin", http.MethodPost, "/api/security/emergency-lockdown", d.key, "", "same-origin", `{"lockScreen":true}`, http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, origin+tc.path, strings.NewReader(tc.body))
			if tc.key != "" {
				req.Header.Set("X-LanRemote-Desktop", tc.key)
			}
			if tc.reqOrigin != "" {
				req.Header.Set("Origin", tc.reqOrigin)
			}
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			server.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s status = %d, want %d (body=%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if lockCalls.Load() != 0 {
		t.Fatalf("unauthorized lockdown triggered lock %d times", lockCalls.Load())
	}

	// CLI-only server (desktop == nil) must return 404 for /api/security/*.
	cliSrv, cliLn, cliOrigin, err := localServer(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliLn.Close()
	cliReq := httptest.NewRequest(http.MethodGet, cliOrigin+"/api/security/overview", nil)
	cliRec := httptest.NewRecorder()
	cliSrv.Handler.ServeHTTP(cliRec, cliReq)
	if cliRec.Code != http.StatusNotFound {
		t.Fatalf("CLI mode /api/security/overview status = %d, want 404", cliRec.Code)
	}
}

func TestSecurityCenterOverviewMergeAndRedaction(t *testing.T) {
	d, server, origin, _ := newTestSecurityDesktop(t)

	// Start one viewer-side tunnel listener.
	localPort := findFreeLoopbackPort(t)
	enabled := true
	if _, err := d.tunnels.manager.Create(tunnel.CreateRequest{
		DeviceID:   "aabbccddeeff",
		DeviceName: "GPU-Node",
		Label:      "ComfyUI",
		LocalPort:  localPort,
		RemotePort: 8188,
		Enabled:    &enabled,
	}); err != nil {
		t.Fatalf("create tunnel rule: %v", err)
	}

	// Add one active AI Hub delegation and one secret-containing Hub audit entry.
	d.hub.mu.Lock()
	d.hub.delegations["dev-1"] = &hubDelegation{
		DeviceID:   "dev-1",
		DeviceName: "Lab-Win",
		Caller:     "Claude",
		UpdatedAt:  time.Now().UTC(),
	}
	d.hub.mu.Unlock()

	tOld := time.Date(2026, 12, 31, 8, 0, 10, 0, time.UTC).Format(time.RFC3339)
	tNew := time.Date(2026, 12, 31, 8, 0, 20, 0, time.UTC).Format(time.RFC3339)
	d.host.RecordSecurityAudit(host.SecurityAuditEntry{
		Time:    tOld,
		Kind:    "screen",
		Peer:    "192.168.1.20",
		Action:  "session_start",
		Outcome: "ok",
		Detail:  "远程桌面控制",
	})
	d.hub.recordAudit(HubAuditEntry{
		Timestamp:  tNew,
		Caller:     "Claude",
		DeviceID:   "dev-1",
		DeviceName: "Lab-Win",
		Action:     "capture_screen",
		Summary:    "Bearer SECRET_HUB_TOKEN https://internal.local/secret lanremote://1.2.3.4:48731?t=SECRET_LINK#aa",
		Outcome:    "ok",
	})

	req := httptest.NewRequest(http.MethodGet, origin+"/api/security/overview", nil)
	req.Header.Set("X-LanRemote-Desktop", d.key)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d: %s", rec.Code, rec.Body.String())
	}

	var ov SecurityOverviewResponse
	if err := json.NewDecoder(rec.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	if ov.ActiveTunnels != 1 || ov.ViewerActiveTunnels != 1 {
		t.Fatalf("expected ActiveTunnels=1, got %+v", ov)
	}
	if ov.ActiveAIHub != 1 {
		t.Fatalf("expected ActiveAIHub=1, got %+v", ov)
	}
	if ov.ActiveTotal != 2 {
		t.Fatalf("expected ActiveTotal=2, got %+v", ov)
	}
	if len(ov.Audit) < 2 {
		t.Fatalf("expected >=2 merged audit entries, got %+v", ov.Audit)
	}
	// Newest entry must be the AI Hub entry (tNew > tOld).
	if ov.Audit[0].Kind != "mcp" || ov.Audit[0].Action != "capture_screen" {
		t.Fatalf("expected newest audit to be mcp capture_screen, got %+v", ov.Audit[0])
	}
	if ov.Audit[1].Kind != "screen" || ov.Audit[1].Action != "session_start" {
		t.Fatalf("expected second audit to be host screen session_start, got %+v", ov.Audit[1])
	}
	for _, secret := range []string{"SECRET_HUB_TOKEN", "SECRET_LINK", "https://internal.local"} {
		if strings.Contains(ov.Audit[0].Detail, secret) {
			t.Fatalf("merged hub audit leaked %q: %+v", secret, ov.Audit[0])
		}
	}
}

func TestSecurityCenterRevokePeer(t *testing.T) {
	d, server, origin, _ := newTestSecurityDesktop(t)

	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	remDir := filepath.Join(cfgDir, "Linzhuo", "remembered-controllers")
	if err := os.MkdirAll(remDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fp1 := strings.Repeat("1", 64)
	fp2 := strings.Repeat("2", 64)
	for _, fp := range []string{fp1, fp2} {
		if err := os.WriteFile(filepath.Join(remDir, fp), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Revoke fp1 via its 12-char prefix.
	req := httptest.NewRequest(http.MethodPost, origin+"/api/security/revoke-peer", strings.NewReader(`{"id":"`+fp1[:12]+`"}`))
	req.Header.Set("X-LanRemote-Desktop", d.key)
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke-peer status = %d: %s", rec.Code, rec.Body.String())
	}

	var ov SecurityOverviewResponse
	if err := json.NewDecoder(rec.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.TrustedPeers) != 1 || ov.TrustedPeers[0].ID != fp2[:12] {
		t.Fatalf("expected only fp2 remaining after revoking fp1, got %+v", ov.TrustedPeers)
	}

	// Invalid ID returns 400.
	badReq := httptest.NewRequest(http.MethodPost, origin+"/api/security/revoke-peer", strings.NewReader(`{"id":"../bad"}`))
	badReq.Header.Set("X-LanRemote-Desktop", d.key)
	badReq.Header.Set("Origin", origin)
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	server.Handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid revoke id status = %d, want 400", badRec.Code)
	}
}

func TestSecurityCenterEmergencyLockdownWithMockLock(t *testing.T) {
	d, server, origin, lockCalls := newTestSecurityDesktop(t)

	// 1. Seed viewer-side active tunnel, AI Hub delegation, and open terminal session.
	localPort := findFreeLoopbackPort(t)
	enabled := true
	if _, err := d.tunnels.manager.Create(tunnel.CreateRequest{
		DeviceID:   "aabbccddeeff",
		DeviceName: "GPU-Node",
		Label:      "Ollama",
		LocalPort:  localPort,
		RemotePort: 11434,
		Enabled:    &enabled,
	}); err != nil {
		t.Fatal(err)
	}
	d.hub.mu.Lock()
	d.hub.delegations["dev-1"] = &hubDelegation{
		DeviceID:   "dev-1",
		DeviceName: "Lab-Win",
		Caller:     "Claude",
		UpdatedAt:  time.Now().UTC(),
	}
	d.hub.mu.Unlock()
	d.terminal.mu.Lock()
	d.terminal.sessions["term-1"] = &terminalSession{id: "term-1", deviceID: "aabbccddeeff"}
	d.terminal.mu.Unlock()

	// Disconnect-only (lockScreen: false): must NOT call mocked lock.
	reqNoLock := httptest.NewRequest(http.MethodPost, origin+"/api/security/emergency-lockdown", strings.NewReader(`{"lockScreen":false}`))
	reqNoLock.Header.Set("X-LanRemote-Desktop", d.key)
	reqNoLock.Header.Set("Origin", origin)
	reqNoLock.Header.Set("Content-Type", "application/json")
	recNoLock := httptest.NewRecorder()
	server.Handler.ServeHTTP(recNoLock, reqNoLock)
	if recNoLock.Code != http.StatusOK {
		t.Fatalf("lockdown (no lock) status = %d: %s", recNoLock.Code, recNoLock.Body.String())
	}
	var resNoLock SecurityLockdownResponse
	if err := json.NewDecoder(recNoLock.Body).Decode(&resNoLock); err != nil {
		t.Fatal(err)
	}
	if resNoLock.Disconnected != 3 || resNoLock.ScreenLocked || resNoLock.LockError != "" {
		t.Fatalf("unexpected disconnect-only response: %+v", resNoLock)
	}
	if lockCalls.Load() != 0 {
		t.Fatalf("lockScreen=false must not invoke lock, got %d calls", lockCalls.Load())
	}
	if resNoLock.Overview.ActiveTotal != 0 {
		t.Fatalf("expected ActiveTotal=0 after lockdown, got %+v", resNoLock.Overview)
	}

	// 2. Re-seed one AI Hub delegation and run full lockdown with lockScreen: true.
	d.hub.mu.Lock()
	d.hub.delegations["dev-2"] = &hubDelegation{
		DeviceID:   "dev-2",
		DeviceName: "Studio-Mac",
		Caller:     "Cursor",
		UpdatedAt:  time.Now().UTC(),
	}
	d.hub.mu.Unlock()

	reqLock := httptest.NewRequest(http.MethodPost, origin+"/api/security/emergency-lockdown", strings.NewReader(`{"lockScreen":true}`))
	reqLock.Header.Set("X-LanRemote-Desktop", d.key)
	reqLock.Header.Set("Origin", origin)
	reqLock.Header.Set("Content-Type", "application/json")
	recLock := httptest.NewRecorder()
	server.Handler.ServeHTTP(recLock, reqLock)
	if recLock.Code != http.StatusOK {
		t.Fatalf("lockdown (with lock) status = %d: %s", recLock.Code, recLock.Body.String())
	}
	var resLock SecurityLockdownResponse
	if err := json.NewDecoder(recLock.Body).Decode(&resLock); err != nil {
		t.Fatal(err)
	}
	if resLock.Disconnected != 1 || !resLock.ScreenLocked || resLock.LockError != "" {
		t.Fatalf("unexpected lockdown+lock response: %+v", resLock)
	}
	if lockCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 mocked lock call, got %d", lockCalls.Load())
	}
	if resLock.Overview.ActiveTotal != 0 {
		t.Fatalf("expected ActiveTotal=0 after lockdown+lock, got %+v", resLock.Overview)
	}
}
