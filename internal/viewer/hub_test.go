package viewer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
)

func parseHubTestURI(t *testing.T, raw string) (hostPort, fingerprint, token string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse hub URI %q: %v", raw, err)
	}
	if u.Scheme != "linzhuo-hub" {
		t.Fatalf("scheme = %q, want linzhuo-hub", u.Scheme)
	}
	fp := strings.TrimPrefix(u.Path, "/")
	if len(fp) != 64 || !isValidHex64(fp) {
		t.Fatalf("invalid 64-hex fingerprint %q in %q", fp, raw)
	}
	tok := u.Fragment
	if len(tok) != 64 || !isValidHex64(tok) {
		t.Fatalf("invalid 64-hex token %q in %q", tok, raw)
	}
	return u.Host, fp, tok
}

func pinnedHubClient(t *testing.T, wantFP string) *http.Client {
	t.Helper()
	wantBytes, err := hex.DecodeString(wantFP)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS13,
				InsecureSkipVerify: true,
				VerifyConnection: func(state tls.ConnectionState) error {
					if state.Version != tls.VersionTLS13 {
						return errors.New("expected TLS 1.3")
					}
					if len(state.PeerCertificates) != 1 {
						return errors.New("expected single leaf cert")
					}
					got := sha256.Sum256(state.PeerCertificates[0].Raw)
					if subtle.ConstantTimeCompare(got[:], wantBytes) != 1 {
						return pairing.ErrFingerprint
					}
					return nil
				},
			},
		},
	}
}

func hubDoJSON(t *testing.T, client *http.Client, method, endpoint, token string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, endpoint, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, endpoint, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s %s response (status %d): %v", method, endpoint, resp.StatusCode, err)
	}
	return resp.StatusCode, out
}

func TestHubDefaultDisabledAndCertReuse(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Pre-create host-identity.pem so Hub reuses Linzhuo's existing TLS identity.
	hostIdentityPath := filepath.Join(cfgDir, hostIdentityFile)
	wantInvite, _, err := pairing.LoadIdentity(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 48731), hostIdentityPath)
	if err != nil {
		t.Fatal(err)
	}
	wantFP := hex.EncodeToString(wantInvite.Fingerprint[:])

	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
	})
	defer hub.Close()
	hub.StartIfEnabled()

	snap := hub.configSnapshot()
	if snap.Enabled || snap.Running || snap.ListenAddr != "" || snap.HubLink != "" {
		t.Fatalf("default hub must stay disabled with zero open ports: %+v", snap)
	}

	// Enable hub on ephemeral port 0.
	en := true
	zeroPort := uint16(0)
	snap, err = hub.updateConfig(hubConfigUpdateRequest{Enabled: &en, Port: &zeroPort})
	if err != nil {
		t.Fatalf("enable hub: %v", err)
	}
	if !snap.Enabled || !snap.Running || snap.HubLink == "" {
		t.Fatalf("expected hub running with link, got %+v", snap)
	}
	_, gotFP, gotTok := parseHubTestURI(t, snap.HubLink)
	if gotFP != wantFP {
		t.Fatalf("hub fingerprint = %s, want reused host-identity fingerprint %s", gotFP, wantFP)
	}

	// Verify persisted hub-delegation.json exists and has mode 0600 on Unix.
	cfgPath := filepath.Join(cfgDir, hubConfigFileName)
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("expected persisted config at %s: %v", cfgPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("config file mode = %o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk HubConfig
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	if !disk.Enabled || disk.Token != gotTok {
		t.Fatalf("persisted config mismatch: %+v", disk)
	}

	// Also verify fallback generation of hub-identity.pem when host-identity.pem is absent.
	freshDir := t.TempDir()
	hub2 := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     freshDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
	})
	defer hub2.Close()
	snap2, err := hub2.updateConfig(hubConfigUpdateRequest{Enabled: &en, Port: &zeroPort})
	if err != nil {
		t.Fatalf("enable hub2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshDir, hubIdentityFile)); err != nil {
		t.Fatalf("expected auto-generated hub-identity.pem: %v", err)
	}
	parseHubTestURI(t, snap2.HubLink)
}

