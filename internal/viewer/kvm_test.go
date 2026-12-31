package viewer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/host"
	"lanremote/internal/kvm"
	"lanremote/internal/pairing"
)

type stubKVMHook struct {
	closed bool
}

func (*stubKVMHook) SetRemote(bool, int, int) {}
func (*stubKVMHook) WarpAndRelease(int, int)  {}
func (s *stubKVMHook) Close() error {
	s.closed = true
	return nil
}

func TestKVMManagerPersistenceSecretSafetyAndAPI(t *testing.T) {
	dir := t.TempDir()
	inv, _, err := pairing.New(netip.MustParseAddrPort("192.168.1.50:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	// Seed owner-invites.json to verify tokens never leak into kvm-config.json or API JSON.
	invData, _ := json.Marshal([]string{inv.String()})
	if err := os.WriteFile(filepath.Join(dir, ownerInvitesFileName), invData, 0o600); err != nil {
		t.Fatalf("write owner-invites.json: %v", err)
	}

	supported := true
	hookStarts := 0
	var lastHook *stubKVMHook
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newKVMManagerWithOptions(ctx, nil, kvmManagerOptions{
		configDir: dir,
		supported: &supported,
		startHookFn: func(kvm.HookCallbacks) (kvm.InputHook, error) {
			hookStarts++
			h := &stubKVMHook{}
			lastHook = h
			return h, nil
		},
		dialPeerFn: func(dctx context.Context, _ string, _ pairing.Invite, _ kvm.StreamOptions) (*kvm.StreamClient, error) {
			<-dctx.Done()
			return nil, dctx.Err()
		},
		listPeers: func() []host.HubSyncPeerInfo {
			return []host.HubSyncPeerInfo{
				{ID: "aabbccddeeff", FullID: "aabbccddeeff00112233445566778899", Name: "Workstation", OS: "windows", Address: "192.168.1.50:48731", Online: true, HasOwnerInvite: true},
				{ID: "112233445566", FullID: "11223344556600112233445566778899", Name: "MacMini", OS: "darwin", Address: "192.168.1.51:48731", Online: true, HasOwnerInvite: false, TrustedLAN: true},
			}
		},
	})
	defer mgr.Close()

	// Default disabled -> zero hooks installed.
	mgr.StartIfEnabled()
	if hookStarts != 0 {
		t.Fatalf("expected 0 hooks when disabled, got %d", hookStarts)
	}

	// GET /api/kvm/status returns paired peers without any secrets.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/kvm/status", nil)
	mgr.handleLocalStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), inv.Token) || strings.Contains(rec.Body.String(), "lanremote://") {
		t.Fatalf("GET /api/kvm/status leaked secret token: %s", rec.Body.String())
	}
	var st KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.Enabled || !st.Supported || len(st.Peers) != 2 || st.EdgeDelayMs != kvm.DefaultEdgeDelayMs || !st.CornerDeadZone || !st.BlockWhileDragging || st.RequireModifier != kvm.ModifierNone {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	foundLAN := false
	for _, p := range st.Peers {
		if p.ID == "112233445566" && !p.Paired && p.TrustedLAN {
			foundLAN = true
		}
	}
	if !foundLAN {
		t.Fatalf("expected TrustedLAN peer 112233445566 in KVMStatusResponse.Peers: %+v", st.Peers)
	}

	// POST /api/kvm/config enables KVM, deduplicates edges, and persists kvm-config.json cleanly.
	body := `{"enabled":true,"edges":{"right":"aabbccddeeff","left":"aabbccddeeff","top":"112233445566"},"edgeDelayMs":120,"syncClipboard":false}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/config", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalConfig(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST config = %d: %s", rec.Code, rec.Body.String())
	}
	if hookStarts != 1 {
		t.Fatalf("expected hook installed once, got %d", hookStarts)
	}
	var updated KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if !updated.Enabled || updated.EdgeDelayMs != 120 || updated.SyncClipboard {
		t.Fatalf("unexpected updated config: %+v", updated)
	}
	// Duplicate device across left & right must be deduplicated (left wins before right in canonical order).
	if len(updated.Edges) != 2 {
		t.Fatalf("expected 2 unique edge assignments, got %+v", updated.Edges)
	}

	// Verify kvm-config.json on disk contains zero secrets or tokens.
	rawDisk, err := os.ReadFile(filepath.Join(dir, kvmConfigFileName))
	if err != nil {
		t.Fatalf("read kvm-config.json: %v", err)
	}
	if strings.Contains(string(rawDisk), inv.Token) || strings.Contains(string(rawDisk), "lanremote://") {
		t.Fatalf("kvm-config.json leaked secret: %s", string(rawDisk))
	}

	// POST /api/kvm/return succeeds cleanly.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/return", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalReturn(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST return = %d: %s", rec.Code, rec.Body.String())
	}

	// POST /api/kvm/pause toggles and explicitly sets paused state; anti-mis-trigger config persists.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/config", bytes.NewBufferString(`{"edgeDelayMs":220,"cornerDeadZone":false,"blockWhileDragging":false,"requireModifier":"ctrl"}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalConfig(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST anti-mistrigger config = %d: %s", rec.Code, rec.Body.String())
	}
	var antiCfg KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &antiCfg); err != nil {
		t.Fatalf("unmarshal antiCfg: %v", err)
	}
	if antiCfg.EdgeDelayMs != 220 || antiCfg.CornerDeadZone || antiCfg.BlockWhileDragging || antiCfg.RequireModifier != "ctrl" {
		t.Fatalf("unexpected anti-mistrigger status: %+v", antiCfg)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/pause", bytes.NewBufferString(`{"paused":true}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalPause(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST pause = %d: %s", rec.Code, rec.Body.String())
	}
	var pausedResp KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pausedResp); err != nil || !pausedResp.Paused {
		t.Fatalf("expected paused=true, got %+v err=%v", pausedResp, err)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/pause", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalPause(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST toggle pause = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pausedResp); err != nil || pausedResp.Paused {
		t.Fatalf("expected toggled paused=false, got %+v err=%v", pausedResp, err)
	}

	// Disabling KVM uninstalls hooks cleanly.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/kvm/config", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalConfig(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST disable = %d: %s", rec.Code, rec.Body.String())
	}
	if lastHook == nil || !lastHook.closed {
		t.Fatal("expected hook to be closed when KVM is disabled")
	}
}

