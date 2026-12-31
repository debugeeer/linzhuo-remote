package mcp

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
)

// toggleableHubProxy sits on a stable loopback address in front of a TLS 1.3
// mock Hub server. Toggling offline immediately closes accepted TCP sockets
// (simulating an unreachable/sleeping Host without port-rebind races) and
// counts every TCP dial attempt made by HubClient.
type toggleableHubProxy struct {
	listener  net.Listener
	target    string
	offline   atomic.Bool
	dialCount atomic.Int32
	closed    atomic.Bool
}

func startToggleableHubProxy(t *testing.T, targetAddr string) *toggleableHubProxy {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	p := &toggleableHubProxy{
		listener: ln,
		target:   targetAddr,
	}
	go p.serve()
	t.Cleanup(func() {
		p.closed.Store(true)
		_ = ln.Close()
	})
	return p
}

func (p *toggleableHubProxy) Addr() string {
	return p.listener.Addr().String()
}

func (p *toggleableHubProxy) SetOffline(v bool) {
	p.offline.Store(v)
}

func (p *toggleableHubProxy) DialCount() int {
	return int(p.dialCount.Load())
}

func (p *toggleableHubProxy) serve() {
	for {
		clientConn, err := p.listener.Accept()
		if err != nil {
			return
		}
		p.dialCount.Add(1)
		if p.offline.Load() {
			// Immediately tear down before TLS handshake to simulate abrupt reachability failure.
			_ = clientConn.Close()
			continue
		}
		go func(c net.Conn) {
			defer c.Close()
			upstream, err := net.DialTimeout("tcp", p.target, 2*time.Second)
			if err != nil {
				return
			}
			defer upstream.Close()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = io.Copy(upstream, c)
				if tc, ok := upstream.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				_, _ = io.Copy(c, upstream)
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			wg.Wait()
		}(clientConn)
	}
}

// buildTrustedCircleFixture creates an isolated owner-invites.json and peers.json
// with two locally paired trusted peers (pc2, mac-mini) plus an unpaired LAN
// stranger (Stranger-PC) and a spoofed unpaired LAN broadcast also named "pc2".
type trustedCircleFixture struct {
	invPC2      pairing.Invite
	invMac      pairing.Invite
	invStranger pairing.Invite
	invSpoofPC2 pairing.Invite
	resolver    *DeviceResolver
}

