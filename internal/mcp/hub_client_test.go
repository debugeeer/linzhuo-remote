package mcp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseHubURIAndConfigPersistence(t *testing.T) {
	validFP := strings.Repeat("a1", 32)
	validToken := strings.Repeat("9f", 32)

	t.Run("valid URIs", func(t *testing.T) {
		cases := []struct {
			raw      string
			wantAddr string
			wantName string
		}{
			{
				raw:      "linzhuo-hub://192.168.1.5:48739/" + validFP + "#" + validToken,
				wantAddr: "192.168.1.5:48739",
			},
			{
				raw:      "  linzhuo-hub://127.0.0.1:48739/" + strings.ToUpper(validFP) + "#" + validToken[:32] + "  ",
				wantAddr: "127.0.0.1:48739",
			},
			{
				raw:      "linzhuo-hub://100.64.12.34:48739/" + validFP + "#" + validToken,
				wantAddr: "100.64.12.34:48739",
			},
			{
				raw:      "linzhuo-hub://[fd00::5]:48739/" + validFP + "#" + validToken,
				wantAddr: "[fd00::5]:48739",
			},
			{
				raw:      "linzhuo-hub://[::1]:48739/" + validFP + "#" + validToken,
				wantAddr: "[::1]:48739",
			},
			{
				raw:      "linzhuo-hub://Host-Desk.local:48739/" + validFP + "?name=HostDesk#" + validToken,
				wantAddr: "host-desk.local:48739",
				wantName: "HostDesk",
			},
		}
		for _, tc := range cases {
			cfg, err := ParseHubURI(tc.raw)
			if err != nil {
				t.Errorf("ParseHubURI(%q) unexpected error: %v", tc.raw, err)
				continue
			}
			if cfg.Address != tc.wantAddr {
				t.Errorf("Address = %q, want %q", cfg.Address, tc.wantAddr)
			}
			if cfg.Fingerprint != validFP {
				t.Errorf("Fingerprint = %q, want lowercase %q", cfg.Fingerprint, validFP)
			}
			if cfg.Name != tc.wantName {
				t.Errorf("Name = %q, want %q", cfg.Name, tc.wantName)
			}
			if cfg.SafeID() != validFP[:12] {
				t.Errorf("SafeID = %q, want %q", cfg.SafeID(), validFP[:12])
			}
		}
	})

	t.Run("invalid URIs never echo token", func(t *testing.T) {
		secretTok := "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567"
		bad := []string{
			"",
			"https://192.168.1.5:48739/" + validFP + "#" + secretTok,
			"lanremote://192.168.1.5:48731?fp=" + validFP + "&token=" + secretTok,
			"linzhuo-hub://user:pass@192.168.1.5:48739/" + validFP + "#" + secretTok,
			"linzhuo-hub://192.168.1.5/" + validFP + "#" + secretTok,
			"linzhuo-hub://192.168.1.5:0/" + validFP + "#" + secretTok,
			"linzhuo-hub://8.8.8.8:48739/" + validFP + "#" + secretTok,
			"linzhuo-hub://[2606:4700:4700::1111]:48739/" + validFP + "#" + secretTok,
			"linzhuo-hub://999.999.999.999:48739/" + validFP + "#" + secretTok,
			"linzhuo-hub://192.168.1.5:48739/abcd#" + secretTok,
			"linzhuo-hub://192.168.1.5:48739/" + strings.Repeat("z", 64) + "#" + secretTok,
			"linzhuo-hub://192.168.1.5:48739/" + validFP + "/extra#" + secretTok,
			"linzhuo-hub://192.168.1.5:48739/" + validFP,
			"linzhuo-hub://192.168.1.5:48739/" + validFP + "#short1234",
			"linzhuo-hub://192.168.1.5:48739/" + validFP + "#" + strings.Repeat("g", 64),
			"linzhuo-hub://192.168.1.5:48739/" + validFP + "?evil=1#" + secretTok,
		}
		for _, raw := range bad {
			_, err := ParseHubURI(raw)
			if err == nil {
				t.Errorf("ParseHubURI(%q) expected error, got nil", raw)
				continue
			}
			if strings.Contains(err.Error(), secretTok) || strings.Contains(err.Error(), "linzhuo-hub://192.168") {
				t.Errorf("ParseHubURI error leaked sensitive URI/token: %v", err)
			}
		}
	})

	t.Run("SaveHubConfig and LoadHubConfig round-trip and ResolveHubConfig", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "Linzhuo", "mcp-hub.json")
		orig := HubConfig{
			Address:     "192.168.1.5:48739",
			Fingerprint: validFP,
			Token:       validToken,
			Name:        "Host",
		}
		if err := SaveHubConfig(cfgPath, orig); err != nil {
			t.Fatalf("SaveHubConfig: %v", err)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("mcp-hub.json permissions = %o, want 0600", perm)
			}
		}

		loaded, err := LoadHubConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadHubConfig: %v", err)
		}
		if loaded != orig {
			t.Fatalf("loaded = %+v, want %+v", loaded, orig)
		}

		// ResolveHubConfig modes: auto, default, explicit json, host:port override.
		for _, flagVal := range []string{"auto", "default", cfgPath} {
			got, err := resolveHubConfigWithDefault(flagVal, cfgPath)
			if err != nil {
				t.Fatalf("resolveHubConfigWithDefault(%q): %v", flagVal, err)
			}
			if got != orig {
				t.Errorf("flag %q got %+v, want %+v", flagVal, got, orig)
			}
		}
		override, err := resolveHubConfigWithDefault("192.168.1.99:48739", cfgPath)
		if err != nil {
			t.Fatalf("host:port override failed: %v", err)
		}
		if override.Address != "192.168.1.99:48739" || override.Fingerprint != orig.Fingerprint || override.Token != orig.Token {
			t.Errorf("unexpected host:port override result: %+v", override)
		}

		// Raw URI passed to --hub must be rejected without leaking token.
		if _, err := resolveHubConfigWithDefault(orig.URI(), cfgPath); err == nil || strings.Contains(err.Error(), validToken) {
			t.Errorf("expected raw URI rejection without token leak, got: %v", err)
		}
	})

	t.Run("RedactSecrets strips linzhuo-hub URI", func(t *testing.T) {
		uri := "linzhuo-hub://192.168.1.5:48739/" + validFP + "#" + validToken
		redacted := RedactSecrets("connect error via " + uri + " failed")
		if strings.Contains(redacted, validToken) || strings.Contains(redacted, validFP) || strings.Contains(redacted, "192.168.1.5") {
			t.Errorf("RedactSecrets leaked Hub URI parts: %q", redacted)
		}
		if !strings.Contains(redacted, "linzhuo-hub://[REDACTED]") {
			t.Errorf("expected linzhuo-hub://[REDACTED] marker, got: %q", redacted)
		}
	})
}

