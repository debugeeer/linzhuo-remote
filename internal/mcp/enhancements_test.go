package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/input"
)

func makeTestPNG(t *testing.T, w, h int, fill color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

type enhancedFakeSession struct {
	mu          sync.Mutex
	dev         PublicDevice
	caps        Capabilities
	frames      [][]byte
	frameIdx    int
	frameW      int
	frameH      int
	events      []input.Event
	pasted      []string
	writtenOnly []string
	fgStatus    ForegroundStatus
	displays    DisplayListResult
	switchedTo  string
	windows     []RemoteWindow
	focusedReq  *FocusWindowRequest
	fileList    FileListResult
	closed      bool
}

func (f *enhancedFakeSession) Device() PublicDevice       { return f.dev }
func (f *enhancedFakeSession) Capabilities() Capabilities { return f.caps }
func (f *enhancedFakeSession) FrameSize() (int, int)      { return f.frameW, f.frameH }
func (f *enhancedFakeSession) ReleaseAll(context.Context) error {
	return nil
}
func (f *enhancedFakeSession) Close(context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}
func (f *enhancedFakeSession) SendInput(_ context.Context, ev input.Event) error {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
	return nil
}
func (f *enhancedFakeSession) CaptureFrame(_ context.Context, _ int, _ string) (CapturedFrame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := f.frameIdx
	if idx >= len(f.frames) {
		idx = len(f.frames) - 1
	} else if f.frameIdx+1 < len(f.frames) {
		f.frameIdx++
	}
	return CapturedFrame{
		Data:     f.frames[idx],
		MimeType: "image/png",
		Width:    f.frameW,
		Height:   f.frameH,
		Captured: time.Now(),
	}, nil
}
func (f *enhancedFakeSession) ClipboardRead(context.Context) (string, error) {
	return "remote-clip", nil
}
func (f *enhancedFakeSession) ClipboardWrite(_ context.Context, text string) error {
	f.mu.Lock()
	f.pasted = append(f.pasted, text)
	f.mu.Unlock()
	return nil
}
func (f *enhancedFakeSession) ClipboardWriteOnly(_ context.Context, text string) error {
	f.mu.Lock()
	f.writtenOnly = append(f.writtenOnly, text)
	f.mu.Unlock()
	return nil
}
func (f *enhancedFakeSession) SendFile(context.Context, string, string, int64) (SendFileResult, error) {
	return SendFileResult{}, nil
}
func (f *enhancedFakeSession) FetchFile(context.Context, string) (FetchedFile, error) {
	return FetchedFile{}, nil
}
func (f *enhancedFakeSession) CheckForeground(context.Context) (ForegroundStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fgStatus, nil
}
func (f *enhancedFakeSession) ListDisplays(context.Context) (DisplayListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.displays, nil
}
func (f *enhancedFakeSession) SwitchDisplay(_ context.Context, id string) (SwitchDisplayResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchedTo = id
	f.displays.Active = id
	return SwitchDisplayResult{Display: id, Active: id, Message: "switched", Displays: f.displays.Displays}, nil
}
func (f *enhancedFakeSession) ListWindows(context.Context) ([]RemoteWindow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.windows, nil
}
func (f *enhancedFakeSession) FocusWindow(_ context.Context, req FocusWindowRequest) (*RemoteWindow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := req
	f.focusedReq = &r
	if len(f.windows) > 0 {
		w := f.windows[0]
		w.Active = true
		return &w, nil
	}
	return nil, nil
}
func (f *enhancedFakeSession) ListFiles(_ context.Context, dir string, _ int) (FileListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res := f.fileList
	if dir != "" && res.Dir == "" {
		res.Dir = dir
	}
	return res, nil
}

func startMockPinnedHub(t *testing.T, handler http.Handler) (HubConfig, func()) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(der)
	fpHex := hex.EncodeToString(fpSum[:])

	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  key,
		}},
	}
	srv.StartTLS()
	cfg := HubConfig{
		Address:     srv.Listener.Addr().String(),
		Fingerprint: fpHex,
		Token:       strings.Repeat("ab", 32),
		Name:        "Mock-Hub",
	}
	return cfg, srv.Close
}