func TestKVMManagerUnsupportedPlatformRejectsEnable(t *testing.T) {
	supported := false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newKVMManagerWithOptions(ctx, nil, kvmManagerOptions{
		configDir: t.TempDir(),
		supported: &supported,
	})
	defer mgr.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/kvm/config", bytes.NewBufferString(`{"enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalConfig(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when enabling on unsupported platform, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Windows / macOS 主控") {
		t.Fatalf("expected unsupported message to mention Windows / macOS, got %s", rec.Body.String())
	}
}

func TestKVMManagerHookPermissionErrorSurfacesCleanly(t *testing.T) {
	const axErr = "需要在「系统设置 → 隐私与安全性 → 辅助功能」中授予邻桌权限后，才能将此 Mac 作为无界漫游主控端"

	supported := true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := newKVMManagerWithOptions(ctx, nil, kvmManagerOptions{
		configDir: t.TempDir(),
		supported: &supported,
		startHookFn: func(kvm.HookCallbacks) (kvm.InputHook, error) {
			return nil, errors.New(axErr)
		},
		listPeers: func() []host.HubSyncPeerInfo {
			return []host.HubSyncPeerInfo{
				{ID: "aabbccddeeff", FullID: "aabbccddeeff00112233445566778899", Name: "Workstation", OS: "windows", Address: "192.168.1.50:48731", Online: true, HasOwnerInvite: true},
			}
		},
	})
	defer mgr.Close()

	// POST /api/kvm/config with enabled=true and an assigned edge fails with 409
	// carrying the exact Accessibility guidance plus a full intact status snapshot.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/kvm/config", bytes.NewBufferString(`{"enabled":true,"edges":{"right":"aabbccddeeff"}}`))
	req.Header.Set("Content-Type", "application/json")
	mgr.handleLocalConfig(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST config = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	var errSnap KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errSnap); err != nil {
		t.Fatalf("unmarshal 409 snapshot: %v", err)
	}
	if errSnap.Error != axErr {
		t.Fatalf("409 error = %q, want %q", errSnap.Error, axErr)
	}
	if !errSnap.Supported || errSnap.Enabled || len(errSnap.Peers) != 1 {
		t.Fatalf("expected intact status snapshot on 409, got %+v", errSnap)
	}

	// GET /api/kvm/status continues surfacing lastError cleanly until resolved.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/kvm/status", nil)
	mgr.handleLocalStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	var st KVMStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.Error != axErr || st.Enabled {
		t.Fatalf("expected GET status to surface lastError with enabled=false, got %+v", st)
	}
}