// --- Real TLS 1.3 Mock Hub Server ---

type mockHubServer struct {
	t           *testing.T
	listener    net.Listener
	server      *http.Server
	addr        string
	fingerprint string
	token       string
	cert        tls.Certificate

	mu                 sync.Mutex
	hubName            string
	hubReadOnly        bool
	autoPause          bool
	devices            []HubDevice
	clipboardText      string
	nextCommandPaused  bool
	nextCommandTerm    bool
	nextCommandRO      bool
	nextCommandErr     string
	nextConnectPaused  bool
	nextConnectReason  string
	authHeaderSeen     []string
	connectReqs        []hubConnectRequest
	disconnectReqs     []hubDisconnectRequest
	commandReqs        []recordedHubCommand
	sendFileReqs       []recordedHubSendFile
	fetchFileReqs      []recordedHubFetchFile
	fetchReplyAsBinary bool
	fetchFilename      string
	fetchBytes         []byte
	leakSecretInError  bool
}

type recordedHubSendFile struct {
	Device   string
	Caller   string
	Filename string
	Body     []byte
}

type recordedHubFetchFile struct {
	Device string
	Caller string
	Path   string
}

type recordedHubCommand struct {
	Device string         `json:"device"`
	Caller string         `json:"caller"`
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
}

func makeSelfSignedTLS13Cert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
	tmpl := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

func startMockHubServer(t *testing.T) *mockHubServer {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	cert, fp := makeSelfSignedTLS13Cert(t)
	tokRaw := make([]byte, 32)
	_, _ = rand.Read(tokRaw)
	token := hex.EncodeToString(tokRaw)

	m := &mockHubServer{
		t:           t,
		listener:    ln,
		addr:        ln.Addr().String(),
		fingerprint: fp,
		token:       token,
		cert:        cert,
		hubName:     "Host-Main",
		autoPause:   true,
		clipboardText: "hub-clipboard-hello",
		devices: []HubDevice{
			{
				ID:        "112233445566",
				Name:      "pc2",
				OS:        "windows",
				Address:   "192.168.1.20:48731",
				Paired:    true,
				Connected: true,
				ActiveTab: true,
				State:     "ready",
			},
			{
				ID:        "aabbccddeeff",
				Name:      "mac-studio",
				OS:        "darwin",
				Address:   "192.168.1.30:48731",
				Paired:    true,
				Connected: false,
				ActiveTab: false,
				State:     "ready",
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /hub/v1/devices", m.requireAuth(m.handleDevices))
	mux.HandleFunc("GET /hub/v1/status", m.requireAuth(m.handleStatus))
	mux.HandleFunc("POST /hub/v1/connect", m.requireAuth(m.handleConnect))
	mux.HandleFunc("POST /hub/v1/disconnect", m.requireAuth(m.handleDisconnect))
	mux.HandleFunc("POST /hub/v1/command", m.requireAuth(m.handleCommand))
	mux.HandleFunc("POST /hub/v1/send-file", m.requireAuth(m.handleSendFile))
	mux.HandleFunc("POST /hub/v1/fetch-file", m.requireAuth(m.handleFetchFile))

	m.server = &http.Server{
		Handler: mux,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{cert},
		},
	}
	go func() {
		_ = m.server.ServeTLS(ln, "", "")
	}()
	t.Cleanup(func() {
		_ = m.server.Close()
	})
	return m
}

func (m *mockHubServer) config() HubConfig {
	return HubConfig{
		Address:     m.addr,
		Fingerprint: m.fingerprint,
		Token:       m.token,
		Name:        m.hubName,
	}
}

func (m *mockHubServer) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		m.mu.Lock()
		m.authHeaderSeen = append(m.authHeaderSeen, auth)
		m.mu.Unlock()
		tok, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(tok), []byte(m.token)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unauthorized bearer token"})
			return
		}
		next(w, r)
	}
}