func TestLocalMCPBridgePerSessionIsolationAndHubParamsAndSSE(t *testing.T) {
	type recordedCmd struct {
		Device string          `json:"device"`
		Action string          `json:"action"`
		Params json.RawMessage `json:"params"`
	}
	var (
		mu          sync.Mutex
		cmds        []recordedCmd
		disconnects []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/hub/v1/connect", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Device string `json:"device"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		devID := "222222222222"
		if strings.Contains(strings.ToLower(req.Device), "pc3") {
			devID = "333333333333"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"device": map[string]any{
				"id":   devID,
				"name": req.Device,
				"os":   "windows",
			},
			"capabilities": map[string]any{
				"clipboard":          true,
				"clipboardWriteOnly": true,
				"input":              true,
				"foregroundGuard":    true,
				"mcpFiles":           true,
				"mcpFileStream":      true,
				"mcpWindows":         true,
				"multiDisplay":       true,
			},
		})
	})
	mux.HandleFunc("/hub/v1/disconnect", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Device string `json:"device"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		disconnects = append(disconnects, req.Device)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/hub/v1/command", func(w http.ResponseWriter, r *http.Request) {
		var req recordedCmd
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		cmds = append(cmds, req)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"summary": req.Action + " ok"},
		})
	})

	hubCfg, closeHub := startMockPinnedHub(t, mux)
	defer closeHub()

	bridge := NewLocalMCPBridge(LocalMCPBridgeOptions{
		ListenAddr: "127.0.0.1:0",
		Version:    "test",
		ResolveConfig: func() (HubConfig, error) {
			return hubCfg, nil
		},
	})
	if err := bridge.Sync(); err != nil {
		t.Fatalf("bridge.Sync: %v", err)
	}
	defer bridge.Close()

	mcpURL := bridge.URL()
	postRPC := func(sid string, payload string) (string, RPCResponse) {
		req, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp: %v", err)
		}
		defer resp.Body.Close()
		var out RPCResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode RPCResponse: %v", err)
		}
		return resp.Header.Get("Mcp-Session-Id"), out
	}

	// Client A and Client B initialize separate sessions.
	sidA, _ := postRPC("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	sidB, _ := postRPC("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if sidA == "" || sidB == "" || sidA == sidB {
		t.Fatalf("expected distinct session IDs, got A=%q B=%q", sidA, sidB)
	}

	// Client A connects pc2; Client B connects pc3 — A must NOT be disconnected!
	postRPC(sidA, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"connect_device","arguments":{"device":"pc2"}}}`)
	postRPC(sidB, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"connect_device","arguments":{"device":"pc3"}}}`)

	mu.Lock()
	if len(disconnects) != 0 {
		t.Fatalf("connecting client B unexpectedly disconnected client A: %v", disconnects)
	}
	mu.Unlock()

	// Client A sends middle-click (verifies Hub button passthrough!) -> must target pc2 (222222222222).
	postRPC(sidA, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mouse_action","arguments":{"action":"click","button":"middle","x":0.5,"y":0.5}}}`)
	// Client B sends ASCII type_text with use_clipboard=true (verifies Hub useClipboard passthrough!) -> must target pc3 (333333333333).
	postRPC(sidB, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"keyboard_action","arguments":{"action":"type_text","text":"git status","use_clipboard":true}}}`)

	mu.Lock()
	if len(cmds) != 2 {
		t.Fatalf("recorded %d hub commands, want 2", len(cmds))
	}
	if cmds[0].Device != "222222222222" || cmds[0].Action != "mouse_action" {
		t.Fatalf("client A command routed wrong: %+v", cmds[0])
	}
	var mp HubMouseParams
	if err := json.Unmarshal(cmds[0].Params, &mp); err != nil || mp.Button == nil || *mp.Button != 1 {
		t.Fatalf("expected Hub mouse button=1 (middle), got %s", cmds[0].Params)
	}
	if cmds[1].Device != "333333333333" || cmds[1].Action != "keyboard_action" {
		t.Fatalf("client B command routed wrong: %+v", cmds[1])
	}
	var kp HubKeyboardParams
	if err := json.Unmarshal(cmds[1].Params, &kp); err != nil || !kp.UseClipboard {
		t.Fatalf("expected Hub keyboard useClipboard=true, got %s", cmds[1].Params)
	}
	mu.Unlock()

	// DELETE /mcp for client A disconnects ONLY pc2; client B remains connected to pc3.
	delReq, _ := http.NewRequest(http.MethodDelete, mcpURL, nil)
	delReq.Header.Set("Mcp-Session-Id", sidA)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()

	mu.Lock()
	if len(disconnects) != 1 || disconnects[0] != "222222222222" {
		t.Fatalf("expected only client A (222222222222) disconnected, got %v", disconnects)
	}
	mu.Unlock()

	// Verify GET /mcp SSE stream delivers notifications/tools/list_changed.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, mcpURL, nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /mcp SSE failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /mcp SSE status = %d, want 200", sseResp.StatusCode)
	}

	gotNotify := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data:") {
				gotNotify <- strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				return
			}
		}
	}()
	time.Sleep(40 * time.Millisecond)
	bridge.NotifyToolsChanged()

	select {
	case msg := <-gotNotify:
		if !strings.Contains(msg, "notifications/tools/list_changed") {
			t.Fatalf("unexpected SSE payload: %s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for notifications/tools/list_changed SSE event")
	}
}

func TestEnhancedToolsRegionCropWaitChangeGuardWindowsDisplaysFilesAndAudit(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	srv, err := NewServer(ServerConfig{
		Version:      "test",
		MonitorAddr:  "127.0.0.1:0",
		AuditLogPath: auditPath,
		StepDelay:    time.Millisecond,
		KeyDelay:     time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	frame1 := makeTestPNG(t, 200, 100, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	frame2 := makeTestPNG(t, 200, 100, color.RGBA{R: 220, G: 230, B: 240, A: 255})
	fake := &enhancedFakeSession{
		dev: PublicDevice{ID: "aabbccddeeff", Name: "pc2", OS: "windows", Paired: true},
		caps: Capabilities{
			Clipboard:          true,
			ClipboardWriteOnly: true,
			HostOS:             "windows",
			MultiDisplay:       true,
			ForegroundGuard:    true,
			MCPFiles:           true,
			MCPWindows:         true,
		},
		frames: [][]byte{frame1, frame2},
		frameW: 200,
		frameH: 100,
		displays: DisplayListResult{
			Active:           "0",
			CanSwitchDisplay: true,
			Displays: []DisplayInfo{
				{ID: "0", Name: "Main", Width: 1920, Height: 1080, Primary: true},
				{ID: "1", Name: "Side", Width: 2560, Height: 1440},
			},
		},
		windows: []RemoteWindow{
			{ID: "0x101", App: "code.exe", Title: "main.go - VS Code", Width: 1200, Height: 800, Active: true},
			{ID: "0x202", App: "WeChat", Title: "[protected]", Sensitive: true, Category: "messaging"},
		},
		fileList: FileListResult{
			Dir: `C:\Users\demo\Downloads`,
			Entries: []RemoteFileEntry{
				{Name: "output.png", Path: `C:\Users\demo\Downloads\output.png`, Size: 1024},
			},
		},
	}
	srv.AttachSession(fake)
	ctx := context.Background()

	// 1. capture_screen with region crop (pixel coordinates).
	res, rpcErr := srv.CallTool(ctx, "capture_screen", json.RawMessage(`{"format":"png","region":{"x":20,"y":10,"width":80,"height":40,"coordinate_space":"pixels"}}`))
	if rpcErr != nil || res.IsError || len(res.Content) != 2 {
		t.Fatalf("capture_screen region failed: res=%+v err=%+v", res, rpcErr)
	}
	if !strings.Contains(res.Content[1].Text, `"width": 80`) || !strings.Contains(res.Content[1].Text, `"crop"`) {
		t.Fatalf("expected 80x40 cropped metadata, got: %s", res.Content[1].Text)
	}

	// 2. wait_for_change detects transition from dark frame1 to bright frame2.
	fake.frameIdx = 0
	waitRes, rpcErr := srv.CallTool(ctx, "wait_for_change", json.RawMessage(`{"timeout_ms":1000,"poll_interval_ms":80,"threshold":0.05}`))
	if rpcErr != nil || waitRes.IsError {
		t.Fatalf("wait_for_change failed: %+v %+v", waitRes, rpcErr)
	}
	if !strings.Contains(waitRes.Content[1].Text, `"changed": true`) {
		t.Fatalf("expected wait_for_change changed=true, got: %s", waitRes.Content[1].Text)
	}

	// 3. mouse_action with capture_after_ms returns both text and post-capture image.
	mRes, rpcErr := srv.CallTool(ctx, "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5,"capture_after_ms":10}`))
	if rpcErr != nil || mRes.IsError || len(mRes.Content) != 2 || mRes.Content[1].Type != "image" {
		t.Fatalf("expected text + image from capture_after_ms, got %+v", mRes)
	}

	// 4. clipboard_write with paste=false calls ClipboardWriteOnly without paste.
	cwRes, rpcErr := srv.CallTool(ctx, "clipboard_write", json.RawMessage(`{"text":"hello-only","paste":false}`))
	if rpcErr != nil || cwRes.IsError {
		t.Fatalf("clipboard_write paste=false failed: %+v %+v", cwRes, rpcErr)
	}
	if len(fake.writtenOnly) != 1 || fake.writtenOnly[0] != "hello-only" || len(fake.pasted) != 0 {
		t.Fatalf("expected write-only without paste, got writtenOnly=%v pasted=%v", fake.writtenOnly, fake.pasted)
	}

	// 5. list_displays & switch_display
	ldRes, _ := srv.CallTool(ctx, "list_displays", json.RawMessage(`{}`))
	if ldRes.IsError || !strings.Contains(ldRes.Content[0].Text, `"Side"`) {
		t.Fatalf("list_displays unexpected: %+v", ldRes)
	}
	sdRes, _ := srv.CallTool(ctx, "switch_display", json.RawMessage(`{"display":"1"}`))
	if sdRes.IsError || fake.switchedTo != "1" {
		t.Fatalf("switch_display failed: %+v switchedTo=%q", sdRes, fake.switchedTo)
	}

	// 6. list_windows, focus_window, list_files
	lwRes, _ := srv.CallTool(ctx, "list_windows", json.RawMessage(`{}`))
	if lwRes.IsError || !strings.Contains(lwRes.Content[0].Text, `[protected]`) {
		t.Fatalf("list_windows unexpected: %+v", lwRes)
	}
	fwRes, _ := srv.CallTool(ctx, "focus_window", json.RawMessage(`{"app":"code"}`))
	if fwRes.IsError || fake.focusedReq == nil || fake.focusedReq.App != "code" {
		t.Fatalf("focus_window unexpected: %+v req=%+v", fwRes, fake.focusedReq)
	}
	lfRes, _ := srv.CallTool(ctx, "list_files", json.RawMessage(`{"dir":"downloads"}`))
	if lfRes.IsError || !strings.Contains(lfRes.Content[0].Text, `output.png`) {
		t.Fatalf("list_files unexpected: %+v", lfRes)
	}

	// 7. Direct mode sensitive foreground guard auto-pauses Supervisor and blocks input!
	fake.fgStatus = ForegroundStatus{Supported: true, Sensitive: true, App: "WeChat", Category: "messaging"}
	guardRes, _ := srv.CallTool(ctx, "keyboard_action", json.RawMessage(`{"action":"press_key","key":"Enter"}`))
	if !guardRes.IsError || !strings.Contains(guardRes.Content[0].Text, "WeChat") {
		t.Fatalf("expected direct foreground guard block on WeChat, got: %+v", guardRes)
	}
	if paused, _ := srv.Supervisor().IsPaused(); !paused {
		t.Fatalf("expected Supervisor to be auto-paused after sensitive foreground hit")
	}

	// 8. Persistent audit log wrote entries to disk and reloads cleanly.
	rawAudit, err := os.ReadFile(auditPath)
	if err != nil || !strings.Contains(string(rawAudit), "switch_display") {
		t.Fatalf("expected persistent audit log at %s, err=%v content=%q", auditPath, err, string(rawAudit))
	}
	srv2, err := NewServer(ServerConfig{Version: "test", MonitorAddr: "127.0.0.1:0", AuditLogPath: auditPath})
	if err != nil {
		t.Fatal(err)
	}
	defer srv2.Close()
	if len(srv2.Supervisor().Snapshot().AuditLog) == 0 {
		t.Fatalf("expected reloaded Supervisor to contain persisted audit entries")
	}
}