func TestHubTLS13PinningAuthAndLANOnly(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
	})
	defer hub.Close()
	en := true
	zeroPort := uint16(0)
	snap, err := hub.updateConfig(hubConfigUpdateRequest{Enabled: &en, Port: &zeroPort})
	if err != nil {
		t.Fatal(err)
	}
	hostPort, fp, token := parseHubTestURI(t, snap.HubLink)
	baseURL := "https://" + hostPort

	// 1. Pinned TLS 1.3 client with valid token succeeds.
	goodClient := pinnedHubClient(t, fp)
	code, body := hubDoJSON(t, goodClient, http.MethodGet, baseURL+"/hub/v1/devices", token, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /hub/v1/devices status = %d, want 200 (%v)", code, body)
	}
	if _, ok := body["devices"].([]any); !ok {
		t.Fatalf("expected devices array in response: %v", body)
	}

	// 2. Wrong fingerprint fails TLS verification before HTTP even runs.
	wrongFP := strings.Repeat("a", 64)
	if wrongFP == fp {
		wrongFP = strings.Repeat("b", 64)
	}
	badPinClient := pinnedHubClient(t, wrongFP)
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/hub/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if _, err := badPinClient.Do(req); !errors.Is(err, pairing.ErrFingerprint) {
		t.Fatalf("expected ErrFingerprint for wrong pin, got %v", err)
	}

	// 3. Missing or wrong Bearer token returns 401.
	code, _ = hubDoJSON(t, goodClient, http.MethodGet, baseURL+"/hub/v1/devices", "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", code)
	}
	code, _ = hubDoJSON(t, goodClient, http.MethodGet, baseURL+"/hub/v1/devices", strings.Repeat("0", 64), nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", code)
	}

	// 4. Token rotation immediately invalidates old token and activates new token.
	rotSnap, err := hub.updateConfig(hubConfigUpdateRequest{RotateToken: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _, newToken := parseHubTestURI(t, rotSnap.HubLink)
	if newToken == token {
		t.Fatal("expected rotated token to differ from old token")
	}
	code, _ = hubDoJSON(t, goodClient, http.MethodGet, baseURL+"/hub/v1/devices", token, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("old token after rotation status = %d, want 401", code)
	}
	code, _ = hubDoJSON(t, goodClient, http.MethodGet, baseURL+"/hub/v1/devices", newToken, nil)
	if code != http.StatusOK {
		t.Fatalf("new token after rotation status = %d, want 200", code)
	}

	// 5. LAN-only middleware rejects public IPs and admits private/overlay/loopback IPs.
	handler := hub.lanHandler()
	for _, tc := range []struct {
		remote string
		want   int
	}{
		{"8.8.8.8:54321", http.StatusForbidden},
		{"203.0.113.42:443", http.StatusForbidden},
		{"[2001:4860:4860::8888]:443", http.StatusForbidden},
		{"192.168.1.25:54321", http.StatusOK},
		{"100.64.0.9:54321", http.StatusOK},
		{"127.0.0.1:54321", http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodGet, "https://hub.local/hub/v1/status", nil)
		r.RemoteAddr = tc.remote
		r.Header.Set("Authorization", "Bearer "+newToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("remote %s status = %d, want %d", tc.remote, rec.Code, tc.want)
		}
	}
}

func TestHubSSERoundTripReadOnlyPauseTerminate(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
	})
	defer hub.Close()

	// Spin up loopback desktop server with our test Hub wired in.
	desktop := &desktopEndpoints{key: "test-desktop-key-1234567890", hub: hub}
	server, listener, origin, err := localServer(0, desktop)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveLocal(ctx, server, listener)
	}()
	defer func() {
		cancel()
		<-done
	}()

	loopbackReq := func(method, path string, body any) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, origin+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("X-LanRemote-Desktop", desktop.key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// Verify loopback unauthorized request is rejected.
	anonReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/hub/config", nil)
	anonResp, err := http.DefaultClient.Do(anonReq)
	if err != nil {
		t.Fatal(err)
	}
	anonResp.Body.Close()
	if anonResp.StatusCode != http.StatusForbidden {
		t.Fatalf("anonymous /api/hub/config status = %d, want 403", anonResp.StatusCode)
	}

	// Enable Hub via loopback API on port 0.
	resp := loopbackReq(http.MethodPost, "/api/hub/config", map[string]any{"enabled": true, "port": 0})
	var cfgSnap HubConfigSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&cfgSnap); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !cfgSnap.Running || cfgSnap.HubLink == "" {
		t.Fatalf("enable via loopback failed: status=%d snap=%+v", resp.StatusCode, cfgSnap)
	}
	hostPort, fp, token := parseHubTestURI(t, cfgSnap.HubLink)
	lanBase := "https://" + hostPort
	lanClient := pinnedHubClient(t, fp)

	// Start fake Viewer SSE subscriber that handles connect, disconnect, and command.
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/hub/events", nil)
	sseReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", sseResp.StatusCode)
	}

	releaseEvents := make(chan hubSSEEvent, 8)
	sseReady := make(chan struct{})
	largeBase64 := strings.Repeat("A", 260*1024) // > 128 KiB to verify large screenshot reply body works!

	go func() {
		defer sseResp.Body.Close()
		scanner := bufio.NewScanner(sseResp.Body)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		readyClosed := false
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev hubSSEEvent
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) != nil {
				continue
			}
			if !readyClosed {
				readyClosed = true
				close(sseReady)
			}
			switch ev.Type {
			case "release":
				releaseEvents <- ev
			case "connect":
				r := loopbackReq(http.MethodPost, "/api/hub/reply", map[string]any{
					"reqId": ev.ReqID,
					"ok":    true,
					"data": map[string]any{
						"viewerKey":    "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
						"deviceName":   "Studio-Mac",
						"os":           "darwin",
						"address":      "192.168.1.50:48731",
						"activeTab":    false,
						"capabilities": map[string]bool{"clipboard": true, "input": true},
					},
				})
				r.Body.Close()
			case "disconnect":
				r := loopbackReq(http.MethodPost, "/api/hub/reply", map[string]any{
					"reqId": ev.ReqID,
					"ok":    true,
					"data":  map[string]any{},
				})
				r.Body.Close()
			case "command":
				var data map[string]any
				switch ev.Action {
				case "capture_screen":
					data = map[string]any{
						"mime":        "image/jpeg",
						"imageBase64": largeBase64,
						"width":       1280,
						"height":      720,
						"frameWidth":  2560,
						"frameHeight": 1440,
					}
				case "mouse_action":
					data = map[string]any{"summary": "click (640, 360)"}
				case "keyboard_action":
					data = map[string]any{"summary": "type_text (12 chars)"}
				case "clipboard_read":
					data = map[string]any{"text": "secret-clip-value"}
				case "clipboard_write":
					data = map[string]any{"bytes": 16}
				}
				r := loopbackReq(http.MethodPost, "/api/hub/reply", map[string]any{
					"reqId": ev.ReqID,
					"ok":    true,
					"data":  data,
				})
				r.Body.Close()
			}
		}
	}()

	select {
	case <-sseReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial SSE event")
	}

	// Report live Viewer session + discovered device via POST /api/hub/state.
	fullID := "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
	stResp := loopbackReq(http.MethodPost, "/api/hub/state", map[string]any{
		"sessions": []map[string]any{{
			"key":                fullID,
			"deviceId":           fullID,
			"fingerprint":        fullID,
			"name":               "Studio-Mac",
			"rawName":            "Studio-Mac",
			"os":                 "darwin",
			"address":            "192.168.1.50:48731",
			"connected":          true,
			"hasFrame":           true,
			"activeTab":          false,
			"inputSupported":     true,
			"clipboardSupported": true,
		}},
		"devices": []map[string]any{{
			"id":      fullID,
			"name":    "Studio-Mac",
			"os":      "darwin",
			"address": "192.168.1.50:48731",
			"paired":  true,
		}},
	})
	stResp.Body.Close()

	// Verify GET /hub/v1/devices exposes 12-hex id and zero secrets.
	code, devBody := hubDoJSON(t, lanClient, http.MethodGet, lanBase+"/hub/v1/devices", token, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /hub/v1/devices status = %d", code)
	}
	devList := devBody["devices"].([]any)
	if len(devList) != 1 {
		t.Fatalf("expected 1 device, got %v", devList)
	}
	dev0 := devList[0].(map[string]any)
	if dev0["id"] != "aabbccddeeff" || dev0["state"] != "connected" || dev0["connected"] != true {
		t.Fatalf("unexpected device entry: %v", dev0)
	}

	// Connect via POST /hub/v1/connect by human name.
	code, connBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/connect", token, map[string]any{
		"device": "Studio-Mac",
		"caller": "eagle",
	})
	if code != http.StatusOK || connBody["ok"] != true || connBody["paused"] != false {
		t.Fatalf("connect failed: status=%d body=%v", code, connBody)
	}

	// Execute capture_screen (verifying large >256KiB screenshot payload round-trip!).
	code, capBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "capture_screen",
		"params": map[string]any{"max_width": 1280, "format": "jpeg"},
	})
	if code != http.StatusOK || capBody["ok"] != true {
		t.Fatalf("capture_screen failed: status=%d body=%v", code, capBody)
	}
	capData := capBody["data"].(map[string]any)
	if len(capData["imageBase64"].(string)) != len(largeBase64) {
		t.Fatalf("screenshot payload truncated: got %d want %d", len(capData["imageBase64"].(string)), len(largeBase64))
	}

	// Execute keyboard_action type_text and verify lastAction is sanitized (NEVER leaks raw text!).
	secretText := "SuperSecretPassword!99"
	code, kbBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "keyboard_action",
		"params": map[string]any{"op": "type_text", "text": secretText},
	})
	if code != http.StatusOK || kbBody["ok"] != true {
		t.Fatalf("keyboard_action failed: status=%d body=%v", code, kbBody)
	}
	code, statusBody := hubDoJSON(t, lanClient, http.MethodGet, lanBase+"/hub/v1/status", token, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /hub/v1/status status = %d", code)
	}
	statusRaw, _ := json.Marshal(statusBody)
	if strings.Contains(string(statusRaw), secretText) {
		t.Fatalf("raw typed text leaked into /hub/v1/status: %s", statusRaw)
	}
	if !strings.Contains(string(statusRaw), "type_text (22 chars)") {
		t.Fatalf("expected sanitized lastAction in status: %s", statusRaw)
	}

	// Enable readOnly mode and verify mutating actions are blocked while capture_screen still succeeds.
	roResp := loopbackReq(http.MethodPost, "/api/hub/config", map[string]any{"readOnly": true})
	roResp.Body.Close()
	code, roErr := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "mouse_action",
		"params": map[string]any{"op": "click", "x": 100, "y": 200},
	})
	if code != http.StatusForbidden || roErr["ok"] != false || roErr["readOnly"] != true {
		t.Fatalf("readOnly should block mouse_action: status=%d body=%v", code, roErr)
	}
	code, _ = hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "capture_screen",
		"params": map[string]any{},
	})
	if code != http.StatusOK {
		t.Fatalf("capture_screen should still succeed in readOnly mode, got %d", code)
	}
	roOffResp := loopbackReq(http.MethodPost, "/api/hub/config", map[string]any{"readOnly": false})
	roOffResp.Body.Close()

	// Pause via POST /api/hub/intervene -> emits release SSE event, blocks mutating commands, allows capture_screen.
	pResp := loopbackReq(http.MethodPost, "/api/hub/intervene", map[string]any{
		"deviceId": "aabbccddeeff",
		"action":   "pause",
		"reason":   "机主双击 Esc 接管控制",
	})
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("intervene pause status = %d", pResp.StatusCode)
	}
	select {
	case ev := <-releaseEvents:
		if ev.Device == nil || ev.Device.ID != "aabbccddeeff" {
			t.Fatalf("unexpected release event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE release event on pause")
	}

	code, pauseBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "clipboard_write",
		"params": map[string]any{"text": "hello"},
	})
	if code != http.StatusConflict || pauseBody["ok"] != false || pauseBody["paused"] != true {
		t.Fatalf("paused session must block mutating command: status=%d body=%v", code, pauseBody)
	}
	code, _ = hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "capture_screen",
		"params": map[string]any{},
	})
	if code != http.StatusOK {
		t.Fatalf("capture_screen should still succeed while paused, got %d", code)
	}

	// Resume via POST /api/hub/intervene -> mutating commands succeed again.
	resResp := loopbackReq(http.MethodPost, "/api/hub/intervene", map[string]any{
		"deviceId": "aabbccddeeff",
		"action":   "resume",
	})
	resResp.Body.Close()
	code, clickBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "mouse_action",
		"params": map[string]any{"op": "click", "x": 640, "y": 360},
	})
	if code != http.StatusOK || clickBody["ok"] != true {
		t.Fatalf("mouse_action after resume failed: status=%d body=%v", code, clickBody)
	}

	// Terminate via POST /api/hub/intervene -> rejects ALL commands (including capture_screen) until reconnected.
	termResp := loopbackReq(http.MethodPost, "/api/hub/intervene", map[string]any{
		"deviceId": "aabbccddeeff",
		"action":   "terminate",
	})
	termResp.Body.Close()
	code, termBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/command", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
		"action": "capture_screen",
		"params": map[string]any{},
	})
	if code != http.StatusConflict || termBody["ok"] != false || termBody["terminated"] != true {
		t.Fatalf("terminated session must block all commands: status=%d body=%v", code, termBody)
	}

	// Enable autoPause and reconnect -> new delegation starts paused.
	apResp := loopbackReq(http.MethodPost, "/api/hub/config", map[string]any{"autoPause": true})
	apResp.Body.Close()
	code, reconnBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/connect", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
	})
	if code != http.StatusOK || reconnBody["ok"] != true || reconnBody["paused"] != true {
		t.Fatalf("expected autoPause=true on reconnect: status=%d body=%v", code, reconnBody)
	}

	// Disconnect via POST /hub/v1/disconnect -> clears delegation cleanly.
	code, discBody := hubDoJSON(t, lanClient, http.MethodPost, lanBase+"/hub/v1/disconnect", token, map[string]any{
		"device": "aabbccddeeff",
		"caller": "eagle",
	})
	if code != http.StatusOK || discBody["ok"] != true {
		t.Fatalf("disconnect failed: status=%d body=%v", code, discBody)
	}
	code, afterStatus := hubDoJSON(t, lanClient, http.MethodGet, lanBase+"/hub/v1/status", token, nil)
	if code != http.StatusOK || len(afterStatus["sessions"].([]any)) != 0 {
		t.Fatalf("expected 0 active sessions after disconnect: %v", afterStatus)
	}
}