func (m *mockHubServer) handleDevices(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	resp := HubDevicesResponse{
		HubName:  m.hubName,
		ReadOnly: m.hubReadOnly,
		Devices:  append([]HubDevice(nil), m.devices...),
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (m *mockHubServer) handleStatus(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	resp := HubStatusResponse{
		HubName:   m.hubName,
		ReadOnly:  m.hubReadOnly,
		AutoPause: m.autoPause,
		Sessions: []HubStatusSession{
			{DeviceID: "112233445566", Name: "pc2", Caller: "eagle", Connected: true, State: "delegated"},
		},
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (m *mockHubServer) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req hubConnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.connectReqs = append(m.connectReqs, req)
	paused := m.nextConnectPaused
	reason := m.nextConnectReason
	var matched *HubDevice
	for i := range m.devices {
		d := m.devices[i]
		if strings.EqualFold(d.ID, req.Device) || strings.EqualFold(d.Name, req.Device) || strings.EqualFold(d.Address, req.Device) {
			copyDev := d
			matched = &copyDev
			break
		}
	}
	m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if matched == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(HubConnectResponse{OK: false, Error: "device not found on Hub"})
		return
	}
	matched.Connected = true
	matched.Delegated = true
	matched.Caller = req.Caller
	matched.State = "connected"
	_ = json.NewEncoder(w).Encode(HubConnectResponse{
		OK:           true,
		Device:       *matched,
		Paused:       paused,
		PausedReason: reason,
		Capabilities: HubCapabilities{Clipboard: true, Input: !req.ReadOnly},
	})
}

func (m *mockHubServer) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	var req hubDisconnectRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	m.disconnectReqs = append(m.disconnectReqs, req)
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(hubDisconnectResponse{OK: true})
}

func (m *mockHubServer) handleCommand(w http.ResponseWriter, r *http.Request) {
	var rec recordedHubCommand
	if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.commandReqs = append(m.commandReqs, rec)
	paused := m.nextCommandPaused
	term := m.nextCommandTerm
	ro := m.nextCommandRO || m.hubReadOnly
	errMsg := m.nextCommandErr
	leak := m.leakSecretInError
	clip := m.clipboardText
	tok := m.token
	uri := m.config().URI()
	m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if term {
		msg := errMsg
		if leak {
			msg += " leaked=" + tok + " uri=" + uri
		}
		w.WriteHeader(http.StatusGone)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":         false,
			"terminated": true,
			"error":      msg,
		})
		return
	}
	if paused {
		msg := errMsg
		if leak {
			msg += " Bearer " + tok + " " + uri
		}
		w.WriteHeader(http.StatusLocked)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     false,
			"paused": true,
			"error":  msg,
		})
		return
	}
	if ro && (rec.Action == "mouse_action" || rec.Action == "keyboard_action" || rec.Action == "clipboard_write") {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       false,
			"readOnly": true,
			"error":    "Hub is currently in read-only mode",
		})
		return
	}

	switch rec.Action {
	case "capture_screen":
		wPx := 800
		if mw, ok := rec.Params["max_width"].(float64); ok && mw > 0 && int(mw) < wPx {
			wPx = int(mw)
		}
		hPx := (wPx * 9) / 16
		format, _ := rec.Params["format"].(string)
		img := image.NewRGBA(image.Rect(0, 0, wPx, hPx))
		img.Set(1, 1, color.RGBA{R: 20, G: 180, B: 90, A: 255})
		var buf bytes.Buffer
		mime := "image/jpeg"
		if format == "png" {
			mime = "image/png"
			_ = png.Encode(&buf, img)
		} else {
			_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": map[string]any{
				"mime":        mime,
				"imageBase64": base64.StdEncoding.EncodeToString(buf.Bytes()),
				"width":       wPx,
				"height":      hPx,
				"frameWidth":  1920,
				"frameHeight": 1080,
			},
		})
	case "mouse_action":
		op, _ := rec.Params["op"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"summary": "executed mouse " + op},
		})
	case "keyboard_action":
		op, _ := rec.Params["op"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"summary": "executed keyboard " + op},
		})
	case "clipboard_read":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"text": clip},
		})
	case "clipboard_write":
		text, _ := rec.Params["text"].(string)
		m.mu.Lock()
		m.clipboardText = text
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"bytes": len(text)},
		})
	default:
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unknown action"})
	}
}

func (m *mockHubServer) handleSendFile(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	dev := r.Header.Get("X-Linzhuo-Device")
	caller := r.Header.Get("X-Linzhuo-Caller")
	fname, _ := url.PathUnescape(r.Header.Get("X-Linzhuo-Filename"))

	m.mu.Lock()
	m.sendFileReqs = append(m.sendFileReqs, recordedHubSendFile{
		Device:   dev,
		Caller:   caller,
		Filename: fname,
		Body:     body,
	})
	paused := m.nextCommandPaused
	term := m.nextCommandTerm
	ro := m.nextCommandRO || m.hubReadOnly
	errMsg := m.nextCommandErr
	leak := m.leakSecretInError
	tok := m.token
	uri := m.config().URI()
	m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if term {
		msg := errMsg
		if leak {
			msg += " " + tok + " " + uri
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "terminated": true, "error": msg})
		return
	}
	if paused {
		msg := errMsg
		if leak {
			msg += " Bearer " + tok + " " + uri
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "paused": true, "error": msg})
		return
	}
	if ro {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "readOnly": true, "error": "Hub is in read-only mode"})
		return
	}
	sum := sha256.Sum256(body)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true,
		"data": map[string]any{
			"filename":  fname,
			"size":      len(body),
			"sha256":    hex.EncodeToString(sum[:]),
			"remoteDir": "Downloads/Linzhuo",
		},
	})
}

func (m *mockHubServer) handleFetchFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device string `json:"device"`
		Caller string `json:"caller"`
		Path   string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	m.mu.Lock()
	m.fetchFileReqs = append(m.fetchFileReqs, recordedHubFetchFile{
		Device: req.Device,
		Caller: req.Caller,
		Path:   req.Path,
	})
	term := m.nextCommandTerm
	errMsg := m.nextCommandErr
	leak := m.leakSecretInError
	tok := m.token
	uri := m.config().URI()
	asBin := m.fetchReplyAsBinary
	fname := m.fetchFilename
	if fname == "" {
		fname = "hub-remote.pdf"
	}
	data := m.fetchBytes
	if len(data) == 0 {
		data = []byte("%PDF-1.4 mock-hub-fetched-file")
	}
	m.mu.Unlock()

	if term {
		msg := errMsg
		if leak {
			msg += " " + tok + " " + uri
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "terminated": true, "error": msg})
		return
	}
	if strings.Contains(strings.ToLower(req.Path), "mcp-hub.json") {
		msg := "安全策略拒绝读取敏感路径"
		if leak {
			msg += " " + tok + " " + uri
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
		return
	}

	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	if asBin {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Linzhuo-Filename", url.PathEscape(fname))
		w.Header().Set("X-Linzhuo-Mime-Type", "application/pdf")
		w.Header().Set("X-Linzhuo-Sha256", sumHex)
		w.Header().Set("X-Linzhuo-Size", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true,
		"data": map[string]any{
			"filename":      fname,
			"size":          len(data),
			"sha256":        sumHex,
			"mimeType":      "application/pdf",
			"contentBase64": base64.StdEncoding.EncodeToString(data),
		},
	})
}