func newTrustedCircleFixture(t *testing.T) trustedCircleFixture {
	t.Helper()
	tmp := t.TempDir()
	invPC2 := makeTestInvite(t, "192.168.1.20:48731")
	invMac := makeTestInvite(t, "192.168.1.30:48731")
	invStranger := makeTestInvite(t, "192.168.1.99:48731")
	invSpoofPC2 := makeTestInvite(t, "192.168.1.100:48731")

	ownerPath := filepath.Join(tmp, "owner-invites.json")
	ownerJSON, _ := json.Marshal([]string{invPC2.String(), invMac.String()})
	if err := os.WriteFile(ownerPath, ownerJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	peersPath := filepath.Join(tmp, "peers.json")
	snap := diag.PeersSnapshot{
		OwnerPID:  os.Getpid(),
		UpdatedAt: time.Now(),
		Peers: []diag.PeerInfo{
			{
				ID:          hex.EncodeToString(invPC2.Fingerprint[:]),
				Name:        "pc2",
				Address:     "192.168.1.20:48731",
				Fingerprint: hex.EncodeToString(invPC2.Fingerprint[:]),
			},
			{
				ID:          hex.EncodeToString(invMac.Fingerprint[:]),
				Name:        "mac-mini",
				Address:     "192.168.1.30:48731",
				Fingerprint: hex.EncodeToString(invMac.Fingerprint[:]),
			},
			{
				ID:          hex.EncodeToString(invStranger.Fingerprint[:]),
				Name:        "Stranger-PC",
				Address:     "192.168.1.99:48731",
				Fingerprint: hex.EncodeToString(invStranger.Fingerprint[:]),
			},
			{
				// Unpaired LAN stranger advertising the same friendly name "pc2".
				ID:          hex.EncodeToString(invSpoofPC2.Fingerprint[:]),
				Name:        "pc2",
				Address:     "192.168.1.100:48731",
				Fingerprint: hex.EncodeToString(invSpoofPC2.Fingerprint[:]),
			},
		},
	}
	if err := diag.WritePeersSnapshot(peersPath, snap); err != nil {
		t.Fatal(err)
	}

	return trustedCircleFixture{
		invPC2:      invPC2,
		invMac:      invMac,
		invStranger: invStranger,
		invSpoofPC2: invSpoofPC2,
		resolver: &DeviceResolver{
			OwnerInvitesPath:   ownerPath,
			PeersSnapshotPaths: []string{peersPath},
			Redactor:           NewSecretRedactor(),
		},
	}
}

func newClosedLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func decodeToolJSON(t *testing.T, res ToolResult, blockIdx int) map[string]any {
	t.Helper()
	if len(res.Content) <= blockIdx {
		t.Fatalf("tool result has %d content blocks, want index %d: %+v", len(res.Content), blockIdx, res)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(res.Content[blockIdx].Text), &m); err != nil {
		t.Fatalf("failed to unmarshal tool JSON block %d (%q): %v", blockIdx, res.Content[blockIdx].Text, err)
	}
	return m
}

type directFallbackFakeSession struct {
	*enhancedFakeSession
}

func (f *directFallbackFakeSession) SendFile(_ context.Context, filename, _ string, size int64) (SendFileResult, error) {
	return SendFileResult{
		Filename:  filename,
		Size:      size,
		SHA256:    strings.Repeat("ab", 32),
		RemoteDir: "Downloads/Linzhuo",
	}, nil
}

func (f *directFallbackFakeSession) FetchFile(_ context.Context, _ string) (FetchedFile, error) {
	data := []byte("direct-fallback-fetched-content")
	return FetchedFile{
		Filename: "fallback-doc.txt",
		Data:     data,
		Size:     int64(len(data)),
		MimeType: "text/plain",
	}, nil
}

func newRichDirectFallbackSession(t *testing.T, dev PublicDevice) *directFallbackFakeSession {
	t.Helper()
	frame1 := makeTestPNG(t, 320, 180, color.RGBA{R: 30, G: 110, B: 200, A: 255})
	frame2 := makeTestPNG(t, 320, 180, color.RGBA{R: 220, G: 180, B: 40, A: 255})
	return &directFallbackFakeSession{
		enhancedFakeSession: &enhancedFakeSession{
			dev: dev,
			caps: Capabilities{
				Clipboard:          true,
				ClipboardWriteOnly: true,
				PositionedWheel:    true,
				HostOS:             "windows",
				MultiDisplay:       true,
				ForegroundGuard:    true,
				MCPFiles:           true,
				MCPWindows:         true,
			},
			frames: [][]byte{frame1, frame2},
			frameW: 320,
			frameH: 180,
			displays: DisplayListResult{
				Active:           "0",
				CanSwitchDisplay: true,
				Displays: []DisplayInfo{
					{ID: "0", Name: "Primary", Width: 1920, Height: 1080, Primary: true},
					{ID: "1", Name: "Secondary", Width: 2560, Height: 1440},
				},
			},
			windows: []RemoteWindow{
				{ID: "0x10", App: "code.exe", Title: "workspace - VS Code", Width: 1200, Height: 800, Active: true},
			},
			fileList: FileListResult{
				Dir: `C:\Users\demo\Downloads`,
				Entries: []RemoteFileEntry{
					{Name: "render.mp4", Path: `C:\Users\demo\Downloads\render.mp4`, Size: 4096},
				},
			},
		},
	}
}

// Test 1: Hub online -> routes exclusively via "hub", direct client NOT called.
func TestDirectFallbackHubOnlineRoutesViaHubOnly(t *testing.T) {
	hub := startMockHubServer(t)
	fix := newTrustedCircleFixture(t)

	var directDials atomic.Int32
	client, err := NewHubClient(hub.config(), "eagle")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Hub:         client,
		Resolver:    fix.resolver,
		StepDelay:   -1,
		KeyDelay:    -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			directDials.Add(1)
			return newRichDirectFallbackSession(t, target.Public), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()

	// list_devices routes via Hub.
	res, rpcErr := srv.CallTool(ctx, "list_devices", json.RawMessage(`{}`))
	if rpcErr != nil || res.IsError {
		t.Fatalf("list_devices failed: res=%+v err=%+v", res, rpcErr)
	}
	listMap := decodeToolJSON(t, res, 0)
	if listMap["route"] != RouteHub || listMap["hub_status"] != HubStatusOnline {
		t.Fatalf("expected route=hub hub_status=online, got %+v", listMap)
	}

	// connect_device routes via Hub.
	res, _ = srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"pc2"}`))
	if res.IsError {
		t.Fatalf("connect_device failed: %s", res.Content[0].Text)
	}
	connMap := decodeToolJSON(t, res, 0)
	if connMap["route"] != RouteHub || connMap["hub_status"] != HubStatusOnline {
		t.Fatalf("expected connect route=hub hub_status=online, got %+v", connMap)
	}

	// capture_screen routes via Hub.
	res, _ = srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"max_width":640,"format":"png"}`))
	if res.IsError || len(res.Content) != 2 {
		t.Fatalf("capture_screen failed: %+v", res)
	}
	capMap := decodeToolJSON(t, res, 1)
	if capMap["route"] != RouteHub || capMap["hub_status"] != HubStatusOnline {
		t.Fatalf("expected capture route=hub hub_status=online, got %+v", capMap)
	}

	// agent_status reports route=hub and hub_status=online.
	res, _ = srv.CallTool(ctx, "agent_status", json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("agent_status failed: %s", res.Content[0].Text)
	}
	stMap := decodeToolJSON(t, res, 0)
	if stMap["route"] != RouteHub || stMap["hub_status"] != HubStatusOnline || stMap["direct_fallback_enabled"] != true {
		t.Fatalf("unexpected agent_status: %+v", stMap)
	}

	if got := directDials.Load(); got != 0 {
		t.Fatalf("direct dialer was called %d times while Hub was online; want 0", got)
	}
}

