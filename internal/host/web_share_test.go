package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

type fakeExtendedLease struct {
	closed atomic.Int32
}

func (f *fakeExtendedLease) Close() {
	f.closed.Add(1)
}

func newLoopbackTestPeerConnection(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	settings := webrtc.SettingEngine{}
	settings.SetSCTPMaxMessageSize(64 << 10)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	return pc
}

func TestWebShareDefaultOffAndLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newWebShareManager(ctx, nil)
	mgr.preferredPort = 0
	mgr.bindAddrs = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	mgr.vddStatusFn = func() (bool, string) { return true, "Test VDD" }
	mgr.hostNameFn = func() string { return "Studio-PC" }

	st := mgr.Status()
	if st.Enabled || st.URL != "" || st.PIN != "" || len(st.URLs) != 0 {
		t.Fatalf("expected disabled initial state, got %+v", st)
	}
	if !st.VDDReady {
		t.Fatalf("expected vddReady=true from stub, got %+v", st)
	}

	if _, err := mgr.Start(ctx, "invalid-mode", false); err == nil {
		t.Fatal("expected invalid mode to fail")
	}

	started, err := mgr.Start(ctx, WebShareModeExtend, false)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer mgr.Stop()

	if !started.Enabled || started.Mode != WebShareModeExtend || started.AllowInput {
		t.Fatalf("unexpected started status: %+v", started)
	}
	if len(started.PIN) != 6 || started.URL == "" || len(started.URLs) != 1 || !strings.Contains(started.URL, "/w/") {
		t.Fatalf("expected 6-digit PIN and /w/<token> URL, got %+v", started)
	}

	// Token URL returns 200 HTML; wrong token returns 403.
	resp, err := http.Get(started.URL)
	if err != nil {
		t.Fatalf("GET token URL failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "RTCPeerConnection") {
		t.Fatalf("unexpected token page response: status=%d len=%d", resp.StatusCode, len(body))
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", got)
	}

	badURL := started.PinURL + "/invalid-token-value-12345"
	badResp, err := http.Get(badURL)
	if err != nil {
		t.Fatalf("GET invalid token URL failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid token, got %d", badResp.StatusCode)
	}

	// Stop clears credentials and disables server.
	stopped := mgr.Stop()
	if stopped.Enabled || stopped.URL != "" || stopped.PIN != "" || len(stopped.URLs) != 0 {
		t.Fatalf("expected stopped state to clear URLs and PIN, got %+v", stopped)
	}
}

func TestWebShareLANOnlyGating(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newWebShareManager(ctx, nil)
	mgr.enabled = true
	mgr.token = "secret-token-value-1234567890"
	mgr.pin = "654321"
	mgr.mode = WebShareModeMirror
	mgr.allowInput = true
	srv := mgr.newHTTPServer(1)

	tests := []struct {
		name       string
		remoteAddr string
		path       string
		wantCode   int
	}{
		{name: "public_ipv4_rejected", remoteAddr: "203.0.113.5:51234", path: "/w", wantCode: http.StatusForbidden},
		{name: "public_dns_rejected", remoteAddr: "8.8.8.8:44321", path: "/w/secret-token-value-1234567890", wantCode: http.StatusForbidden},
		{name: "public_ipv6_rejected", remoteAddr: "[2001:db8::1]:54321", path: "/w", wantCode: http.StatusForbidden},
		{name: "rfc1918_allowed", remoteAddr: "192.168.1.42:54321", path: "/w", wantCode: http.StatusOK},
		{name: "cgnat_overlay_allowed", remoteAddr: "100.64.2.9:54321", path: "/w", wantCode: http.StatusOK},
		{name: "loopback_allowed", remoteAddr: "127.0.0.1:54321", path: "/w", wantCode: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:48736"+tc.path, nil)
			req.RemoteAddr = tc.remoteAddr
			rec := httptest.NewRecorder()
			srv.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("remote=%s path=%s status=%d, want %d", tc.remoteAddr, tc.path, rec.Code, tc.wantCode)
			}
		})
	}
}

func TestWebSharePINAuthAndRateLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newWebShareManager(ctx, nil)
	mgr.enabled = true
	mgr.token = "valid-share-token-0123456789abcdef"
	mgr.pin = "482910"
	mgr.mode = WebShareModeExtend
	mgr.allowInput = false
	mgr.vddStatusFn = func() (bool, string) { return true, "VDD" }
	mgr.hostNameFn = func() string { return "Workstation" }
	srv := mgr.newHTTPServer(1)

	postPIN := func(remote, pin string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"pin": pin})
		req := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:48736/w/api/auth", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)
		return rec
	}

	// 5 wrong attempts from one IP trigger 401, 6th triggers 429 rate limit.
	for i := 0; i < webSharePINMaxFails; i++ {
		rec := postPIN("192.168.1.50:40000", "000000")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status=%d, want 401", i+1, rec.Code)
		}
	}
	if rec := postPIN("192.168.1.50:40001", "482910"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited IP status=%d, want 429", rec.Code)
	}

	// Another LAN IP with the correct PIN succeeds and receives the token and mode.
	okRec := postPIN("192.168.1.60:40002", "482910")
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid PIN status=%d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	var authResp struct {
		Token      string `json:"token"`
		Mode       string `json:"mode"`
		AllowInput bool   `json:"allowInput"`
		HostName   string `json:"hostName"`
		VDDReady   bool   `json:"vddReady"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &authResp); err != nil {
		t.Fatal(err)
	}
	if authResp.Token != mgr.token || authResp.Mode != WebShareModeExtend || authResp.AllowInput || authResp.HostName != "Workstation" || !authResp.VDDReady {
		t.Fatalf("unexpected auth response: %+v", authResp)
	}

	// Bearer info endpoint enforces token auth.
	unauthInfo := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:48736/w/api/info", nil)
	unauthInfo.RemoteAddr = "192.168.1.60:40003"
	unauthRec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(unauthRec, unauthInfo)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /w/api/info = %d, want 401", unauthRec.Code)
	}
}

func TestSessionRestrictedInputBlocksAllInputEvents(t *testing.T) {
	device := &testInput{events: make(chan input.Event, 8)}
	s := &session{
		host:            &host{input: device},
		ctx:             context.Background(),
		restrictedInput: true,
	}
	x, y := 0.5, 0.5
	s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 1, X: &x, Y: &y}, true)
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Down: true}, Seq: 2, X: &x, Y: &y}, false)
	s.handleInput(positionedEvent{Event: input.Event{Type: "key", Code: "KeyA", Down: true}, Seq: 3}, false)
	s.handleInput(positionedEvent{Event: input.Event{Type: "wheel", DeltaY: 120}, Seq: 4, X: &x, Y: &y}, false)

	select {
	case ev := <-device.events:
		t.Fatalf("restrictedInput session allowed input event through: %+v", ev)
	default:
	}
}

func TestWebShareIdleTimeoutStopsAutomatically(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newWebShareManager(ctx, nil)
	mgr.preferredPort = 0
	mgr.bindAddrs = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	mgr.idleTimeout = 40 * time.Millisecond

	if _, err := mgr.Start(ctx, WebShareModeMirror, true); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer mgr.Stop()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !mgr.Status().Enabled {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected web share server to auto-stop after idle timeout")
}

func TestWebShareEndToEndWebRTCSignalingExtendedAndFallback(t *testing.T) {
	t.Run("extended_display_attached_and_released", func(t *testing.T) {
		runWebShareSignalingTest(t, true)
	})
	t.Run("extended_display_fallback_to_mirror", func(t *testing.T) {
		runWebShareSignalingTest(t, false)
	})
}

func runWebShareSignalingTest(t *testing.T, attachSucceeds bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	device := &testInput{events: make(chan input.Event, 8), released: make(chan struct{}, 1)}
	hostReady := make(chan *host, 1)
	captureDisplay := make(chan string, 1)
	var attachCalled atomic.Int32
	var gotViewerTarget capture.DisplayModeSpec
	lease := &fakeExtendedLease{}

	runCapture := func(cctx context.Context, cfg capture.Config, _ func([]byte) error) error {
		select {
		case captureDisplay <- cfg.Display:
		default:
		}
		<-cctx.Done()
		return cctx.Err()
	}

	opts := Options{
		Listen:         netip.MustParseAddrPort("127.0.0.1:0"),
		restrictedHost: true,
		routing:        func() func() { return func() {} },
		keepAwake:      func() func() { return func() {} },
	}
	stopped := make(chan error, 1)
	go func() {
		stopped <- serve(ctx, opts, device, runCapture, log.New(io.Discard, "", 0), func(_ pairing.Invite, h *host) {
			hostReady <- h
		})
	}()
	h := <-hostReady

	mgr := newWebShareManager(ctx, nil)
	mgr.preferredPort = 0
	mgr.bindAddrs = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	mgr.vddStatusFn = func() (bool, string) { return attachSucceeds, "" }
	mgr.hostNameFn = func() string { return "TestHost" }
	mgr.connectFn = func(cctx context.Context, req browserShareOffer) (signaling.Answer, int, string) {
		req.AttachExtendedFn = func(_ context.Context, target capture.DisplayModeSpec) (extendedDisplayResult, error) {
			attachCalled.Add(1)
			gotViewerTarget = target
			if !attachSucceeds {
				return extendedDisplayResult{}, errors.New("未检测到虚拟显示器驱动（测试回退）")
			}
			return extendedDisplayResult{
				lease:  lease,
				index:  1,
				width:  target.Width,
				height: target.Height,
				hz:     60,
			}, nil
		}
		return h.connectBrowserShare(cctx, req)
	}
	mgr.disconnectFn = func(cctx context.Context, sessionID string) {
		h.disconnectBrowserShare(cctx, sessionID)
	}

	st, err := mgr.Start(ctx, WebShareModeExtend, false)
	if err != nil {
		t.Fatalf("web share start failed: %v", err)
	}
	defer mgr.Stop()

	peerPC := newLoopbackTestPeerConnection(t)
	defer peerPC.Close()
	if _, err := peerPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	ordered := true
	ctrl, err := peerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}

	fallbackCh := make(chan string, 4)
	extendedActiveCh := make(chan bool, 4)
	inputAllowedCh := make(chan bool, 4)
	ctrl.OnMessage(func(msg webrtc.DataChannelMessage) {
		var payload struct {
			Type                   string `json:"type"`
			InputAllowed           *bool  `json:"inputAllowed"`
			ExtendedActive         bool   `json:"extendedActive"`
			ExtendedFallbackReason string `json:"extendedFallbackReason"`
		}
		if json.Unmarshal(msg.Data, &payload) != nil {
			return
		}
		if payload.InputAllowed != nil {
			select {
			case inputAllowedCh <- *payload.InputAllowed:
			default:
			}
		}
		if payload.ExtendedActive {
			select {
			case extendedActiveCh <- true:
			default:
			}
		}
		if payload.ExtendedFallbackReason != "" {
			select {
			case fallbackCh <- payload.ExtendedFallbackReason:
			default:
			}
		}
	})

	offer, err := peerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherDone := webrtc.GatheringCompletePromise(peerPC)
	if err := peerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherDone

	token := strings.TrimPrefix(st.URL, st.PinURL+"/")
	reqBody, _ := json.Marshal(map[string]any{
		"preset":       "auto",
		"offer":        peerPC.LocalDescription(),
		"viewerWidth":  2388,
		"viewerHeight": 1668,
	})
	connectURL := strings.TrimSuffix(st.PinURL, "/w") + "/w/api/connect"
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, connectURL, bytes.NewReader(reqBody))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X)")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("POST /w/api/connect failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("/w/api/connect status=%d body=%s", resp.StatusCode, string(raw))
	}
	var connectResp struct {
		Session    string                    `json:"session"`
		Answer     webrtc.SessionDescription `json:"answer"`
		Mode       string                    `json:"mode"`
		AllowInput bool                      `json:"allowInput"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&connectResp); err != nil {
		t.Fatal(err)
	}
	if connectResp.Session == "" || connectResp.Mode != WebShareModeExtend || connectResp.AllowInput {
		t.Fatalf("unexpected connect response: %+v", connectResp)
	}
	if err := peerPC.SetRemoteDescription(connectResp.Answer); err != nil {
		t.Fatal(err)
	}

	liveStatus := mgr.Status()
	if liveStatus.ActiveCount != 1 || !strings.Contains(liveStatus.ActiveClient, "iPad") {
		t.Fatalf("expected iPad activeClient, got %+v", liveStatus)
	}

	wantDisp := "0"
	if attachSucceeds {
		wantDisp = "1"
	}
	select {
	case disp := <-captureDisplay:
		if disp != wantDisp {
			t.Fatalf("capture display = %q, want %q", disp, wantDisp)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for capture to start")
	}
	if attachCalled.Load() != 1 || gotViewerTarget.Width != 2388 || gotViewerTarget.Height != 1668 {
		t.Fatalf("extended attach called=%d target=%+v, want 1 / 2388x1668", attachCalled.Load(), gotViewerTarget)
	}

	select {
	case allowed := <-inputAllowedCh:
		if allowed {
			t.Fatal("expected capabilities inputAllowed=false for display-only session")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for capabilities on control DataChannel")
	}

	if attachSucceeds {
		select {
		case <-extendedActiveCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for extendedActive confirmation")
		}
	} else {
		select {
		case reason := <-fallbackCh:
			if !strings.Contains(reason, "未检测到虚拟显示器驱动") {
				t.Fatalf("unexpected fallback reason: %q", reason)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for extendedFallbackReason notice")
		}
	}

	// Attempt to inject a mouse click over DataChannel; server must block it.
	_ = ctrl.SendText(`{"type":"button","button":0,"down":true,"x":0.5,"y":0.5,"seq":1}`)
	time.Sleep(100 * time.Millisecond)
	select {
	case ev := <-device.events:
		t.Fatalf("display-only browser share allowed input event: %+v", ev)
	default:
	}

	// Disconnect via /w/api/disconnect and confirm lease release & activeClient clear.
	discBody, _ := json.Marshal(signaling.Disconnect{Session: connectResp.Session})
	discReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(st.PinURL, "/w")+"/w/api/disconnect", bytes.NewReader(discBody))
	discReq.Header.Set("Content-Type", "application/json")
	discReq.Header.Set("Authorization", "Bearer "+token)
	discResp, err := http.DefaultClient.Do(discReq)
	if err != nil {
		t.Fatalf("POST /w/api/disconnect failed: %v", err)
	}
	_ = discResp.Body.Close()
	if discResp.StatusCode != http.StatusNoContent {
		t.Fatalf("/w/api/disconnect status=%d, want 204", discResp.StatusCode)
	}
	if attachSucceeds && lease.closed.Load() != 1 {
		t.Fatalf("expected extended display lease to be closed exactly once, got %d", lease.closed.Load())
	}
	if after := mgr.Status(); after.ActiveCount != 0 || after.ActiveClient != "" {
		t.Fatalf("expected activeClient cleared after disconnect, got %+v", after)
	}

	cancel()
	if err := <-stopped; err != nil {
		t.Fatalf("host serve returned error: %v", err)
	}
}

func TestWebShareClientHTMLMobileFeatures(t *testing.T) {
	required := []string{
		"100dvh",
		"env(safe-area-inset-top)",
		"env(safe-area-inset-bottom)",
		"requestFullscreen",
		"screen.orientation",
		"immersiveMode",
		"已进入沉浸模式；iOS Safari 点底部分享 →「添加到主屏幕」可实现无地址栏真全屏",
		"rotate(90deg)",
		"manualLandscape",
		"btn-rotate",
		"btn-touch-mode",
		"trackpad",
		"vcursor",
		"zoom-layer",
		"zoom-reset-fab",
		"applyPinchPan",
		"resetZoom",
		"ime-input",
		"btn-kb",
		"compositionend",
		"browser-text",
		"quick-keys",
		"qk-rclick",
		"qk-esc",
		"qk-bksp",
		"qk-enter",
		"qk-tab",
		"qk-meta",
		"qk-zoom1x",
		"pill-handle",
	}
	for _, needle := range required {
		if !strings.Contains(webShareClientHTML, needle) {
			t.Errorf("webShareClientHTML missing required mobile feature token %q", needle)
		}
	}

	forbidden := []string{
		"webkitEnterFullscreen",
		"https://",
		"http://",
	}
	for _, bad := range forbidden {
		if strings.Contains(webShareClientHTML, bad) {
			t.Errorf("webShareClientHTML must not contain %q", bad)
		}
	}
}

type testBrowserShareClipboard struct {
	*testInput
	pasted    chan string
	readCalls atomic.Int32
	copyCalls atomic.Int32
}

func (*testBrowserShareClipboard) ClipboardAvailable() bool { return true }
func (d *testBrowserShareClipboard) ClipboardPaste(_ context.Context, text string) error {
	d.pasted <- text
	return nil
}
func (d *testBrowserShareClipboard) ClipboardCopy(context.Context) (string, error) {
	d.copyCalls.Add(1)
	return "host-secret", nil
}
func (d *testBrowserShareClipboard) ClipboardRead(context.Context) (string, error) {
	d.readCalls.Add(1)
	return "host-secret", nil
}

func TestBrowserTextSanitizationAndGuards(t *testing.T) {
	// Valid text with Chinese, newline, tab, and stripped control chars.
	got, ok := sanitizeBrowserText("你好\r\n世界\t123\x00\x07\x1b\x7f!")
	if !ok || got != "你好\n世界\t123!" {
		t.Fatalf("sanitizeBrowserText = (%q, %v), want (%q, true)", got, ok, "你好\n世界\t123!")
	}
	// Exact 256 UTF-8 runes allowed.
	exact256 := strings.Repeat("中", 256)
	if got, ok := sanitizeBrowserText(exact256); !ok || got != exact256 {
		t.Fatalf("expected 256 runes to pass, got ok=%v len=%d", ok, len([]rune(got)))
	}
	// >256 runes rejected (both ASCII and multi-byte UTF-8).
	if _, ok := sanitizeBrowserText(strings.Repeat("a", 257)); ok {
		t.Fatal("expected 257 ASCII chars to be rejected")
	}
	if _, ok := sanitizeBrowserText(strings.Repeat("中", 257)); ok {
		t.Fatal("expected 257 Chinese runes to be rejected")
	}
	// Control-only text rejected.
	if _, ok := sanitizeBrowserText("\x00\x01\x1b\x7f"); ok {
		t.Fatal("expected control-only text to be rejected")
	}
	// Invalid UTF-8 rejected.
	if _, ok := sanitizeBrowserText(string([]byte{0xff, 0xfe})); ok {
		t.Fatal("expected invalid UTF-8 to be rejected")
	}

	dev := &testBrowserShareClipboard{
		testInput: &testInput{events: make(chan input.Event, 8)},
		pasted:    make(chan string, 8),
	}

	// Display-only (restrictedInput=true) must reject browser-text.
	restricted := &session{ctx: context.Background(), browserShare: true, restrictedInput: true}
	if !restricted.handleBrowserText(dev, "browser-text", []byte(`{"type":"browser-text","text":"denied"}`)) {
		t.Fatal("expected handleBrowserText to claim browser-text message")
	}
	select {
	case txt := <-dev.pasted:
		t.Fatalf("restrictedInput session pasted text: %q", txt)
	default:
	}

	// Non-browserShare session must reject browser-text.
	regular := &session{ctx: context.Background(), browserShare: false, restrictedInput: false}
	if !regular.handleBrowserText(dev, "browser-text", []byte(`{"type":"browser-text","text":"denied"}`)) {
		t.Fatal("expected handleBrowserText to claim browser-text message")
	}
	select {
	case txt := <-dev.pasted:
		t.Fatalf("non-browserShare session pasted text: %q", txt)
	default:
	}

	// Interactive browserShare session accepts valid text and rejects >256 runes.
	interactive := &session{ctx: context.Background(), browserShare: true, restrictedInput: false}
	overPayload, _ := json.Marshal(map[string]string{"type": "browser-text", "text": strings.Repeat("字", 257)})
	interactive.handleBrowserText(dev, "browser-text", overPayload)
	select {
	case txt := <-dev.pasted:
		t.Fatalf(">256 char browser-text should be rejected, got %q", txt)
	default:
	}

	interactive.handleBrowserText(dev, "browser-text", []byte(`{"type":"browser-text","text":"hello\t邻桌\n\u0000\u001b"}`))
	select {
	case txt := <-dev.pasted:
		if txt != "hello\t邻桌\n" {
			t.Fatalf("pasted = %q, want %q", txt, "hello\t邻桌\n")
		}
	default:
		t.Fatal("expected interactive browserShare session to paste sanitized text")
	}

	if dev.readCalls.Load() != 0 || dev.copyCalls.Load() != 0 {
		t.Fatalf("browser-text must never read or copy host clipboard (read=%d copy=%d)", dev.readCalls.Load(), dev.copyCalls.Load())
	}
}

func TestWebShareBrowserTextAndSecurityOverDataChannel(t *testing.T) {
	t.Run("interactive_allows_browser_text_and_blocks_clipboard_read", func(t *testing.T) {
		runBrowserTextDataChannelTest(t, true)
	})
	t.Run("display_only_rejects_browser_text", func(t *testing.T) {
		runBrowserTextDataChannelTest(t, false)
	})
}

func runBrowserTextDataChannelTest(t *testing.T, allowInput bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	device := &testBrowserShareClipboard{
		testInput: &testInput{events: make(chan input.Event, 16), released: make(chan struct{}, 2)},
		pasted:    make(chan string, 8),
	}
	hostReady := make(chan *host, 1)
	runCapture := func(cctx context.Context, _ capture.Config, _ func([]byte) error) error {
		<-cctx.Done()
		return cctx.Err()
	}

	opts := Options{
		Listen:         netip.MustParseAddrPort("127.0.0.1:0"),
		restrictedHost: true,
		routing:        func() func() { return func() {} },
		keepAwake:      func() func() { return func() {} },
	}
	stopped := make(chan error, 1)
	go func() {
		stopped <- serve(ctx, opts, device, runCapture, log.New(io.Discard, "", 0), func(_ pairing.Invite, h *host) {
			hostReady <- h
		})
	}()
	h := <-hostReady

	peerPC := newLoopbackTestPeerConnection(t)
	defer peerPC.Close()
	if _, err := peerPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	ordered := true
	ctrl, err := peerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}

	capsReady := make(chan struct{}, 1)
	clipReply := make(chan string, 4)
	ctrl.OnMessage(func(msg webrtc.DataChannelMessage) {
		var hdr struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(msg.Data, &hdr) != nil {
			return
		}
		if hdr.Type == "capabilities" {
			select {
			case capsReady <- struct{}{}:
			default:
			}
		}
		if strings.HasPrefix(hdr.Type, "clipboard-") {
			select {
			case clipReply <- string(msg.Data):
			default:
			}
		}
	})

	offer, err := peerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherDone := webrtc.GatheringCompletePromise(peerPC)
	if err := peerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherDone

	ans, code, errMsg := h.connectBrowserShare(ctx, browserShareOffer{
		Source:      netip.MustParseAddr("127.0.0.1"),
		Preset:      "auto",
		Offer:       *peerPC.LocalDescription(),
		DisplayMode: WebShareModeMirror,
		AllowInput:  allowInput,
	})
	if code != http.StatusOK {
		t.Fatalf("connectBrowserShare code=%d msg=%q", code, errMsg)
	}
	if err := peerPC.SetRemoteDescription(ans.Answer); err != nil {
		t.Fatal(err)
	}

	select {
	case <-capsReady:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for control DataChannel capabilities")
	}

	// Attempt clipboard-read / clipboard-copy / clipboard-paste: always blocked for browserShare!
	_ = ctrl.SendText(`{"type":"clipboard-read","id":"r1"}`)
	_ = ctrl.SendText(`{"type":"clipboard-copy","id":"c1"}`)
	_ = ctrl.SendText(`{"type":"clipboard-paste","id":"p1","text":"forbidden-clip"}`)

	// Attempt oversized >256 char browser-text: always rejected!
	tooLong, _ := json.Marshal(map[string]string{"type": "browser-text", "text": strings.Repeat("测", 257)})
	_ = ctrl.SendText(string(tooLong))

	// Attempt valid browser-text with Chinese + tab + newline + stripped NUL/ESC.
	_ = ctrl.SendText(`{"type":"browser-text","text":"中文输入\tOK\n\u0000\u001b"}`)

	if allowInput {
		select {
		case pasted := <-device.pasted:
			if pasted != "中文输入\tOK\n" {
				t.Fatalf("pasted = %q, want %q", pasted, "中文输入\tOK\n")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for browser-text paste on interactive session")
		}
		// Ensure a normal key event still passes after browser-text.
		_ = ctrl.SendText(`{"type":"key","code":"Enter","down":true}`)
		select {
		case ev := <-device.events:
			if ev.Type != "key" || ev.Code != "Enter" || !ev.Down {
				t.Fatalf("unexpected input event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for key event")
		}
	} else {
		time.Sleep(150 * time.Millisecond)
		select {
		case pasted := <-device.pasted:
			t.Fatalf("display-only session must reject browser-text, got %q", pasted)
		default:
		}
	}

	// Verify no extra paste (e.g. from >256 chars or clipboard-paste) and zero clipboard reads/copies.
	select {
	case extra := <-device.pasted:
		t.Fatalf("unexpected extra paste: %q", extra)
	default:
	}
	select {
	case reply := <-clipReply:
		t.Fatalf("browserShare must never emit clipboard-* replies, got %s", reply)
	default:
	}
	if device.readCalls.Load() != 0 || device.copyCalls.Load() != 0 {
		t.Fatalf("clipboard-read/copy leaked on browserShare: read=%d copy=%d", device.readCalls.Load(), device.copyCalls.Load())
	}

	h.disconnectBrowserShare(ctx, ans.Session)
	cancel()
	if err := <-stopped; err != nil {
		t.Fatalf("host serve returned error: %v", err)
	}
}

func TestParseBrowserShareHeader(t *testing.T) {
	if !parseBrowserShareHeader("1") || !parseBrowserShareHeader("true") || !parseBrowserShareHeader(" TRUE ") {
		t.Fatal("expected 1/true to enable browserShare")
	}
	if parseBrowserShareHeader("") || parseBrowserShareHeader("0") || parseBrowserShareHeader("false") {
		t.Fatal("expected empty/0/false to keep browserShare disabled")
	}
}