func TestHubClientTLSPinningAndBearerAuth(t *testing.T) {
	hub := startMockHubServer(t)

	// 1. Matching fingerprint + matching token succeeds.
	goodClient, err := NewHubClient(hub.config(), "eagle")
	if err != nil {
		t.Fatalf("NewHubClient: %v", err)
	}
	defer goodClient.Close()
	devs, err := goodClient.ListDevices(context.Background())
	if err != nil {
		t.Fatalf("ListDevices with pinned cert failed: %v", err)
	}
	if devs.HubName != "Host-Main" || len(devs.Devices) != 2 {
		t.Fatalf("unexpected devices response: %+v", devs)
	}

	// 2. Mismatched SHA-256 certificate fingerprint MUST fail TLS handshake BEFORE sending Bearer token.
	wrongFP := strings.Repeat("00", 32)
	if wrongFP == hub.fingerprint {
		wrongFP = strings.Repeat("ff", 32)
	}
	badFPCfg := hub.config()
	badFPCfg.Fingerprint = wrongFP
	badFPClient, err := NewHubClient(badFPCfg, "eagle")
	if err != nil {
		t.Fatalf("NewHubClient(badFP): %v", err)
	}
	defer badFPClient.Close()

	hub.mu.Lock()
	beforeAuthCount := len(hub.authHeaderSeen)
	hub.mu.Unlock()

	_, err = badFPClient.ListDevices(context.Background())
	if err == nil || !errors.Is(err, ErrHubFingerprint) {
		t.Fatalf("expected ErrHubFingerprint on mismatched cert, got: %v", err)
	}
	hub.mu.Lock()
	afterAuthCount := len(hub.authHeaderSeen)
	hub.mu.Unlock()
	if afterAuthCount != beforeAuthCount {
		t.Fatalf("Bearer token was transmitted despite TLS fingerprint mismatch!")
	}

	// 3. Wrong Bearer token MUST be rejected with HTTP 401 and zero token leakage.
	badTok := strings.Repeat("12", 32)
	if badTok == hub.token {
		badTok = strings.Repeat("34", 32)
	}
	badTokCfg := hub.config()
	badTokCfg.Token = badTok
	badTokClient, err := NewHubClient(badTokCfg, "eagle")
	if err != nil {
		t.Fatalf("NewHubClient(badTok): %v", err)
	}
	defer badTokClient.Close()

	_, err = badTokClient.ListDevices(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected HTTP 401 error for wrong token, got: %v", err)
	}
	if strings.Contains(err.Error(), badTok) || strings.Contains(err.Error(), hub.token) {
		t.Fatalf("401 error leaked Bearer token: %v", err)
	}
}

func TestHubEndToEndMCPToolsRoundTrip(t *testing.T) {
	hub := startMockHubServer(t)
	hub.clipboardText = "safe text + leaked " + hub.config().URI() + " + bare " + hub.token

	client, err := NewHubClient(hub.config(), "eagle")
	if err != nil {
		t.Fatalf("NewHubClient: %v", err)
	}

	var stderr bytes.Buffer
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Hub:         client,
		LogOut:      &stderr,
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	assertNoSecret := func(label, s string) {
		t.Helper()
		if strings.Contains(s, hub.token) || strings.Contains(s, "linzhuo-hub://127.0.0.1") {
			t.Errorf("%s leaked Hub secret:\n%s", label, s)
		}
	}

	// 1. list_devices via Hub.
	res, rpcErr := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
	if rpcErr != nil || res.IsError {
		t.Fatalf("list_devices failed: res=%+v rpcErr=%+v", res, rpcErr)
	}
	assertNoSecret("list_devices", res.Content[0].Text)
	if !strings.Contains(res.Content[0].Text, `"mode": "hub"`) || !strings.Contains(res.Content[0].Text, `"pc2"`) {
		t.Fatalf("list_devices missing expected Hub devices:\n%s", res.Content[0].Text)
	}

	// 2. connect_device via Hub (rejects raw URIs first, then connects cleanly).
	rawHubArgs, _ := json.Marshal(map[string]string{"device": hub.config().URI()})
	if r, _ := srv.CallTool(context.Background(), "connect_device", rawHubArgs); !r.IsError {
		t.Fatalf("connect_device with raw linzhuo-hub:// URI should fail")
	} else {
		assertNoSecret("connect_device(raw)", r.Content[0].Text)
	}

	res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`))
	if res.IsError {
		t.Fatalf("connect_device(pc2) failed: %s", res.Content[0].Text)
	}
	assertNoSecret("connect_device", res.Content[0].Text)

	hub.mu.Lock()
	if len(hub.connectReqs) != 1 || hub.connectReqs[0].Device != "pc2" || hub.connectReqs[0].Caller != "eagle" || hub.connectReqs[0].ReadOnly {
		t.Fatalf("unexpected Hub /connect request: %+v", hub.connectReqs)
	}
	hub.mu.Unlock()

	// 3. agent_status reflects Hub mode + connected device.
	res, _ = srv.CallTool(context.Background(), "agent_status", json.RawMessage(`{}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, `"mode": "hub"`) || !strings.Contains(res.Content[0].Text, `"connected": true`) || !strings.Contains(res.Content[0].Text, `"caller": "eagle"`) {
		t.Fatalf("unexpected agent_status: %+v", res)
	}
	assertNoSecret("agent_status", res.Content[0].Text)

	// 4. capture_screen via Hub (PNG 640px -> 640x360) also updates local supervision monitor frame.
	res, _ = srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{"max_width":640,"format":"png"}`))
	if res.IsError || len(res.Content) != 2 || res.Content[0].Type != "image" || res.Content[0].MimeType != "image/png" {
		t.Fatalf("unexpected capture_screen result: %+v", res)
	}
	imgBytes, err := base64.StdEncoding.DecodeString(res.Content[0].Data)
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	imgCfg, fmtName, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil || fmtName != "png" || imgCfg.Width != 640 || imgCfg.Height != 360 {
		t.Fatalf("unexpected captured PNG: fmt=%q %dx%d err=%v", fmtName, imgCfg.Width, imgCfg.Height, err)
	}
	if snap := srv.Supervisor().Snapshot(); !snap.HasFrame || snap.FrameWidth != 640 || snap.FrameHeight != 360 {
		t.Errorf("local supervisor monitor did not cache Hub frame: %+v", snap)
	}

	// 5. mouse_action: move, click (pixel coords -> normalized), double_click, right_click, drag, scroll.
	for _, args := range []string{
		`{"action":"move","x":0.2,"y":0.3}`,
		`{"action":"click","x":320,"y":180}`,
		`{"action":"double_click","x":0.4,"y":0.5}`,
		`{"action":"right_click","x":0.6,"y":0.7}`,
		`{"action":"drag","x":0.1,"y":0.2,"end_x":0.8,"end_y":0.9}`,
		`{"action":"scroll","x":0.5,"y":0.5,"delta_x":0,"delta_y":240}`,
	} {
		r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(args))
		if r.IsError {
			t.Fatalf("mouse_action(%s) failed: %s", args, r.Content[0].Text)
		}
	}

	// 6. keyboard_action: press_key, hotkey, type_text (secret text must never leak to audit log).
	const secretTyped = "HubPassword!5566"
	for _, args := range []string{
		`{"action":"press_key","key":"Enter"}`,
		`{"action":"hotkey","keys":["Ctrl","Shift","T"]}`,
		`{"action":"type_text","text":"` + secretTyped + `"}`,
	} {
		r, _ := srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(args))
		if r.IsError {
			t.Fatalf("keyboard_action(%s) failed: %s", args, r.Content[0].Text)
		}
	}

	// 7. clipboard_read (must redact Hub token & URI!) and clipboard_write.
	res, _ = srv.CallTool(context.Background(), "clipboard_read", json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("clipboard_read failed: %s", res.Content[0].Text)
	}
	assertNoSecret("clipboard_read", res.Content[0].Text)
	if !strings.Contains(res.Content[0].Text, "linzhuo-hub://[REDACTED]") {
		t.Errorf("clipboard_read did not redact Hub URI:\n%s", res.Content[0].Text)
	}

	const clipSecret = "HubClipSecret!8899"
	clipArgs, _ := json.Marshal(map[string]string{"text": clipSecret})
	res, _ = srv.CallTool(context.Background(), "clipboard_write", clipArgs)
	if res.IsError {
		t.Fatalf("clipboard_write failed: %s", res.Content[0].Text)
	}

	// Inspect recorded wire payloads on the mock Hub.
	hub.mu.Lock()
	cmds := append([]recordedHubCommand(nil), hub.commandReqs...)
	hub.mu.Unlock()
	if len(cmds) != 12 {
		t.Fatalf("expected 12 Hub commands (1 capture + 6 mouse + 3 keyboard + 2 clipboard), got %d", len(cmds))
	}
	// Verify pixel click (320, 180) on 640x360 frame normalized cleanly to (0.5, 0.5).
	clickCmd := cmds[2]
	if clickCmd.Action != "mouse_action" || clickCmd.Params["op"] != "click" || clickCmd.Params["normalized"] != true {
		t.Errorf("unexpected click wire command: %+v", clickCmd)
	}
	if xVal, _ := clickCmd.Params["x"].(float64); math.Abs(xVal-0.5) > 1e-6 {
		t.Errorf("click normalized x = %v, want 0.5", xVal)
	}
	// Verify drag wire fields toX/toY.
	dragCmd := cmds[5]
	if dragCmd.Params["op"] != "drag" || dragCmd.Params["toX"] == nil || dragCmd.Params["toY"] == nil {
		t.Errorf("unexpected drag wire command: %+v", dragCmd)
	}
	// Verify hotkey wire fields keys.
	hotkeyCmd := cmds[8]
	if hotkeyCmd.Action != "keyboard_action" || hotkeyCmd.Params["op"] != "hotkey" {
		t.Errorf("unexpected hotkey wire command: %+v", hotkeyCmd)
	}

	// 8. disconnect_device calls POST /hub/v1/disconnect cleanly.
	res, _ = srv.CallTool(context.Background(), "disconnect_device", json.RawMessage(`{}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, `"status": "disconnected"`) {
		t.Fatalf("disconnect_device failed: %+v", res)
	}
	hub.mu.Lock()
	if len(hub.disconnectReqs) != 1 || hub.disconnectReqs[0].Device != "112233445566" || hub.disconnectReqs[0].Caller != "eagle" {
		t.Fatalf("unexpected Hub /disconnect requests: %+v", hub.disconnectReqs)
	}
	hub.mu.Unlock()

	// Verify supervisor snapshot & audit log contain zero secrets or raw typed/clipboard text.
	snapBytes, _ := json.Marshal(srv.Supervisor().Snapshot())
	snapStr := string(snapBytes)
	assertNoSecret("supervisor snapshot", snapStr)
	if strings.Contains(snapStr, secretTyped) || strings.Contains(snapStr, clipSecret) {
		t.Errorf("audit log leaked raw typed or clipboard text:\n%s", snapStr)
	}
	assertNoSecret("stderr", stderr.String())
}