// Test 2: Hub unreachable (closed port / dial error) -> automatically falls back
// to locally paired trusted peers only, executing core & extended MCP tools.
func TestDirectFallbackWhenHubUnreachableClosedPort(t *testing.T) {
	closedAddr := newClosedLoopbackAddr(t)
	fix := newTrustedCircleFixture(t)

	hubCfg := HubConfig{
		Address:     closedAddr,
		Fingerprint: strings.Repeat("aa", 32),
		Token:       strings.Repeat("bb", 32),
		Name:        "Sleeping-Host",
	}
	client, err := NewHubClient(hubCfg, "eagle")
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		dialedPeers []ResolvedTarget
		directSess  *directFallbackFakeSession
	)
	srv, err := NewServer(ServerConfig{
		MonitorAddr:      "127.0.0.1:0",
		Hub:              client,
		Resolver:         fix.resolver,
		HubProbeCooldown: 30 * time.Second,
		StepDelay:        -1,
		KeyDelay:         -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			mu.Lock()
			dialedPeers = append(dialedPeers, target)
			s := newRichDirectFallbackSession(t, target.Public)
			directSess = s
			mu.Unlock()
			return s, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()

	// 1. list_devices fails over to trusted-circle direct peers ONLY (excludes Stranger-PC & spoofed pc2).
	res, rpcErr := srv.CallTool(ctx, "list_devices", json.RawMessage(`{}`))
	if rpcErr != nil || res.IsError {
		t.Fatalf("list_devices direct fallback failed: res=%+v err=%+v", res, rpcErr)
	}
	listMap := decodeToolJSON(t, res, 0)
	if listMap["route"] != RouteDirectFallback || listMap["hub_status"] != HubStatusOffline {
		t.Fatalf("expected route=direct-fallback hub_status=offline, got %+v", listMap)
	}
	if strings.Contains(res.Content[0].Text, "Stranger-PC") {
		t.Fatalf("direct fallback list_devices MUST NOT expose unpaired LAN strangers:\n%s", res.Content[0].Text)
	}
	if strings.Contains(res.Content[0].Text, SafeDeviceID(fix.invSpoofPC2.Fingerprint)) {
		t.Fatalf("direct fallback list_devices MUST NOT expose unpaired spoofed pc2:\n%s", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, SafeDeviceID(fix.invPC2.Fingerprint)) || !strings.Contains(res.Content[0].Text, SafeDeviceID(fix.invMac.Fingerprint)) {
		t.Fatalf("direct fallback list_devices missing trusted paired peers:\n%s", res.Content[0].Text)
	}

	// Hub-only group filter returns an honest clear error while Hub is offline.
	grpListRes, _ := srv.CallTool(ctx, "list_devices", json.RawMessage(`{"group":"渲染集群"}`))
	if !grpListRes.IsError || !strings.Contains(grpListRes.Content[0].Text, "Hub") {
		t.Fatalf("expected clear Hub-required error for list_devices group filter while offline, got: %+v", grpListRes)
	}

	// 2. Connecting to an unpaired LAN stranger MUST be rejected without dialing.
	strangerRes, _ := srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"Stranger-PC"}`))
	if !strangerRes.IsError || !strings.Contains(strangerRes.Content[0].Text, "owner-invites.json") {
		t.Fatalf("expected unpaired stranger rejection in direct fallback, got: %+v", strangerRes)
	}
	mu.Lock()
	if len(dialedPeers) != 0 {
		t.Fatalf("stranger connect attempt must not invoke Dialer")
	}
	mu.Unlock()

	// 3. connect_device("pc2") resolves the REAL locally paired pc2 (not blocked by spoofed unpaired pc2!)
	connRes, _ := srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"pc2"}`))
	if connRes.IsError {
		t.Fatalf("connect_device(pc2) direct fallback failed: %s", connRes.Content[0].Text)
	}
	connMap := decodeToolJSON(t, connRes, 0)
	if connMap["route"] != RouteDirectFallback || connMap["hub_status"] != HubStatusOffline {
		t.Fatalf("expected connect route=direct-fallback hub_status=offline, got %+v", connMap)
	}
	mu.Lock()
	if len(dialedPeers) != 1 || dialedPeers[0].Invite.Fingerprint != fix.invPC2.Fingerprint || dialedPeers[0].Invite.Token != fix.invPC2.Token {
		t.Fatalf("direct fallback did not dial pinned trusted invite for pc2: %+v", dialedPeers)
	}
	mu.Unlock()

	// 4. agent_status reflects direct-fallback route and offline Hub status.
	stRes, _ := srv.CallTool(ctx, "agent_status", json.RawMessage(`{}`))
	if stRes.IsError {
		t.Fatalf("agent_status failed: %s", stRes.Content[0].Text)
	}
	stMap := decodeToolJSON(t, stRes, 0)
	if stMap["route"] != RouteDirectFallback || stMap["hub_status"] != HubStatusOffline || stMap["connected"] != true {
		t.Fatalf("unexpected direct-fallback agent_status: %+v", stMap)
	}

	// 5. capture_screen executes via direct fallback session.
	capRes, _ := srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"format":"png","max_width":320}`))
	if capRes.IsError || len(capRes.Content) != 2 || capRes.Content[0].Type != "image" {
		t.Fatalf("capture_screen direct fallback failed: %+v", capRes)
	}
	capMap := decodeToolJSON(t, capRes, 1)
	if capMap["route"] != RouteDirectFallback || capMap["hub_status"] != HubStatusOffline {
		t.Fatalf("unexpected capture_screen fallback metadata: %+v", capMap)
	}

	// 6. Core & extended tools over direct fallback: mouse, keyboard, clipboard, windows, displays, files, send_file, fetch_file, group_action.
	uploadFile := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(uploadFile, []byte("fallback-upload-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendFileArgs, _ := json.Marshal(map[string]string{"local_path": uploadFile})
	fetchFileArgs, _ := json.Marshal(map[string]string{"remote_path": "latest-download", "local_dir": t.TempDir()})
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"mouse_action", `{"action":"click","x":0.5,"y":0.5}`},
		{"keyboard_action", `{"action":"press_key","key":"Enter"}`},
		{"clipboard_read", `{}`},
		{"clipboard_write", `{"text":"fallback-clip","paste":false}`},
		{"send_file", string(sendFileArgs)},
		{"fetch_file", string(fetchFileArgs)},
		{"list_windows", `{}`},
		{"focus_window", `{"app":"code"}`},
		{"list_displays", `{}`},
		{"switch_display", `{"display":"1"}`},
		{"list_files", `{"dir":"downloads"}`},
	} {
		r, rErr := srv.CallTool(ctx, tc.tool, json.RawMessage(tc.args))
		if rErr != nil || r.IsError {
			t.Fatalf("direct fallback tool %s failed: res=%+v err=%+v", tc.tool, r, rErr)
		}
		m := decodeToolJSON(t, r, 0)
		if m["route"] != RouteDirectFallback || m["hub_status"] != HubStatusOffline {
			t.Errorf("tool %s missing direct-fallback route metadata: %+v", tc.tool, m)
		}
	}

	// group_action with explicit trusted devices succeeds sequentially in direct fallback;
	// group_action with a Hub-only group name returns an honest error.
	gaRes, _ := srv.CallTool(ctx, "group_action", json.RawMessage(`{"devices":["pc2"],"action":"list_windows"}`))
	if gaRes.IsError {
		t.Fatalf("group_action explicit devices failed in direct fallback: %s", gaRes.Content[0].Text)
	}
	gaMap := decodeToolJSON(t, gaRes, 0)
	if gaMap["route"] != RouteDirectFallback || gaMap["hub_status"] != HubStatusOffline || gaMap["mode"] != "sequential" {
		t.Fatalf("unexpected group_action fallback summary: %+v", gaMap)
	}
	gaGroupErr, _ := srv.CallTool(ctx, "group_action", json.RawMessage(`{"group":"渲染集群","action":"list_windows"}`))
	if !gaGroupErr.IsError || !strings.Contains(gaGroupErr.Content[0].Text, "Hub") {
		t.Fatalf("expected Hub-required error for group_action by group name while offline, got: %+v", gaGroupErr)
	}

	// disconnect_device cleanly closes direct session.
	discRes, _ := srv.CallTool(ctx, "disconnect_device", json.RawMessage(`{}`))
	if discRes.IsError {
		t.Fatalf("disconnect_device failed: %s", discRes.Content[0].Text)
	}
	mu.Lock()
	closed := directSess != nil && directSess.closed
	mu.Unlock()
	if !closed {
		t.Errorf("expected direct fallback session to be closed on disconnect_device")
	}
}

// Test 3: Cooldown prevents repeated dial stalls while Hub is down, and once
// Hub recovers after cooldown, routing automatically switches back to "hub"
// (including promoting an already-connected direct-fallback session).
func TestDirectFallbackCooldownAndAutoRecovery(t *testing.T) {
	hub := startMockHubServer(t)
	proxy := startToggleableHubProxy(t, hub.addr)
	fix := newTrustedCircleFixture(t)

	cfg := hub.config()
	cfg.Address = proxy.Addr()
	client, err := NewHubClient(cfg, "eagle")
	if err != nil {
		t.Fatal(err)
	}

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	var (
		directMu      sync.Mutex
		directDials   int
		lastDirectRef *directFallbackFakeSession
	)
	srv, err := NewServer(ServerConfig{
		MonitorAddr:      "127.0.0.1:0",
		Hub:              client,
		Resolver:         fix.resolver,
		HubProbeCooldown: 15 * time.Second,
		NowFunc:          nowFn,
		StepDelay:        -1,
		KeyDelay:         -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			directMu.Lock()
			directDials++
			s := newRichDirectFallbackSession(t, target.Public)
			lastDirectRef = s
			directMu.Unlock()
			return s, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()

	// Phase 1: Hub online -> connect pc2 via Hub and capture_screen via Hub.
	if r, _ := srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
		t.Fatalf("initial Hub connect failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"format":"png"}`)); r.IsError {
		t.Fatalf("initial Hub capture failed: %s", r.Content[0].Text)
	} else if m := decodeToolJSON(t, r, 1); m["route"] != RouteHub {
		t.Fatalf("expected initial route=hub, got %+v", m)
	}

	// Phase 2: Host Hub goes offline mid-session! Close idle HTTP pool on client so next request hits closed proxy.
	proxy.SetOffline(true)
	client.Close()

	dialsBeforeFailover := proxy.DialCount()
	// Mid-session capture_screen automatically fails over from dead HubSession to direct pc2!
	capRes, _ := srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"format":"png"}`))
	if capRes.IsError {
		t.Fatalf("mid-session capture_screen failover failed: %s", capRes.Content[0].Text)
	}
	if m := decodeToolJSON(t, capRes, 1); m["route"] != RouteDirectFallback || m["hub_status"] != HubStatusOffline {
		t.Fatalf("expected mid-session failover route=direct-fallback, got %+v", m)
	}
	dialsAfterFailover := proxy.DialCount()
	if dialsAfterFailover <= dialsBeforeFailover {
		t.Fatalf("expected Hub probe attempt before failover, dials before=%d after=%d", dialsBeforeFailover, dialsAfterFailover)
	}

	// Phase 3: Consecutive calls during the 15s cooldown MUST NOT dial the dead Hub at all.
	advanceClock(5 * time.Second)
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"list_devices", `{}`},
		{"agent_status", `{}`},
		{"capture_screen", `{"format":"png"}`},
		{"clipboard_read", `{}`},
	} {
		r, _ := srv.CallTool(ctx, tc.tool, json.RawMessage(tc.args))
		if r.IsError {
			t.Fatalf("tool %s during cooldown failed: %s", tc.tool, r.Content[0].Text)
		}
	}
	if got := proxy.DialCount(); got != dialsAfterFailover {
		t.Fatalf("cooldown failed to prevent Hub dials: got %d dials during cooldown, want %d", got, dialsAfterFailover)
	}

	// Phase 4: Host Hub comes back online, but cooldown hasn't elapsed yet (t=+14s) -> still skips Hub.
	proxy.SetOffline(false)
	advanceClock(9 * time.Second) // total 14s < 15s
	stDuringCooldown, _ := srv.CallTool(ctx, "agent_status", json.RawMessage(`{}`))
	if m := decodeToolJSON(t, stDuringCooldown, 0); m["route"] != RouteDirectFallback || m["hub_status"] != HubStatusOffline {
		t.Fatalf("expected still in cooldown at +14s, got %+v", m)
	}
	if got := proxy.DialCount(); got != dialsAfterFailover {
		t.Fatalf("Hub should not be probed before cooldown expires: got %d, want %d", got, dialsAfterFailover)
	}

	// Phase 5: Advance clock past cooldown (t=+16s) -> next tool call transparently
	// probes Host Hub, closes the direct fallback session, promotes back to Hub,
	// and routes via "hub"!
	advanceClock(2 * time.Second) // total 16s >= 15s
	recoveredCap, _ := srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"format":"png"}`))
	if recoveredCap.IsError {
		t.Fatalf("post-recovery capture_screen failed: %s", recoveredCap.Content[0].Text)
	}
	if m := decodeToolJSON(t, recoveredCap, 1); m["route"] != RouteHub || m["hub_status"] != HubStatusOnline {
		t.Fatalf("expected automatic recovery to route=hub hub_status=online, got %+v", m)
	}
	directMu.Lock()
	oldDirectClosed := lastDirectRef != nil && lastDirectRef.closed
	directMu.Unlock()
	if !oldDirectClosed {
		t.Errorf("expected direct fallback session to be closed when promoting back to recovered Hub")
	}

	// agent_status and list_devices also report route=hub and hub_status=online.
	stRecovered, _ := srv.CallTool(ctx, "agent_status", json.RawMessage(`{}`))
	if m := decodeToolJSON(t, stRecovered, 0); m["route"] != RouteHub || m["hub_status"] != HubStatusOnline {
		t.Fatalf("expected recovered agent_status route=hub hub_status=online, got %+v", m)
	}
	ldRecovered, _ := srv.CallTool(ctx, "list_devices", json.RawMessage(`{}`))
	if m := decodeToolJSON(t, ldRecovered, 0); m["route"] != RouteHub || m["hub_status"] != HubStatusOnline {
		t.Fatalf("expected recovered list_devices route=hub hub_status=online, got %+v", m)
	}
}