func TestHubAutoSaveLocalCredentialAndCleanup(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
	})
	defer hub.Close()

	// 1. Enabling Hub auto-saves <configDir>/mcp-hub.json with reachable address & 0600 mode.
	en := true
	zeroPort := uint16(0)
	snap, err := hub.updateConfig(hubConfigUpdateRequest{Enabled: &en, Port: &zeroPort})
	if err != nil {
		t.Fatalf("enable hub: %v", err)
	}
	if !snap.LocalSaved || snap.DefaultCommand == "" || snap.HubName == "" {
		t.Fatalf("expected LocalSaved/DefaultCommand/HubName populated: %+v", snap)
	}
	credPath := filepath.Join(cfgDir, mcpHubFileName)
	info, err := os.Stat(credPath)
	if err != nil {
		t.Fatalf("expected auto-saved %s: %v", credPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mcp-hub.json mode = %o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	var cred localMCPHubCredential
	if err := json.Unmarshal(raw, &cred); err != nil {
		t.Fatalf("decode local mcp-hub.json: %v", err)
	}
	_, wantFP, wantTok := parseHubTestURI(t, snap.HubLink)
	if cred.Fingerprint != wantFP || cred.Token != wantTok || cred.Name == "" {
		t.Fatalf("unexpected auto-saved local credential: %+v", cred)
	}

	// Verify the auto-saved local address is directly reachable over pinned TLS 1.3.
	localClient := pinnedHubClient(t, cred.Fingerprint)
	code, body := hubDoJSON(t, localClient, http.MethodGet, "https://"+cred.Address+"/hub/v1/devices", cred.Token, nil)
	if code != http.StatusOK {
		t.Fatalf("auto-saved local address %s failed: status=%d body=%v", cred.Address, code, body)
	}

	// 2. Rotating token automatically updates local mcp-hub.json.
	rotSnap, err := hub.updateConfig(hubConfigUpdateRequest{RotateToken: true})
	if err != nil {
		t.Fatalf("rotate token: %v", err)
	}
	_, _, newTok := parseHubTestURI(t, rotSnap.HubLink)
	raw, _ = os.ReadFile(credPath)
	if err := json.Unmarshal(raw, &cred); err != nil {
		t.Fatal(err)
	}
	if cred.Token != newTok {
		t.Fatalf("local mcp-hub.json token not updated after rotation")
	}

	// 3. Disabling Hub removes local mcp-hub.json because it belongs to this Hub.
	dis := false
	if _, err := hub.updateConfig(hubConfigUpdateRequest{Enabled: &dis}); err != nil {
		t.Fatalf("disable hub: %v", err)
	}
	if _, err := os.Stat(credPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected owned mcp-hub.json removed on disable, got err=%v", err)
	}

	// 4. Disabling Hub must NOT delete a foreign Hub's mcp-hub.json.
	foreign := localMCPHubCredential{
		Address:     "192.168.1.99:48739",
		Fingerprint: strings.Repeat("99", 32),
		Token:       strings.Repeat("88", 32),
		Name:        "Other-Hub",
	}
	foreignBytes, _ := json.Marshal(foreign)
	if err := os.WriteFile(credPath, foreignBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.updateConfig(hubConfigUpdateRequest{Enabled: &dis}); err != nil {
		t.Fatalf("disable hub with foreign cred: %v", err)
	}
	if _, err := os.Stat(credPath); err != nil {
		t.Fatalf("foreign mcp-hub.json must not be deleted on disable: %v", err)
	}
}

func TestHubSyncPeerAndRotateRepush(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Seed owner-invites.json with two paired LAN peers (eagle online, pc2 offline later).
	eagleInv, _, err := pairing.New(netip.MustParseAddrPort("192.168.1.6:48731"))
	if err != nil {
		t.Fatal(err)
	}
	pc2Inv, _, err := pairing.New(netip.MustParseAddrPort("192.168.1.7:48731"))
	if err != nil {
		t.Fatal(err)
	}
	eagleID := hex.EncodeToString(eagleInv.Fingerprint[:])[:12]
	pc2ID := hex.EncodeToString(pc2Inv.Fingerprint[:])[:12]
	invitesJSON, _ := json.Marshal([]string{eagleInv.String(), pc2Inv.String()})
	if err := os.WriteFile(filepath.Join(cfgDir, ownerInvitesFileName), invitesJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	var pushMu sync.Mutex
	var pushed []struct {
		addr    string
		token   string
		payload host.HubTrustPayload
	}
	offlinePeers := map[string]bool{}

	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
		advertiseHostFn: func(context.Context) string {
			return "192.168.1.5"
		},
		pushHubTrustFn: func(_ context.Context, inv pairing.Invite, payload host.HubTrustPayload) error {
			pushMu.Lock()
			defer pushMu.Unlock()
			fpPrefix := hex.EncodeToString(inv.Fingerprint[:])[:12]
			if offlinePeers[fpPrefix] {
				return errors.New("无法连接该设备")
			}
			pushed = append(pushed, struct {
				addr    string
				token   string
				payload host.HubTrustPayload
			}{addr: inv.Authority(), token: inv.Token, payload: payload})
			return nil
		},
	})
	defer hub.Close()

	desktop := &desktopEndpoints{key: "test-sync-key-1234567890", hub: hub}
	server, listener, origin, err := localServer(0, desktop)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveLocal(ctx, server, listener)
	}()
	defer func() {
		cancel()
		<-done
	}()

	loopbackJSON := func(method, path string, body any) (int, HubConfigSnapshot) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, origin+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("X-LanRemote-Desktop", desktop.key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var snap HubConfigSnapshot
		if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, snap
	}

	// Enable Hub.
	code, snap := loopbackJSON(http.MethodPost, "/api/hub/config", map[string]any{"enabled": true, "port": 0})
	if code != http.StatusOK || !snap.Running {
		t.Fatalf("enable hub failed: code=%d snap=%+v", code, snap)
	}
	if len(snap.SyncablePeers) != 2 {
		t.Fatalf("expected 2 syncable peers from owner-invites.json, got %+v", snap.SyncablePeers)
	}

	// 1. 1-click sync eagle with live updated address.
	code, snap = loopbackJSON(http.MethodPost, "/api/hub/sync-peer", map[string]any{
		"id":      eagleID,
		"name":    "eagle",
		"address": "192.168.1.66:48731",
		"os":      "windows",
		"revoke":  false,
	})
	if code != http.StatusOK {
		t.Fatalf("sync-peer eagle failed: code=%d err=%s", code, snap.Error)
	}
	if _, ok := snap.AuthorizedPeers[eagleID]; !ok {
		t.Fatalf("expected eagle in authorizedPeers: %+v", snap.AuthorizedPeers)
	}
	pushMu.Lock()
	if len(pushed) != 1 || pushed[0].addr != "192.168.1.66:48731" || pushed[0].token != eagleInv.Token || pushed[0].payload.Revoke {
		t.Fatalf("unexpected push call for eagle: %+v", pushed)
	}
	if !strings.HasPrefix(pushed[0].payload.Address, "192.168.1.5:") {
		t.Fatalf("expected LAN advertise host in pushed payload, got %s", pushed[0].payload.Address)
	}
	pushMu.Unlock()

	// Also authorize pc2.
	code, snap = loopbackJSON(http.MethodPost, "/api/hub/sync-peer", map[string]any{
		"id":      pc2ID,
		"name":    "pc2",
		"address": "192.168.1.7:48731",
		"os":      "windows",
		"revoke":  false,
	})
	if code != http.StatusOK || len(snap.AuthorizedPeers) != 2 {
		t.Fatalf("sync-peer pc2 failed: code=%d auth=%+v", code, snap.AuthorizedPeers)
	}

	// 2. Rotate token with pc2 offline -> eagle gets new token, pc2 reported in syncWarnings!
	pushMu.Lock()
	offlinePeers[pc2ID] = true
	pushed = nil
	pushMu.Unlock()

	code, rotSnap := loopbackJSON(http.MethodPost, "/api/hub/config", map[string]any{"rotateToken": true})
	if code != http.StatusOK {
		t.Fatalf("rotateToken failed: code=%d err=%s", code, rotSnap.Error)
	}
	if len(rotSnap.SyncWarnings) != 1 || !strings.Contains(rotSnap.SyncWarnings[0], "pc2") {
		t.Fatalf("expected sync warning naming offline peer pc2, got %+v", rotSnap.SyncWarnings)
	}
	pushMu.Lock()
	if len(pushed) != 1 || pushed[0].token != eagleInv.Token {
		t.Fatalf("expected online peer eagle to receive rotated token, got %+v", pushed)
	}
	pushMu.Unlock()

	// 3. Revoke eagle -> pushes Revoke=true and removes from authorizedPeers.
	pushMu.Lock()
	pushed = nil
	pushMu.Unlock()

	code, revSnap := loopbackJSON(http.MethodPost, "/api/hub/sync-peer", map[string]any{
		"id":     eagleID,
		"name":   "eagle",
		"revoke": true,
	})
	if code != http.StatusOK {
		t.Fatalf("revoke eagle failed: code=%d err=%s", code, revSnap.Error)
	}
	if _, still := revSnap.AuthorizedPeers[eagleID]; still {
		t.Fatalf("expected eagle removed from authorizedPeers: %+v", revSnap.AuthorizedPeers)
	}
	pushMu.Lock()
	if len(pushed) != 1 || !pushed[0].payload.Revoke {
		t.Fatalf("expected revoke push to eagle, got %+v", pushed)
	}
	pushMu.Unlock()
}