func TestHubHostPausedTerminatedReadOnlyAndAllowlist(t *testing.T) {
	hub := startMockHubServer(t)

	t.Run("Host paused, Host readOnly, and Host terminated semantics", func(t *testing.T) {
		client, err := NewHubClient(hub.config(), "eagle")
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			StepDelay:   -1,
			KeyDelay:    -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		res, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`))
		if res.IsError {
			t.Fatalf("connect_device failed: %s", res.Content[0].Text)
		}

		// 1. Host paused (with accidental secret in error body) -> actionable message, session stays attached, zero secret leak.
		hub.mu.Lock()
		hub.nextCommandPaused = true
		hub.nextCommandErr = "Host moved local mouse"
		hub.leakSecretInError = true
		hub.mu.Unlock()

		res, _ = srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "Paused by Host operator") {
			t.Fatalf("expected Host paused message, got: %+v", res)
		}
		if strings.Contains(res.Content[0].Text, hub.token) || strings.Contains(res.Content[0].Text, "linzhuo-hub://127.0.0.1") {
			t.Fatalf("Host paused error leaked Hub secret: %s", res.Content[0].Text)
		}
		if !srv.Supervisor().Snapshot().Connected {
			t.Errorf("Host pause should keep HubSession attached until resumed or terminated")
		}

		// 2. Host Hub read-only enforcement -> clear message, session stays attached.
		hub.mu.Lock()
		hub.nextCommandPaused = false
		hub.nextCommandRO = true
		hub.mu.Unlock()

		res, _ = srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"press_key","key":"Enter"}`))
		if !res.IsError || !strings.Contains(strings.ToLower(res.Content[0].Text), "read-only") {
			t.Fatalf("expected Host read-only error, got: %+v", res)
		}

		// 3. Host terminated -> actionable message AND cleanly detaches HubSession without redundant /disconnect.
		hub.mu.Lock()
		hub.nextCommandRO = false
		hub.nextCommandTerm = true
		hub.nextCommandErr = "Operator closed AI delegation"
		discBefore := len(hub.disconnectReqs)
		hub.mu.Unlock()

		res, _ = srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "Terminated by Host operator") {
			t.Fatalf("expected Host terminated message, got: %+v", res)
		}
		if strings.Contains(res.Content[0].Text, hub.token) || strings.Contains(res.Content[0].Text, "linzhuo-hub://127.0.0.1") {
			t.Fatalf("Host terminated error leaked Hub secret: %s", res.Content[0].Text)
		}
		if srv.Supervisor().Snapshot().Connected {
			t.Fatalf("expected terminated HubSession to be detached cleanly")
		}

		// Subsequent tool call sees disconnected state.
		res, _ = srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "connect_device") {
			t.Errorf("expected not-connected error after termination, got: %+v", res)
		}
		hub.mu.Lock()
		hub.nextCommandTerm = false
		hub.leakSecretInError = false
		discAfter := len(hub.disconnectReqs)
		hub.mu.Unlock()
		if discAfter != discBefore {
			t.Errorf("terminated session should not send redundant /disconnect")
		}
	})

	t.Run("Hub --read-only and --allow-device enforcement", func(t *testing.T) {
		hub.mu.Lock()
		hub.connectReqs = nil
		hub.commandReqs = nil
		hub.disconnectReqs = nil
		hub.mu.Unlock()

		client, err := NewHubClient(hub.config(), "observer")
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(ServerConfig{
			MonitorAddr:  "127.0.0.1:0",
			AllowDevices: []string{"pc2"},
			ReadOnly:     true,
			Hub:          client,
			StepDelay:    -1,
			KeyDelay:     -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// list_devices hides mac-studio, shows pc2.
		res, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
		if res.IsError || !strings.Contains(res.Content[0].Text, "pc2") || strings.Contains(res.Content[0].Text, "mac-studio") {
			t.Fatalf("Hub --allow-device filtering failed:\n%s", res.Content[0].Text)
		}

		// Disallowed device is rejected locally before calling /hub/v1/connect.
		res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"mac-studio"}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "--allow-device") {
			t.Fatalf("expected --allow-device block for mac-studio, got: %+v", res)
		}
		hub.mu.Lock()
		if len(hub.connectReqs) != 0 {
			t.Fatalf("disallowed device should not trigger POST /hub/v1/connect")
		}
		hub.mu.Unlock()

		// Allowed device connects in --read-only mode with readOnly: true sent to Hub!
		res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`))
		if res.IsError {
			t.Fatalf("read-only connect_device(pc2) failed: %s", res.Content[0].Text)
		}
		hub.mu.Lock()
		if len(hub.connectReqs) != 1 || !hub.connectReqs[0].ReadOnly || hub.connectReqs[0].Caller != "observer" {
			t.Fatalf("expected Hub /connect with readOnly=true and caller=observer, got: %+v", hub.connectReqs)
		}
		hub.mu.Unlock()

		// capture_screen and clipboard_read succeed.
		if r, _ := srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{}`)); r.IsError {
			t.Fatalf("read-only capture_screen failed: %s", r.Content[0].Text)
		}
		if r, _ := srv.CallTool(context.Background(), "clipboard_read", json.RawMessage(`{}`)); r.IsError {
			t.Fatalf("read-only clipboard_read failed: %s", r.Content[0].Text)
		}

		hub.mu.Lock()
		cmdsBeforeBlocked := len(hub.commandReqs)
		hub.mu.Unlock()

		// mouse_action, keyboard_action, clipboard_write are hard-blocked locally before touching Hub!
		for _, tc := range []struct {
			tool string
			args string
		}{
			{"mouse_action", `{"action":"click","x":0.5,"y":0.5}`},
			{"keyboard_action", `{"action":"press_key","key":"Enter"}`},
			{"clipboard_write", `{"text":"nope"}`},
		} {
			r, _ := srv.CallTool(context.Background(), tc.tool, json.RawMessage(tc.args))
			if !r.IsError || !strings.Contains(r.Content[0].Text, "--read-only") {
				t.Errorf("expected --read-only block for %s, got: %+v", tc.tool, r)
			}
		}

		hub.mu.Lock()
		cmdsAfterBlocked := len(hub.commandReqs)
		hub.mu.Unlock()
		if cmdsAfterBlocked != cmdsBeforeBlocked {
			t.Fatalf("read-only blocked tools must never send requests to Hub")
		}

		// disconnect_device succeeds in --read-only mode.
		if r, _ := srv.CallTool(context.Background(), "disconnect_device", json.RawMessage(`{}`)); r.IsError {
			t.Fatalf("read-only disconnect_device failed: %s", r.Content[0].Text)
		}
		hub.mu.Lock()
		if len(hub.disconnectReqs) != 1 {
			t.Fatalf("expected 1 Hub /disconnect call, got %d", len(hub.disconnectReqs))
		}
		hub.mu.Unlock()
	})

	t.Run("Local supervisor pause, resume, and emergency disconnect in Hub mode", func(t *testing.T) {
		hub.mu.Lock()
		hub.commandReqs = nil
		hub.disconnectReqs = nil
		hub.mu.Unlock()

		client, err := NewHubClient(hub.config(), "eagle")
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Hub:         client,
			StepDelay:   -1,
			KeyDelay:    -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
			t.Fatalf("connect_device failed: %s", r.Content[0].Text)
		}

		// Local operator pauses via local supervision monitor.
		postMonitor(t, srv.Supervisor(), "/api/pause")
		if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`)); !r.IsError || !strings.Contains(strings.ToLower(r.Content[0].Text), "paused") {
			t.Fatalf("expected local pause block in Hub mode, got: %+v", r)
		}
		hub.mu.Lock()
		if len(hub.commandReqs) != 0 {
			t.Fatalf("locally paused Hub mode must not forward mouse_action to Hub")
		}
		hub.mu.Unlock()

		// Local operator resumes -> Hub mouse_action succeeds.
		postMonitor(t, srv.Supervisor(), "/api/resume")
		if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`)); r.IsError {
			t.Fatalf("mouse_action after local resume failed: %s", r.Content[0].Text)
		}

		// Local operator clicks Emergency Disconnect -> Hub receives POST /hub/v1/disconnect.
		st := postMonitor(t, srv.Supervisor(), "/api/disconnect")
		if !st.Paused || st.Connected {
			t.Fatalf("expected emergency disconnect paused=true connected=false, got: %+v", st)
		}
		hub.mu.Lock()
		if len(hub.disconnectReqs) != 1 {
			t.Fatalf("expected Hub /disconnect on local emergency disconnect, got %d", len(hub.disconnectReqs))
		}
		hub.mu.Unlock()
	})
}

