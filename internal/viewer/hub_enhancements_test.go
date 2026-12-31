package viewer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/transfer"
)

func TestHubCustomSensitiveGuardRulesAuditLogAndStreamingFetch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfgDir := t.TempDir()
	mgr := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:       cfgDir,
		bindHost:        "127.0.0.1",
		allowZeroPort:   true,
		disableLocalMCP: true,
	})
	defer mgr.Close()

	// 1. Update custom sensitive guard keywords and verify persistence & normalization.
	extra := []string{"  Feishu ", "dingtalk", "FEISHU", "x"} // "x" (<2 chars) filtered, deduped
	allow := []string{"WeChat"}
	snap, err := mgr.updateConfig(hubConfigUpdateRequest{
		Enabled:            ptrBool(true),
		Port:               ptrUint16(0),
		SensitiveExtraApps: &extra,
		SensitiveAllowApps: &allow,
	})
	if err != nil {
		t.Fatalf("updateConfig: %v", err)
	}
	if len(snap.SensitiveExtraApps) != 2 || snap.SensitiveExtraApps[0] != "feishu" || snap.SensitiveExtraApps[1] != "dingtalk" {
		t.Fatalf("unexpected SensitiveExtraApps: %+v", snap.SensitiveExtraApps)
	}
	if len(snap.SensitiveAllowApps) != 1 || snap.SensitiveAllowApps[0] != "wechat" {
		t.Fatalf("unexpected SensitiveAllowApps: %+v", snap.SensitiveAllowApps)
	}

	// Verify reload from disk restores custom keywords.
	mgrReloaded := newHubManagerWithOptions(ctx, nil, hubManagerOptions{
		configDir:       cfgDir,
		bindHost:        "127.0.0.1",
		allowZeroPort:   true,
		disableLocalMCP: true,
	})
	defer mgrReloaded.Close()
	snap2 := mgrReloaded.configSnapshot()
	if len(snap2.SensitiveExtraApps) != 2 || len(snap2.SensitiveAllowApps) != 1 {
		t.Fatalf("custom guard rules did not persist: extra=%v allow=%v", snap2.SensitiveExtraApps, snap2.SensitiveAllowApps)
	}

	// 2. Verify persistent Hub audit log writes to disk and serves GET /api/hub/audit.
	mgr.recordAudit(HubAuditEntry{
		Caller:     "eagle",
		DeviceID:   "112233445566",
		DeviceName: "pc2",
		Action:     "list_windows",
		Summary:    "list_windows",
		Outcome:    "ok",
	})
	auditPath := filepath.Join(cfgDir, hubAuditFileName)
	rawAudit, err := os.ReadFile(auditPath)
	if err != nil || !strings.Contains(string(rawAudit), "list_windows") {
		t.Fatalf("expected persisted Hub audit log at %s, err=%v raw=%q", auditPath, err, string(rawAudit))
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/hub/audit?limit=10", nil)
	mgr.handleLocalAudit(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "list_windows") {
		t.Fatalf("GET /api/hub/audit status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Verify zero-JS-buffer HTTPS streaming fetch_file via serveStreamedHostFetchFile.
	wantBytes := bytes.Repeat([]byte("linzhuo-stream-chunk-0123456789\n"), 2048)
	baseInvite, hostCert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatal(err)
	}
	const wantSession = "sess-stream-1"

	mockHost := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != host.MCPFileDownloadPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+baseInvite.Token || r.Header.Get(transfer.SessionHeader) != wantSession {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Linzhuo-Filename", url.PathEscape("render-out.bin"))
		w.Header().Set("X-Linzhuo-Mime-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(wantBytes)
	}))
	mockHost.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{hostCert},
	}
	mockHost.StartTLS()
	defer mockHost.Close()

	invite, err := baseInvite.WithEndpoint(mockHost.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	streamRec := httptest.NewRecorder()
	streamReq := httptest.NewRequest(http.MethodPost, "/hub/v1/fetch-file", nil)
	streamReq.Header.Set("Accept", "application/octet-stream")
	mgr.serveStreamedHostFetchFile(
		streamRec,
		streamReq,
		hubResolvedDevice{ShortID: "112233445566", Name: "pc2"},
		"eagle",
		"latest-download",
		invite.String(),
		wantSession,
	)
	res := streamRec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("streamed fetch status = %d, body = %s", res.StatusCode, string(body))
	}
	gotBytes, _ := io.ReadAll(res.Body)
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("streamed bytes mismatch: got %d bytes, want %d bytes", len(gotBytes), len(wantBytes))
	}
	if res.Header.Get("X-Linzhuo-Filename") != "render-out.bin" {
		t.Fatalf("X-Linzhuo-Filename = %q, want render-out.bin", res.Header.Get("X-Linzhuo-Filename"))
	}

	// Verify new Hub actions are recognized properly.
	for _, act := range []string{"wait_for_change", "list_displays", "switch_display", "list_windows", "focus_window", "list_files"} {
		if !isValidHubAction(act) {
			t.Errorf("isValidHubAction(%q) = false, want true", act)
		}
	}
	if !isMutatingHubAction("switch_display") || !isMutatingHubAction("focus_window") {
		t.Errorf("expected switch_display and focus_window to be mutating")
	}
	if isMutatingHubAction("list_displays") || isMutatingHubAction("list_windows") || isMutatingHubAction("list_files") || isMutatingHubAction("wait_for_change") {
		t.Errorf("read-only hub actions should not be marked mutating")
	}
	var unused json.RawMessage
	if summary := sanitizeHubAction("clipboard_write", json.RawMessage(`{"text":"secret-password","paste":false}`), unused); strings.Contains(summary, "secret-password") {
		t.Fatalf("sanitizeHubAction leaked clipboard text: %q", summary)
	}

	// 4. Verify device groups flow from /api/hub/state into GET /hub/v1/devices.
	statePayload := `{"groups":["渲染集群"," 办公室 "],"devices":[{"id":"112233445566","name":"pc2","os":"windows","address":"192.168.1.4:48731","group":"渲染集群","paired":true}],"sessions":[]}`
	stRec := httptest.NewRecorder()
	stReq := httptest.NewRequest(http.MethodPost, "/api/hub/state", strings.NewReader(statePayload))
	stReq.Header.Set("Content-Type", "application/json")
	mgr.handleLocalState(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("handleLocalState status=%d body=%s", stRec.Code, stRec.Body.String())
	}
	devRec := httptest.NewRecorder()
	devReq := httptest.NewRequest(http.MethodGet, "/hub/v1/devices", nil)
	mgr.handleLANDevices(devRec, devReq)
	if devRec.Code != http.StatusOK {
		t.Fatalf("handleLANDevices status=%d", devRec.Code)
	}
	var devBody struct {
		Groups  []string    `json:"groups"`
		Devices []HubDevice `json:"devices"`
	}
	if err := json.Unmarshal(devRec.Body.Bytes(), &devBody); err != nil {
		t.Fatal(err)
	}
	if len(devBody.Groups) != 2 || len(devBody.Devices) != 1 || devBody.Devices[0].Group != "渲染集群" {
		t.Fatalf("unexpected Hub devices group propagation: groups=%v devices=%+v", devBody.Groups, devBody.Devices)
	}
}

func ptrBool(v bool) *bool       { return &v }
func ptrUint16(v uint16) *uint16 { return &v }