// Test 3b: Gateway HTTP 502/503/504 errors also trigger fallback cleanly.
func TestDirectFallbackGatewayStatusErrors(t *testing.T) {
	for _, statusCode := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		t.Run(fmt.Sprintf("HTTP_%d", statusCode), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(statusCode)
				_, _ = w.Write([]byte("gateway unavailable"))
			})
			hubCfg, closeHub := startMockPinnedHub(t, mux)
			defer closeHub()

			fix := newTrustedCircleFixture(t)
			client, err := NewHubClient(hubCfg, "eagle")
			if err != nil {
				t.Fatal(err)
			}
			var directDials atomic.Int32
			srv, err := NewServer(ServerConfig{
				MonitorAddr:      "127.0.0.1:0",
				Hub:              client,
				Resolver:         fix.resolver,
				HubProbeCooldown: 10 * time.Second,
				Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
					directDials.Add(1)
					return newRichDirectFallbackSession(t, target.Public), nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()

			res, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
			if res.IsError {
				t.Fatalf("expected fallback on HTTP %d, got error: %s", statusCode, res.Content[0].Text)
			}
			if m := decodeToolJSON(t, res, 0); m["route"] != RouteDirectFallback || m["hub_status"] != HubStatusOffline {
				t.Fatalf("expected route=direct-fallback on HTTP %d, got %+v", statusCode, m)
			}

			connRes, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`))
			if connRes.IsError || directDials.Load() != 1 {
				t.Fatalf("expected direct connect after HTTP %d fallback, res=%+v dials=%d", statusCode, connRes, directDials.Load())
			}
		})
	}
}

// Test 4: Strict security negative tests — NEVER fall back on 401, 403, 409
// (human takeover / paused), ErrHubFingerprint (MITM), 400, or 404 from a live Hub!
func TestDirectFallbackSecurityBoundariesNeverFallback(t *testing.T) {
	t.Run("401 Unauthorized revoked token MUST NOT fall back", func(t *testing.T) {
		hub := startMockHubServer(t)
		fix := newTrustedCircleFixture(t)

		badCfg := hub.config()
		badCfg.Token = strings.Repeat("99", 32)
		if badCfg.Token == hub.token {
			badCfg.Token = strings.Repeat("88", 32)
		}
		client, err := NewHubClient(badCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		for _, tc := range []struct {
			tool string
			args string
		}{
			{"list_devices", `{}`},
			{"connect_device", `{"device":"pc2"}`},
		} {
			res, _ := srv.CallTool(context.Background(), tc.tool, json.RawMessage(tc.args))
			if !res.IsError || !strings.Contains(res.Content[0].Text, "401") {
				t.Fatalf("%s with 401 should fail without fallback, got: %+v", tc.tool, res)
			}
		}
		stRes, _ := srv.CallTool(context.Background(), "agent_status", json.RawMessage(`{}`))
		if m := decodeToolJSON(t, stRes, 0); m["route"] != RouteHub {
			t.Fatalf("agent_status on 401 must keep route=hub, got %+v", m)
		}
		if directDials.Load() != 0 {
			t.Fatalf("401 MUST NEVER trigger direct dialer (got %d calls)", directDials.Load())
		}
	})

	t.Run("403 Forbidden denied permission or read-only MUST NOT fall back", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /hub/v1/devices", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "agent forbidden by Host policy"})
		})
		mux.HandleFunc("POST /hub/v1/connect", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "permission denied"})
		})
		hubCfg, closeHub := startMockPinnedHub(t, mux)
		defer closeHub()

		fix := newTrustedCircleFixture(t)
		client, err := NewHubClient(hubCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		if r, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "403") {
			t.Fatalf("403 list_devices must not fall back, got: %+v", r)
		}
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "permission denied") {
			t.Fatalf("403 connect_device must not fall back, got: %+v", r)
		}
		if directDials.Load() != 0 {
			t.Fatalf("403 MUST NEVER trigger direct dialer (got %d calls)", directDials.Load())
		}
	})

	t.Run("409 Conflict human takeover and paused MUST NOT fall back", func(t *testing.T) {
		var rejectConnect409 atomic.Bool
		rejectConnect409.Store(true)
		mux := http.NewServeMux()
		mux.HandleFunc("GET /hub/v1/devices", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(HubDevicesResponse{
				HubName: "Host-Main",
				Devices: []HubDevice{{ID: "112233445566", Name: "pc2", Address: "192.168.1.20:48731", Paired: true, State: "ready"}},
			})
		})
		mux.HandleFunc("POST /hub/v1/connect", func(w http.ResponseWriter, _ *http.Request) {
			if rejectConnect409.Load() {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":     false,
					"paused": true,
					"error":  "Host user paused delegation",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(HubConnectResponse{
				OK:           true,
				Device:       HubDevice{ID: "112233445566", Name: "pc2", Address: "192.168.1.20:48731", Paired: true, State: "connected"},
				Capabilities: HubCapabilities{Clipboard: true, Input: true},
			})
		})
		mux.HandleFunc("POST /hub/v1/command", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     false,
				"paused": true,
				"error":  "Host user took over mouse control",
			})
		})
		mux.HandleFunc("POST /hub/v1/disconnect", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		})
		hubCfg, closeHub := startMockPinnedHub(t, mux)
		defer closeHub()

		fix := newTrustedCircleFixture(t)
		client, err := NewHubClient(hubCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// 409 on connect_device MUST NOT fall back.
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "Paused by Host operator") {
			t.Fatalf("409 connect_device MUST NOT fall back, got: %+v", r)
		}
		if directDials.Load() != 0 {
			t.Fatalf("409 connect_device triggered direct dialer (%d calls)", directDials.Load())
		}

		// Connect succeeds, then 409 on mouse_action (human takeover) MUST NOT fall back.
		rejectConnect409.Store(false)
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
			t.Fatalf("connect_device failed: %s", r.Content[0].Text)
		}
		res, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "Paused by Host operator") {
			t.Fatalf("409 human takeover MUST NOT fall back, got: %+v", res)
		}
		if directDials.Load() != 0 {
			t.Fatalf("409 human takeover MUST NEVER trigger direct dialer (got %d calls)", directDials.Load())
		}
	})

	t.Run("ErrHubFingerprint TLS mismatch MITM MUST NOT fall back", func(t *testing.T) {
		hub := startMockHubServer(t)
		fix := newTrustedCircleFixture(t)

		mitmCfg := hub.config()
		mitmCfg.Fingerprint = strings.Repeat("00", 32)
		if mitmCfg.Fingerprint == hub.fingerprint {
			mitmCfg.Fingerprint = strings.Repeat("ff", 32)
		}
		client, err := NewHubClient(mitmCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		if r, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "fingerprint") {
			t.Fatalf("ErrHubFingerprint list_devices MUST NOT fall back, got: %+v", r)
		}
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "fingerprint") {
			t.Fatalf("ErrHubFingerprint connect_device MUST NOT fall back, got: %+v", r)
		}
		stRes, _ := srv.CallTool(context.Background(), "agent_status", json.RawMessage(`{}`))
		if m := decodeToolJSON(t, stRes, 0); m["route"] != RouteHub {
			t.Fatalf("ErrHubFingerprint agent_status must keep route=hub, got: %+v", m)
		}
		if directDials.Load() != 0 {
			t.Fatalf("ErrHubFingerprint MUST NEVER trigger direct dialer (got %d calls)", directDials.Load())
		}
	})

	t.Run("400 Bad Request and 404 Not Found from live Hub MUST NOT fall back", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /hub/v1/devices", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "malformed query"})
		})
		mux.HandleFunc("POST /hub/v1/connect", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "device not found on Hub"})
		})
		hubCfg, closeHub := startMockPinnedHub(t, mux)
		defer closeHub()

		fix := newTrustedCircleFixture(t)
		client, err := NewHubClient(hubCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		if r, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "400") {
			t.Fatalf("400 list_devices must not fall back, got: %+v", r)
		}
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); !r.IsError || !strings.Contains(r.Content[0].Text, "not found") {
			t.Fatalf("404 connect_device must not fall back, got: %+v", r)
		}
		if directDials.Load() != 0 {
			t.Fatalf("400/404 MUST NEVER trigger direct dialer (got %d calls)", directDials.Load())
		}
	})

	t.Run("Hub returning 401 after recovery drops active direct fallback session", func(t *testing.T) {
		var reject401 atomic.Bool
		mux := http.NewServeMux()
		mux.HandleFunc("GET /hub/v1/status", func(w http.ResponseWriter, _ *http.Request) {
			if reject401.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "token revoked"})
				return
			}
			_ = json.NewEncoder(w).Encode(HubStatusResponse{HubName: "Host-Main"})
		})
		hubCfg, closeHub := startMockPinnedHub(t, mux)
		defer closeHub()

		proxy := startToggleableHubProxy(t, hubCfg.Address)
		proxy.SetOffline(true)
		hubCfg.Address = proxy.Addr()

		var clockMu sync.Mutex
		curTime := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
		nowFn := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return curTime
		}

		fix := newTrustedCircleFixture(t)
		client, err := NewHubClient(hubCfg, "eagle")
		if err != nil {
			t.Fatal(err)
		}
		var directSess *directFallbackFakeSession
		srv, err := NewServer(ServerConfig{
			MonitorAddr:      "127.0.0.1:0",
			Hub:              client,
			Resolver:         fix.resolver,
			HubProbeCooldown: 10 * time.Second,
			NowFunc:          nowFn,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directSess = newRichDirectFallbackSession(t, target.Public)
				return directSess, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// Hub offline -> direct fallback connects.
		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
			t.Fatalf("fallback connect failed: %s", r.Content[0].Text)
		}

		// Hub returns online with revoked token (401), cooldown expires -> direct session MUST be closed & rejected!
		reject401.Store(true)
		proxy.SetOffline(false)
		clockMu.Lock()
		curTime = curTime.Add(12 * time.Second)
		clockMu.Unlock()

		capRes, _ := srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{}`))
		if !capRes.IsError || !strings.Contains(capRes.Content[0].Text, "401") {
			t.Fatalf("expected 401 rejection after Hub recovery with revoked token, got: %+v", capRes)
		}
		if directSess == nil || !directSess.closed {
			t.Fatalf("expected direct fallback session to be closed when recovered Hub returned 401")
		}
	})

	t.Run("IsHubFallbackEligibleError unit matrix", func(t *testing.T) {
		mustFallback := []error{
			&HubTransportError{Message: "connection refused"},
			&HubHTTPError{StatusCode: http.StatusBadGateway, Gateway: true},
			&HubHTTPError{StatusCode: http.StatusServiceUnavailable, Gateway: true},
			&HubHTTPError{StatusCode: http.StatusGatewayTimeout, Gateway: true},
			&HubCommandError{StatusCode: http.StatusServiceUnavailable, Message: "viewer disconnected"},
			&HubCommandError{StatusCode: http.StatusGatewayTimeout, Message: "viewer timed out"},
			io.EOF,
			io.ErrUnexpectedEOF,
		}
		for _, err := range mustFallback {
			if !IsHubFallbackEligibleError(err) {
				t.Errorf("IsHubFallbackEligibleError(%T: %v) = false, want true", err, err)
			}
		}

		mustNeverFallback := []error{
			nil,
			ErrHubFingerprint,
			context.Canceled,
			&HubHTTPError{StatusCode: http.StatusUnauthorized, Gateway: false},
			&HubHTTPError{StatusCode: http.StatusForbidden, Gateway: false},
			&HubHTTPError{StatusCode: http.StatusConflict, Gateway: false},
			&HubHTTPError{StatusCode: http.StatusBadRequest, Gateway: false},
			&HubHTTPError{StatusCode: http.StatusNotFound, Gateway: false},
			&HubHTTPError{StatusCode: http.StatusInternalServerError, Gateway: false},
			&HubCommandError{StatusCode: http.StatusConflict, Paused: true, Message: "human takeover"},
			&HubCommandError{StatusCode: http.StatusForbidden, ReadOnly: true, Message: "read-only"},
			&HubCommandError{StatusCode: http.StatusGone, Terminated: true, Message: "terminated"},
			&HubCommandError{StatusCode: http.StatusBadGateway, Message: "安全策略拒绝读取敏感路径"},
			errors.New("arbitrary non-transport error"),
		}
		for _, err := range mustNeverFallback {
			if IsHubFallbackEligibleError(err) {
				t.Errorf("IsHubFallbackEligibleError(%T: %v) = true, want false", err, err)
			}
		}
	})
}