func TestResolveHubConfigAutoDiscovery(t *testing.T) {
	const wantMissing = "no saved Linzhuo Hub credentials found; open Linzhuo -> Settings -> AI Hub on your controller PC, enable AI Hub, and click Authorize for this device"

	fpUser := strings.Repeat("aa", 32)
	tokUser := strings.Repeat("11", 32)
	userCfg := HubConfig{
		Address:     "192.168.1.10:48739",
		Fingerprint: fpUser,
		Token:       tokUser,
		Name:        "UserHost",
	}

	fpProg := strings.Repeat("bb", 32)
	tokProg := strings.Repeat("22", 32)
	progCfg := HubConfig{
		Address:     "192.168.1.20:48739",
		Fingerprint: fpProg,
		Token:       tokProg,
		Name:        "ServiceHost",
	}

	t.Run("missing everywhere returns clear user-friendly error", func(t *testing.T) {
		emptyRoot := t.TempDir()
		t.Setenv("APPDATA", emptyRoot)
		t.Setenv("XDG_CONFIG_HOME", emptyRoot)
		t.Setenv("HOME", emptyRoot)
		t.Setenv("ProgramData", emptyRoot)

		for _, flagVal := range []string{"auto", "default"} {
			_, err := ResolveHubConfig(flagVal)
			if err == nil {
				t.Fatalf("ResolveHubConfig(%q) expected error, got nil", flagVal)
			}
			if err.Error() != wantMissing {
				t.Errorf("ResolveHubConfig(%q) error = %q, want %q", flagVal, err.Error(), wantMissing)
			}
		}
	})

	t.Run("loadHubConfigFromPaths falls back and prioritizes first existing path", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "primary", "mcp-hub.json")
		p2 := filepath.Join(dir, "fallback", "mcp-hub.json")

		if _, err := loadHubConfigFromPaths([]string{p1, p2}); err == nil || err.Error() != wantMissing {
			t.Fatalf("expected missing error %q, got %v", wantMissing, err)
		}

		if err := SaveHubConfig(p2, progCfg); err != nil {
			t.Fatalf("SaveHubConfig(p2): %v", err)
		}
		got, err := loadHubConfigFromPaths([]string{p1, p2})
		if err != nil {
			t.Fatalf("fallback load failed: %v", err)
		}
		if got != progCfg {
			t.Errorf("fallback got %+v, want %+v", got, progCfg)
		}

		if err := SaveHubConfig(p1, userCfg); err != nil {
			t.Fatalf("SaveHubConfig(p1): %v", err)
		}
		got, err = loadHubConfigFromPaths([]string{p1, p2})
		if err != nil {
			t.Fatalf("primary load failed: %v", err)
		}
		if got != userCfg {
			t.Errorf("primary got %+v, want %+v", got, userCfg)
		}
	})

	t.Run("Windows ProgramData fallback and UserConfigDir precedence", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows-specific %ProgramData% fallback check")
		}
		userRoot := t.TempDir()
		progRoot := t.TempDir()
		t.Setenv("APPDATA", userRoot)
		t.Setenv("ProgramData", progRoot)

		progPath := filepath.Join(progRoot, "Linzhuo", "mcp-hub.json")
		if gotPath := ProgramDataHubConfigPath(); !strings.EqualFold(gotPath, progPath) {
			t.Fatalf("ProgramDataHubConfigPath() = %q, want %q", gotPath, progPath)
		}

		// Only ProgramData exists -> auto, default, and host:port override all resolve cleanly.
		if err := SaveHubConfig(progPath, progCfg); err != nil {
			t.Fatalf("SaveHubConfig(ProgramData): %v", err)
		}
		for _, flagVal := range []string{"auto", "default"} {
			got, err := ResolveHubConfig(flagVal)
			if err != nil {
				t.Fatalf("ResolveHubConfig(%q) with ProgramData fallback failed: %v", flagVal, err)
			}
			if got != progCfg {
				t.Errorf("ResolveHubConfig(%q) = %+v, want %+v", flagVal, got, progCfg)
			}
		}
		override, err := ResolveHubConfig("192.168.1.99:48739")
		if err != nil {
			t.Fatalf("ResolveHubConfig(host:port) with ProgramData fallback failed: %v", err)
		}
		if override.Address != "192.168.1.99:48739" || override.Fingerprint != progCfg.Fingerprint || override.Token != progCfg.Token {
			t.Errorf("unexpected host:port override via ProgramData: %+v", override)
		}

		// Once UserConfigDir also exists, UserConfigDir takes precedence over ProgramData.
		userPath := filepath.Join(userRoot, "Linzhuo", "mcp-hub.json")
		if err := SaveHubConfig(userPath, userCfg); err != nil {
			t.Fatalf("SaveHubConfig(UserConfigDir): %v", err)
		}
		got, err := ResolveHubConfig("auto")
		if err != nil {
			t.Fatalf("ResolveHubConfig(auto) with both paths failed: %v", err)
		}
		if got != userCfg {
			t.Errorf("ResolveHubConfig(auto) = %+v, want UserConfigDir config %+v", got, userCfg)
		}
	})
}