func TestGroupListingAndGroupActionOverHub(t *testing.T) {
	pngBytes := makeTestPNG(t, 120, 80, color.RGBA{R: 50, G: 120, B: 200, A: 255})
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)

	var (
		mu       sync.Mutex
		cmdCalls []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hub/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hubName":  "Studio-Host",
			"readOnly": false,
			"groups":   []string{"渲染集群", "办公室"},
			"devices": []map[string]any{
				{"id": "222222222222", "name": "pc2", "os": "windows", "address": "192.168.1.4:48731", "group": "渲染集群", "paired": true, "connected": true, "state": "connected"},
				{"id": "333333333333", "name": "pc3", "os": "darwin", "address": "192.168.1.8:48731", "group": "渲染集群", "paired": true, "connected": true, "state": "connected"},
				{"id": "444444444444", "name": "office-pc", "os": "windows", "address": "192.168.1.9:48731", "group": "办公室", "paired": true, "connected": false, "state": "paired"},
			},
		})
	})
	mux.HandleFunc("POST /hub/v1/connect", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Device string `json:"device"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		devMap := map[string]map[string]any{
			"222222222222": {"id": "222222222222", "name": "pc2", "os": "windows", "address": "192.168.1.4:48731", "group": "渲染集群", "paired": true, "connected": true},
			"333333333333": {"id": "333333333333", "name": "pc3", "os": "darwin", "address": "192.168.1.8:48731", "group": "渲染集群", "paired": true, "connected": true},
		}
		dev := devMap[req.Device]
		if dev == nil {
			dev = map[string]any{"id": req.Device, "name": req.Device, "os": "windows", "paired": true, "connected": true}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"device":       dev,
			"capabilities": map[string]any{"input": true, "clipboard": true, "mcpWindows": true},
		})
	})
	mux.HandleFunc("POST /hub/v1/command", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Device string `json:"device"`
			Action string `json:"action"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		cmdCalls = append(cmdCalls, req.Device+":"+req.Action)
		mu.Unlock()
		switch req.Action {
		case "capture_screen":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"data": map[string]any{
					"mime":        "image/png",
					"imageBase64": pngB64,
					"width":       120,
					"height":      80,
					"frameWidth":  120,
					"frameHeight": 80,
				},
			})
		case "keyboard_action":
			if req.Device == "333333333333" {
				// Simulate foreground sensitive-app pause on pc3 while pc2 succeeds.
				w.WriteHeader(http.StatusLocked)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":     false,
					"paused": true,
					"error":  "检测到敏感应用（WeChat），已自动暂停 AI",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"data": map[string]any{"summary": "typed"},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{}})
		}
	})
	mux.HandleFunc("POST /hub/v1/disconnect", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	hubCfg, closeHub := startMockPinnedHub(t, mux)
	defer closeHub()

	hubClient, err := NewHubClient(hubCfg, "test-caller")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		Version:     "test",
		MonitorAddr: "127.0.0.1:0",
		Hub:         hubClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx := WithMCPSessionID(context.Background(), "group-test-client")

	// 1. list_devices with group filter returns only the 2 devices in 渲染集群 + groups list.
	ldRes, rpcErr := srv.CallTool(ctx, "list_devices", json.RawMessage(`{"group":"渲染集群"}`))
	if rpcErr != nil || ldRes.IsError {
		t.Fatalf("list_devices(group) failed: err=%+v res=%+v", rpcErr, ldRes)
	}
	var ldPayload struct {
		Count   int         `json:"count"`
		Groups  []string    `json:"groups"`
		Devices []HubDevice `json:"devices"`
	}
	if err := json.Unmarshal([]byte(ldRes.Content[0].Text), &ldPayload); err != nil {
		t.Fatal(err)
	}
	if ldPayload.Count != 2 || len(ldPayload.Groups) != 2 {
		t.Fatalf("unexpected filtered devices: count=%d groups=%v", ldPayload.Count, ldPayload.Groups)
	}

	// 2. group_action parallel capture_screen captures both devices and returns 2 ImageBlocks!
	capRes, rpcErr := srv.CallTool(ctx, "group_action", json.RawMessage(`{"group":"渲染集群","action":"capture_screen","params":{"format":"png","max_width":640}}`))
	if rpcErr != nil || capRes.IsError {
		t.Fatalf("group_action(capture_screen) failed: err=%+v res=%+v", rpcErr, capRes)
	}
	var capSummary struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	if err := json.Unmarshal([]byte(capRes.Content[0].Text), &capSummary); err != nil {
		t.Fatal(err)
	}
	imgCount := 0
	for _, blk := range capRes.Content {
		if blk.Type == "image" {
			imgCount++
		}
	}
	if capSummary.Total != 2 || capSummary.Succeeded != 2 || imgCount != 2 {
		t.Fatalf("expected 2 succeeded captures & 2 images, got summary=%+v imgCount=%d", capSummary, imgCount)
	}

	// 3. group_action partial failure tolerance: pc2 succeeds, pc3 blocked by sensitive foreground guard.
	kbRes, rpcErr := srv.CallTool(ctx, "group_action", json.RawMessage(`{"group":"渲染集群","action":"keyboard_action","mode":"sequential","params":{"action":"type_text","text":"hello"}}`))
	if rpcErr != nil || kbRes.IsError {
		t.Fatalf("expected partial success (IsError=false), got err=%+v res=%+v", rpcErr, kbRes)
	}
	var kbSummary struct {
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
		Results   []struct {
			DeviceID string `json:"device_id"`
			OK       bool   `json:"ok"`
			Error    string `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(kbRes.Content[0].Text), &kbSummary); err != nil {
		t.Fatal(err)
	}
	if kbSummary.Succeeded != 1 || kbSummary.Failed != 1 || len(kbSummary.Results) != 2 {
		t.Fatalf("expected 1 ok / 1 fail, got %+v", kbSummary)
	}

	// 4. Read-only mode allows group_action capture_screen but rejects mutating keyboard_action.
	roSrv, err := NewServer(ServerConfig{
		Version:     "test",
		MonitorAddr: "127.0.0.1:0",
		ReadOnly:    true,
		Hub:         hubClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer roSrv.Close()
	roBlock, _ := roSrv.CallTool(ctx, "group_action", json.RawMessage(`{"group":"渲染集群","action":"keyboard_action","params":{"action":"press_key","key":"Enter"}}`))
	if !roBlock.IsError || !strings.Contains(roBlock.Content[0].Text, "--read-only") {
		t.Fatalf("expected read-only rejection for mutating group_action, got: %+v", roBlock)
	}
	roCap, _ := roSrv.CallTool(ctx, "group_action", json.RawMessage(`{"group":"渲染集群","action":"capture_screen"}`))
	if roCap.IsError {
		t.Fatalf("expected read-only group_action capture_screen to succeed, got: %+v", roCap)
	}
}