// Test 5: LINZHUO_MCP_DIRECT_FALLBACK=0 / false and CLI --no-direct-fallback
// disable fallback cleanly and return the Hub offline error.
func TestDirectFallbackOptOutEnvAndCLIFlag(t *testing.T) {
	t.Run("LINZHUO_MCP_DIRECT_FALLBACK=0 disables fallback", func(t *testing.T) {
		t.Setenv(EnvDirectFallback, "0")
		if DirectFallbackEnabledByEnv() {
			t.Fatal("DirectFallbackEnabledByEnv() = true with 0, want false")
		}

		closedAddr := newClosedLoopbackAddr(t)
		fix := newTrustedCircleFixture(t)
		client, err := NewHubClient(HubConfig{
			Address:     closedAddr,
			Fingerprint: strings.Repeat("cc", 32),
			Token:       strings.Repeat("dd", 32),
			Name:        "Offline-Host",
		}, "eagle")
		if err != nil {
			t.Fatal(err)
		}

		var directDials atomic.Int32
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			Resolver:    fix.resolver,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				directDials.Add(1)
				return newRichDirectFallbackSession(t, target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		res, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
		if !res.IsError || !strings.Contains(strings.ToLower(res.Content[0].Text), "hub") {
			t.Fatalf("expected Hub offline error when fallback disabled via env=0, got: %+v", res)
		}
		connRes, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`))
		if !connRes.IsError {
			t.Fatalf("expected Hub offline error on connect_device when fallback disabled via env=0, got: %+v", connRes)
		}
		stRes, _ := srv.CallTool(context.Background(), "agent_status", json.RawMessage(`{}`))
		stMap := decodeToolJSON(t, stRes, 0)
		if stMap["route"] != RouteHub || stMap["hub_status"] != HubStatusOffline || stMap["direct_fallback_enabled"] != false {
			t.Fatalf("unexpected agent_status with fallback disabled: %+v", stMap)
		}
		if directDials.Load() != 0 {
			t.Fatalf("direct dialer must not be called when LINZHUO_MCP_DIRECT_FALLBACK=0 (got %d)", directDials.Load())
		}
	})

	t.Run("LINZHUO_MCP_DIRECT_FALLBACK=false disables fallback", func(t *testing.T) {
		t.Setenv(EnvDirectFallback, "false")
		if DirectFallbackEnabledByEnv() {
			t.Fatal("DirectFallbackEnabledByEnv() = true with false, want false")
		}
	})

	t.Run("CLI --no-direct-fallback disables fallback cleanly", func(t *testing.T) {
		closedAddr := newClosedLoopbackAddr(t)
		cfgRoot := t.TempDir()
		t.Setenv("APPDATA", cfgRoot)
		t.Setenv("XDG_CONFIG_HOME", cfgRoot)
		t.Setenv("HOME", cfgRoot)
		t.Setenv("ProgramData", cfgRoot)

		hubCfg := HubConfig{
			Address:     closedAddr,
			Fingerprint: strings.Repeat("ee", 32),
			Token:       strings.Repeat("12", 32),
			Name:        "Sleeping-Host",
		}
		if err := SaveHubConfig("", hubCfg); err != nil {
			t.Fatal(err)
		}

		rpcIn := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_devices","arguments":{}}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agent_status","arguments":{}}}`,
		}, "\n") + "\n"

		var stdout, stderr bytes.Buffer
		if err := RunCLIContext(context.Background(), []string{"--hub", "auto", "--no-direct-fallback", "--monitor-addr", "127.0.0.1:0"}, "test", strings.NewReader(rpcIn), &stdout, &stderr); err != nil {
			t.Fatalf("RunCLIContext(--no-direct-fallback) failed: %v (stderr=%s)", err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "direct_fallback=false") {
			t.Errorf("expected stderr to log direct_fallback=false, got: %s", stderr.String())
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 RPC response lines, got %d: %s", len(lines), stdout.String())
		}
		if !strings.Contains(lines[0], `"isError":true`) {
			t.Errorf("expected list_devices to return Hub offline error with --no-direct-fallback, got: %s", lines[0])
		}
		if !strings.Contains(lines[1], `\"direct_fallback_enabled\": false`) || !strings.Contains(lines[1], `\"hub_status\": \"offline\"`) {
			t.Errorf("expected agent_status to reflect disabled fallback and offline Hub, got: %s", lines[1])
		}
		if strings.Contains(stdout.String(), hubCfg.Token) || strings.Contains(stderr.String(), hubCfg.Token) {
			t.Fatalf("CLI output leaked Hub token")
		}
	})
}