func TestHubSyncConnectedSessionWithoutOwnerInvite(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Note: NO owner-invites.json! Peer is connected via normal LAN approval.
	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:     cfgDir,
		bindHost:      "127.0.0.1",
		allowZeroPort: true,
		advertiseHostFn: func(context.Context) string {
			return "192.168.1.5"
		},
	})
	defer hub.Close()

	desktop := &desktopEndpoints{key: "test-session-sync-key-1234", hub: hub}
	server, listener, origin, err := localServer(0, desktop)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveLocal(ctx, server, listener)
	}()
	defer func() {
		cancel()
		<-done
	}()

	loopbackJSON := func(method, path string, body any) (int, HubConfigSnapshot) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, origin+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("X-LanRemote-Desktop", desktop.key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var snap HubConfigSnapshot
		if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, snap
	}

	// Open fake Viewer SSE listener to simulate Host browser tab forwarding hub-trust over DataChannel.
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/hub/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	var evMu sync.Mutex
	var receivedTrusts []host.HubTrustPayload
	sseReady := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
		signaled := false
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev hubSSEEvent
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) != nil {
				continue
			}
			if !signaled {
				signaled = true
				close(sseReady)
			}
			if ev.Type != "hub-trust" {
				continue
			}
			var payload host.HubTrustPayload
			_ = json.Unmarshal(ev.Params, &payload)
			evMu.Lock()
			receivedTrusts = append(receivedTrusts, payload)
			evMu.Unlock()

			replyBody, _ := json.Marshal(hubReplyPayload{
				ReqID: ev.ReqID,
				OK:    true,
				Data:  json.RawMessage(`{"revoked":false}`),
			})
			rReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/hub/reply", bytes.NewReader(replyBody))
			rReq.Header.Set("Origin", origin)
			rReq.Header.Set("X-LanRemote-Desktop", desktop.key)
			rReq.Header.Set("Content-Type", "application/json")
			if rResp, err := http.DefaultClient.Do(rReq); err == nil {
				_ = rResp.Body.Close()
			}
		}
	}()
	select {
	case <-sseReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SSE handshake")
	}

	// Report live connected tab for eagle (remembered LAN approval, no owner-invites.json).
	eagleFullFP := strings.Repeat("5a", 32)
	eagleID := eagleFullFP[:12]
	stateBody, _ := json.Marshal(map[string]any{
		"sessions": []map[string]any{{
			"key":         eagleFullFP,
			"deviceId":    eagleFullFP,
			"fingerprint": eagleFullFP,
			"name":        "eagle",
			"os":          "windows",
			"address":     "192.168.1.6:48731",
			"connected":   true,
			"hasFrame":    true,
		}},
		"devices": []map[string]any{},
	})
	stReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/hub/state", bytes.NewReader(stateBody))
	stReq.Header.Set("Origin", origin)
	stReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	stReq.Header.Set("Content-Type", "application/json")
	stResp, err := http.DefaultClient.Do(stReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = stResp.Body.Close()

	// Enable Hub and confirm eagle appears with CanSync=true despite HasOwnerInvite=false.
	code, snap := loopbackJSON(http.MethodPost, "/api/hub/config", map[string]any{"enabled": true, "port": 0})
	if code != http.StatusOK || !snap.Running {
		t.Fatalf("enable hub failed: code=%d snap=%+v", code, snap)
	}
	if len(snap.SyncablePeers) != 1 || snap.SyncablePeers[0].ID != eagleID ||
		!snap.SyncablePeers[0].Connected || snap.SyncablePeers[0].HasOwnerInvite || !snap.SyncablePeers[0].CanSync {
		t.Fatalf("expected connected peer with CanSync=true and HasOwnerInvite=false, got %+v", snap.SyncablePeers)
	}

	// 1. 1-click Authorize dispatches SSE hub-trust over active WebRTC control channel with PromptSetup=true.
	code, snap = loopbackJSON(http.MethodPost, "/api/hub/sync-peer", map[string]any{
		"id":      eagleID,
		"name":    "eagle",
		"address": "192.168.1.6:48731",
		"os":      "windows",
		"revoke":  false,
	})
	if code != http.StatusOK {
		t.Fatalf("sync-peer via session failed: code=%d err=%s", code, snap.Error)
	}
	if _, ok := snap.AuthorizedPeers[eagleID]; !ok {
		t.Fatalf("expected eagle authorized via session: %+v", snap.AuthorizedPeers)
	}
	evMu.Lock()
	if len(receivedTrusts) != 1 || receivedTrusts[0].Revoke || !receivedTrusts[0].PromptSetup || !strings.HasPrefix(receivedTrusts[0].Address, "192.168.1.5:") {
		t.Fatalf("unexpected SSE hub-trust payload: %+v", receivedTrusts)
	}
	firstTok := receivedTrusts[0].Token
	evMu.Unlock()

	// 2. Token rotation re-pushes connected peer silently (PromptSetup=false) with new token.
	code, rotSnap := loopbackJSON(http.MethodPost, "/api/hub/config", map[string]any{"rotateToken": true})
	if code != http.StatusOK || len(rotSnap.SyncWarnings) != 0 {
		t.Fatalf("rotateToken via session failed: code=%d warnings=%+v", code, rotSnap.SyncWarnings)
	}
	evMu.Lock()
	if len(receivedTrusts) != 2 || receivedTrusts[1].Token == firstTok || receivedTrusts[1].Revoke || receivedTrusts[1].PromptSetup {
		t.Fatalf("expected silent rotated token over SSE hub-trust, got %+v", receivedTrusts)
	}
	evMu.Unlock()

	// 3. Revoke sends SSE hub-trust with Revoke=true and removes from authorizedPeers.
	code, revSnap := loopbackJSON(http.MethodPost, "/api/hub/sync-peer", map[string]any{
		"id":     eagleID,
		"name":   "eagle",
		"revoke": true,
	})
	if code != http.StatusOK || len(revSnap.SyncWarnings) != 0 {
		t.Fatalf("revoke via session failed: code=%d warnings=%+v", code, revSnap.SyncWarnings)
	}
	if _, still := revSnap.AuthorizedPeers[eagleID]; still {
		t.Fatalf("expected eagle removed from authorizedPeers: %+v", revSnap.AuthorizedPeers)
	}
	evMu.Lock()
	if len(receivedTrusts) != 3 || !receivedTrusts[2].Revoke {
		t.Fatalf("expected revoke SSE hub-trust payload, got %+v", receivedTrusts)
	}
	evMu.Unlock()

	// 4. Loopback Hub address guard refuses pushing 127.0.0.1 to remote peers in production mode.
	prodHub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{configDir: t.TempDir()})
	if err := prodHub.validateRemoteHubAddress("127.0.0.1:48739"); err == nil {
		t.Fatal("expected validateRemoteHubAddress to reject loopback address 127.0.0.1")
	}
	if err := prodHub.validateRemoteHubAddress("192.168.1.5:48739"); err != nil {
		t.Fatalf("expected LAN IP to pass validateRemoteHubAddress, got %v", err)
	}
}

