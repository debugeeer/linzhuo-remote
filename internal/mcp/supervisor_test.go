package mcp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/diag"
)

func postMonitor(t *testing.T, sup *Supervisor, path string) SupervisorState {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, sup.URL()+path, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", path, err)
	}
	req.Header.Set(csrfHeaderName, sup.CSRFToken())
	req.Header.Set("Origin", sup.URL())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST %s status=%d body=%s", path, resp.StatusCode, string(body))
	}
	var st SupervisorState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode %s state: %v", path, err)
	}
	return st
}

func TestHumanTakeoverPauseResumeDisconnect(t *testing.T) {
	tmp := t.TempDir()
	inv := makeTestInvite(t, "192.168.10.60:48731")
	ownerPath := filepath.Join(tmp, "owner-invites.json")
	ownerJSON, _ := json.Marshal([]string{inv.String()})
	if err := os.WriteFile(ownerPath, ownerJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	peersPath := filepath.Join(tmp, "peers.json")
	if err := diag.WritePeersSnapshot(peersPath, diag.PeersSnapshot{
		OwnerPID:  os.Getpid(),
		UpdatedAt: time.Now(),
		Peers: []diag.PeerInfo{
			{ID: hex.EncodeToString(inv.Fingerprint[:]), Name: "Studio-PC", Address: "192.168.10.60:48731", Fingerprint: hex.EncodeToString(inv.Fingerprint[:])},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var activeFake *fakeSession
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Resolver: &DeviceResolver{
			OwnerInvitesPath:   ownerPath,
			PeersSnapshotPaths: []string{peersPath},
			Redactor:           NewSecretRedactor(),
		},
		StepDelay: -1,
		KeyDelay:  -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			activeFake = newFakeSession(target.Public)
			return activeFake, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// Connect and capture initial screen frame.
	res, _ := srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"Studio-PC"}`))
	if res.IsError {
		t.Fatalf("connect_device failed: %s", res.Content[0].Text)
	}
	res, _ = srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("capture_screen failed: %s", res.Content[0].Text)
	}

	// GET /api/frame must now serve the latest captured image.
	frameResp, err := http.Get(srv.MonitorURL() + "/api/frame")
	if err != nil {
		t.Fatalf("GET /api/frame: %v", err)
	}
	frameData, _ := io.ReadAll(frameResp.Body)
	frameResp.Body.Close()
	if frameResp.StatusCode != http.StatusOK || len(frameData) == 0 {
		t.Fatalf("GET /api/frame status=%d len=%d", frameResp.StatusCode, len(frameData))
	}

	// 1. Human clicks Pause / Take Over via POST /api/pause.
	st := postMonitor(t, srv.Supervisor(), "/api/pause")
	if !st.Paused {
		t.Fatalf("expected supervisor state paused=true after /api/pause")
	}
	if activeFake.releaseCount() < 1 {
		t.Fatalf("expected POST /api/pause to call ReleaseAll on active session")
	}

	// All mutating tools must immediately be blocked with a clear human-takeover message.
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"mouse_action", `{"action":"click","x":0.5,"y":0.5}`},
		{"keyboard_action", `{"action":"press_key","key":"Enter"}`},
		{"clipboard_write", `{"text":"hello"}`},
		{"connect_device", `{"device":"Studio-PC"}`},
	} {
		r, rpcErr := srv.CallTool(context.Background(), tc.tool, json.RawMessage(tc.args))
		if rpcErr != nil {
			t.Fatalf("unexpected RPC error for %s: %+v", tc.tool, rpcErr)
		}
		if !r.IsError || !strings.Contains(strings.ToLower(r.Content[0].Text), "paused") {
			t.Errorf("tool %q was not blocked by pause: %+v", tc.tool, r)
		}
	}
	if len(activeFake.snapshotEvents()) != 0 {
		t.Errorf("paused server leaked input events: %+v", activeFake.snapshotEvents())
	}

	// Observation tools remain allowed while paused.
	res, _ = srv.CallTool(context.Background(), "agent_status", json.RawMessage(`{}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, `"paused": true`) {
		t.Errorf("agent_status should report paused=true, got: %+v", res)
	}
	res, _ = srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{}`))
	if res.IsError {
		t.Errorf("capture_screen should remain permitted while paused: %s", res.Content[0].Text)
	}

	// 2. Human clicks Resume via POST /api/resume.
	st = postMonitor(t, srv.Supervisor(), "/api/resume")
	if st.Paused {
		t.Fatalf("expected supervisor state paused=false after /api/resume")
	}

	// Mutating tools must work immediately again.
	res, _ = srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":0.5,"y":0.5}`))
	if res.IsError {
		t.Fatalf("mouse_action after resume failed: %s", res.Content[0].Text)
	}
	if len(activeFake.snapshotEvents()) == 0 {
		t.Fatalf("expected mouse_action events after resume")
	}

	// 3. Human clicks Emergency Disconnect via POST /api/disconnect.
	st = postMonitor(t, srv.Supervisor(), "/api/disconnect")
	if !st.Paused || st.Connected {
		t.Fatalf("expected emergency disconnect to set paused=true and connected=false, got: %+v", st)
	}
	if !activeFake.isClosed() {
		t.Fatalf("expected active session Close() to be called on emergency disconnect")
	}

	// Frame endpoint returns 204 No Content once disconnected.
	frameResp2, err := http.Get(srv.MonitorURL() + "/api/frame")
	if err != nil {
		t.Fatalf("GET /api/frame after disconnect: %v", err)
	}
	frameResp2.Body.Close()
	if frameResp2.StatusCode != http.StatusNoContent {
		t.Errorf("GET /api/frame after disconnect status=%d, want 204", frameResp2.StatusCode)
	}
}

func TestStartPausedBlocksUntilResumed(t *testing.T) {
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		StartPaused: true,
		Resolver:    &DeviceResolver{Redactor: NewSecretRedactor()},
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	fake := newFakeSession(PublicDevice{ID: "aabbccddeeff", Name: "Test", Address: "192.168.1.2:48731", Paired: true})
	srv.AttachSession(fake)

	res, _ := srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"press_key","key":"Enter"}`))
	if !res.IsError || !strings.Contains(strings.ToLower(res.Content[0].Text), "paused") {
		t.Fatalf("expected --start-paused to block keyboard_action, got: %+v", res)
	}

	postMonitor(t, srv.Supervisor(), "/api/resume")
	res, _ = srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"press_key","key":"Enter"}`))
	if res.IsError {
		t.Fatalf("expected keyboard_action to succeed after resume, got: %s", res.Content[0].Text)
	}
}