// Test 6: Secret redaction verified across all fallback errors, status,
// clipboard, supervisor audit log, and stderr — zero tokens/URIs/fingerprints leaked.
func TestDirectFallbackSecretRedaction(t *testing.T) {
	// Use a proxy immediately closing connections so Hub fails fast without blocking.
	hub := startMockHubServer(t)
	proxy := startToggleableHubProxy(t, hub.addr)
	proxy.SetOffline(true)

	hubCfg := hub.config()
	hubCfg.Address = proxy.Addr()
	hubURI := hubCfg.URI()
	hubFP := hubCfg.Fingerprint
	hubTok := hubCfg.Token

	fix := newTrustedCircleFixture(t)
	peerTok := fix.invPC2.Token
	peerFP := hex.EncodeToString(fix.invPC2.Fingerprint[:])
	peerURI := fix.invPC2.String()

	client, err := NewHubClient(hubCfg, "eagle")
	if err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	var failFirstDial atomic.Bool
	failFirstDial.Store(true)

	srv, err := NewServer(ServerConfig{
		MonitorAddr:      "127.0.0.1:0",
		Hub:              client,
		Resolver:         fix.resolver,
		HubProbeCooldown: 30 * time.Second,
		LogOut:           &stderr,
		StepDelay:        -1,
		KeyDelay:         -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			if failFirstDial.Swap(false) {
				// Simulate a buggy lower layer trying to leak every single secret in a fallback dial error!
				return nil, fmt.Errorf(
					"dial failed hubToken=%s hubFP=%s hubURI=%s peerToken=%s peerFP=%s peerURI=%s Bearer %s",
					hubTok, hubFP, hubURI, peerTok, peerFP, peerURI, peerTok,
				)
			}
			s := newFakeSession(target.Public)
			s.clipboardText = fmt.Sprintf(
				"clip secrets: %s %s %s %s %s %s -----BEGIN PRIVATE KEY-----\nTOPSECRET\n-----END PRIVATE KEY-----",
				hubTok, hubFP, hubURI, peerTok, peerFP, peerURI,
			)
			return s, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	forbidden := []string{
		hubTok,
		strings.ToUpper(hubTok),
		hubFP,
		strings.ToUpper(hubFP),
		"linzhuo-hub://127.0.0.1",
		peerTok,
		strings.ToUpper(peerTok),
		peerFP,
		strings.ToUpper(peerFP),
		"lanremote://192.168",
		srv.Supervisor().CSRFToken(),
		"-----BEGIN PRIVATE KEY-----",
		"TOPSECRET",
	}
	assertClean := func(label, text string) {
		t.Helper()
		for _, sec := range forbidden {
			if sec != "" && strings.Contains(text, sec) {
				t.Errorf("%s leaked secret %q in:\n%s", label, sec, text)
			}
		}
	}

	ctx := context.Background()

	// 1. list_devices fallback
	ldRes, _ := srv.CallTool(ctx, "list_devices", json.RawMessage(`{}`))
	if ldRes.IsError {
		t.Fatalf("list_devices fallback failed: %s", ldRes.Content[0].Text)
	}
	assertClean("list_devices(fallback)", ldRes.Content[0].Text)

	// 2. connect_device fails on first dial with secret-stuffed error -> MUST redact ALL secrets!
	errConnRes, _ := srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"pc2"}`))
	if !errConnRes.IsError {
		t.Fatalf("expected simulated first direct dial failure")
	}
	assertClean("connect_device(fallback error)", errConnRes.Content[0].Text)
	if !strings.Contains(errConnRes.Content[0].Text, "[REDACTED]") {
		t.Errorf("expected [REDACTED] markers in scrubbed error: %s", errConnRes.Content[0].Text)
	}

	// 3. Second connect_device succeeds over direct fallback.
	okConnRes, _ := srv.CallTool(ctx, "connect_device", json.RawMessage(`{"device":"pc2"}`))
	if okConnRes.IsError {
		t.Fatalf("second connect_device failed: %s", okConnRes.Content[0].Text)
	}
	assertClean("connect_device(fallback ok)", okConnRes.Content[0].Text)

	// 4. agent_status during offline fallback -> zero secrets!
	stRes, _ := srv.CallTool(ctx, "agent_status", json.RawMessage(`{}`))
	if stRes.IsError {
		t.Fatalf("agent_status failed: %s", stRes.Content[0].Text)
	}
	assertClean("agent_status(fallback)", stRes.Content[0].Text)

	// 5. clipboard_read over direct fallback -> scrubs Hub + peer secrets & PEM key!
	clipRes, _ := srv.CallTool(ctx, "clipboard_read", json.RawMessage(`{}`))
	if clipRes.IsError {
		t.Fatalf("clipboard_read failed: %s", clipRes.Content[0].Text)
	}
	assertClean("clipboard_read(fallback)", clipRes.Content[0].Text)

	// 6. Supervisor snapshot / audit log and stderr -> zero secrets!
	snapBytes, _ := json.Marshal(srv.Supervisor().Snapshot())
	assertClean("supervisor snapshot", string(snapBytes))
	assertClean("stderr", stderr.String())
}