func TestHubSetupPromptWakeAndDismiss(t *testing.T) {
	cfgDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Seed mcp-hub.json so the local Streamable HTTP MCP bridge starts on an ephemeral loopback port.
	credJSON, _ := json.Marshal(localMCPHubCredential{
		Address:     "192.168.1.5:48739",
		Fingerprint: strings.Repeat("ab", 32),
		Token:       strings.Repeat("cd", 32),
		Name:        "Host",
	})
	if err := os.WriteFile(filepath.Join(cfgDir, mcpHubFileName), credJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	broughtCh := make(chan struct{}, 1)
	hub := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir: cfgDir,
		onBringToFront: func() {
			select {
			case broughtCh <- struct{}{}:
			default:
			}
		},
	})
	defer hub.Close()

	desktop := &desktopEndpoints{key: "test-setup-prompt-key-1234", hub: hub}
	server, listener, origin, err := localServer(0, desktop)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveLocal(ctx, server, listener)
	}()
	defer func() {
		cancel()
		<-done
	}()

	hub.StartLocalMCPAndWatch()

	// Open SSE listener first so we catch the live setup-prompt broadcast.
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/hub/events", nil)
	sseReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	promptCh := make(chan *HubSetupPromptPayload, 2)
	sseReady := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		signaled := false
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev hubSSEEvent
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) != nil {
				continue
			}
			if !signaled {
				signaled = true
				close(sseReady)
			}
			if ev.Type == "setup-prompt" && ev.SetupPrompt != nil {
				promptCh <- ev.SetupPrompt
			}
		}
	}()
	<-sseReady

	// Write non-secret hub-setup-prompt.json as LinzhuoService does when receiving hub-trust.
	promptJSON, _ := json.Marshal(host.HubSetupPrompt{
		ID:        "prompt-1234",
		HubName:   "Host",
		HubID:     "abababababab",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err := os.WriteFile(filepath.Join(cfgDir, "hub-setup-prompt.json"), promptJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	hub.triggerSetupPromptCheck()

	select {
	case <-broughtCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected OnBringToFront to be invoked when hub-setup-prompt.json arrived")
	}
	select {
	case p := <-promptCh:
		if p.ID != "prompt-1234" || p.HubName != "Host" || !strings.HasSuffix(p.MCPURL, "/mcp") {
			t.Fatalf("unexpected SSE setup-prompt payload: %+v", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected SSE setup-prompt event")
	}

	// GET /api/hub/local-mcp returns ready=true + pendingPrompt.
	getReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/hub/local-mcp", nil)
	getReq.Header.Set("Origin", origin)
	getReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	var mcpSnap LocalMCPSnapshot
	if err := json.NewDecoder(getResp.Body).Decode(&mcpSnap); err != nil {
		t.Fatal(err)
	}
	_ = getResp.Body.Close()
	if !mcpSnap.Ready || mcpSnap.HubName != "Host" || mcpSnap.PendingPrompt == nil || mcpSnap.PendingPrompt.ID != "prompt-1234" {
		t.Fatalf("unexpected /api/hub/local-mcp snapshot: %+v", mcpSnap)
	}

	// POST /api/hub/setup-prompt/dismiss clears the pending prompt file.
	disReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/hub/setup-prompt/dismiss", strings.NewReader(`{}`))
	disReq.Header.Set("Origin", origin)
	disReq.Header.Set("X-LanRemote-Desktop", desktop.key)
	disReq.Header.Set("Content-Type", "application/json")
	disResp, err := http.DefaultClient.Do(disReq)
	if err != nil {
		t.Fatal(err)
	}
	var disOut struct {
		OK       bool             `json:"ok"`
		LocalMCP LocalMCPSnapshot `json:"localMcp"`
	}
	if err := json.NewDecoder(disResp.Body).Decode(&disOut); err != nil {
		t.Fatal(err)
	}
	_ = disResp.Body.Close()
	if !disOut.OK || disOut.LocalMCP.PendingPrompt != nil {
		t.Fatalf("expected pending prompt dismissed, got %+v", disOut)
	}
}