func TestRunCLIBareHubAndHelp(t *testing.T) {
	t.Run("help exits cleanly on stderr with empty stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := RunCLI([]string{"--help"}, "1.0.0-test", strings.NewReader(""), &stdout, &stderr); err != nil {
			t.Fatalf("RunCLI(--help) unexpected error: %v", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("expected empty stdout for --help, got: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "-hub") {
			t.Errorf("expected flag usage on stderr, got: %q", stderr.String())
		}
	})

	t.Run("bare --hub normalizes to --hub=auto", func(t *testing.T) {
		hub := startMockHubServer(t)
		cfgRoot := t.TempDir()
		t.Setenv("APPDATA", cfgRoot)
		t.Setenv("XDG_CONFIG_HOME", cfgRoot)
		t.Setenv("HOME", cfgRoot)
		t.Setenv("ProgramData", cfgRoot)

		if err := SaveHubConfig("", hub.config()); err != nil {
			t.Fatalf("SaveHubConfig: %v", err)
		}

		rpcIn := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_status","arguments":{}}}` + "\n"
		for _, args := range [][]string{
			{"--hub"},
			{"--hub", "--read-only"},
		} {
			var stdout, stderr bytes.Buffer
			if err := RunCLI(args, "1.0.0-test", strings.NewReader(rpcIn), &stdout, &stderr); err != nil {
				t.Fatalf("RunCLI(%v) failed: %v (stderr=%s)", args, err, stderr.String())
			}
			if !strings.Contains(stdout.String(), `\"mode\": \"hub\"`) {
				t.Errorf("RunCLI(%v) did not enter hub mode: %s", args, stdout.String())
			}
		}
	})
}

func TestHubSendFileAndFetchFileMCPTools(t *testing.T) {
	hub := startMockHubServer(t)
	hub.fetchFilename = "quarterly-report.pdf"
	hub.fetchBytes = []byte("%PDF-1.7 Hub-Fetched-Report-Payload")

	client, err := NewHubClient(hub.config(), "eagle")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Hub:         client,
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	if r, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
		t.Fatalf("connect_device failed: %s", r.Content[0].Text)
	}

	// 1. send_file uploads local file over TLS 1.3 pinned /hub/v1/send-file.
	localSrc := filepath.Join(t.TempDir(), "diagram.png")
	wantSendBytes := []byte("PNG-FAKE-BYTES-FOR-HUB-SEND-FILE")
	if err := os.WriteFile(localSrc, wantSendBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sendArgs, _ := json.Marshal(map[string]string{"local_path": localSrc})
	res, _ := srv.CallTool(context.Background(), "send_file", sendArgs)
	if res.IsError {
		t.Fatalf("send_file failed: %s", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, `"filename": "diagram.png"`) || !strings.Contains(res.Content[0].Text, `"remote_dir": "Downloads/Linzhuo"`) {
		t.Fatalf("unexpected send_file result: %s", res.Content[0].Text)
	}
	hub.mu.Lock()
	if len(hub.sendFileReqs) != 1 || hub.sendFileReqs[0].Filename != "diagram.png" || !bytes.Equal(hub.sendFileReqs[0].Body, wantSendBytes) {
		t.Fatalf("unexpected Hub /send-file request: %+v", hub.sendFileReqs)
	}
	hub.mu.Unlock()

	// 2. fetch_file via Hub binary streaming reply saves atomically to local_dir.
	outDir := t.TempDir()
	hub.mu.Lock()
	hub.fetchReplyAsBinary = true
	hub.mu.Unlock()
	fetchArgs, _ := json.Marshal(map[string]string{"remote_path": "latest-download", "local_dir": outDir})
	res, _ = srv.CallTool(context.Background(), "fetch_file", fetchArgs)
	if res.IsError {
		t.Fatalf("fetch_file (binary) failed: %s", res.Content[0].Text)
	}
	var out1 map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &out1); err != nil {
		t.Fatalf("unmarshal fetch_file result: %v", err)
	}
	if out1["filename"] != "quarterly-report.pdf" || out1["mime_type"] != "application/pdf" {
		t.Fatalf("unexpected fetch_file result: %+v", out1)
	}
	gotBytes, err := os.ReadFile(out1["saved_path"].(string))
	if err != nil || !bytes.Equal(gotBytes, hub.fetchBytes) {
		t.Fatalf("saved fetched bytes mismatch: err=%v got=%q", err, string(gotBytes))
	}

	// 3. Second fetch_file via JSON reply does NOT overwrite existing file (gets unique suffix).
	hub.mu.Lock()
	hub.fetchReplyAsBinary = false
	hub.mu.Unlock()
	res, _ = srv.CallTool(context.Background(), "fetch_file", fetchArgs)
	if res.IsError {
		t.Fatalf("fetch_file (JSON) failed: %s", res.Content[0].Text)
	}
	var out2 map[string]any
	_ = json.Unmarshal([]byte(res.Content[0].Text), &out2)
	if out2["filename"] != "quarterly-report (2).pdf" {
		t.Fatalf("expected non-overwriting filename quarterly-report (2).pdf, got %v", out2["filename"])
	}

	// 4. Secret redaction when remote/Hub returns an error containing token/URI.
	hub.mu.Lock()
	hub.leakSecretInError = true
	hub.mu.Unlock()
	blockedArgs, _ := json.Marshal(map[string]string{"remote_path": `C:\Users\me\AppData\Roaming\Linzhuo\mcp-hub.json`, "local_dir": outDir})
	res, _ = srv.CallTool(context.Background(), "fetch_file", blockedArgs)
	if !res.IsError {
		t.Fatalf("expected error for blocked remote path")
	}
	if strings.Contains(res.Content[0].Text, hub.token) || strings.Contains(res.Content[0].Text, "linzhuo-hub://127.0.0.1") {
		t.Fatalf("fetch_file error leaked Hub secret: %s", res.Content[0].Text)
	}
	hub.mu.Lock()
	hub.leakSecretInError = false
	hub.mu.Unlock()

	// 5. Read-only mode blocks send_file locally before hitting Hub, while allowing fetch_file.
	roClient, err := NewHubClient(hub.config(), "ro-agent")
	if err != nil {
		t.Fatal(err)
	}
	roSrv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		ReadOnly:    true,
		Hub:         roClient,
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer roSrv.Close()

	if r, _ := roSrv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"pc2"}`)); r.IsError {
		t.Fatalf("ro connect_device failed: %s", r.Content[0].Text)
	}
	hub.mu.Lock()
	beforeSend := len(hub.sendFileReqs)
	hub.mu.Unlock()
	if r, _ := roSrv.CallTool(context.Background(), "send_file", sendArgs); !r.IsError || !strings.Contains(r.Content[0].Text, "--read-only") {
		t.Fatalf("expected --read-only block for send_file, got %+v", r)
	}
	hub.mu.Lock()
	if len(hub.sendFileReqs) != beforeSend {
		t.Fatalf("read-only blocked send_file must not hit Hub")
	}
	hub.mu.Unlock()
	if r, _ := roSrv.CallTool(context.Background(), "fetch_file", fetchArgs); r.IsError {
		t.Fatalf("fetch_file should succeed in --read-only mode, got: %s", r.Content[0].Text)
	}
}
