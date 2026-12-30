package mcp

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
)

func makeTestInvite(t *testing.T, addr string) pairing.Invite {
	t.Helper()
	inv, _, err := pairing.New(netip.MustParseAddrPort(addr))
	if err != nil {
		t.Fatalf("pairing.New(%s): %v", addr, err)
	}
	return inv
}

func TestSecretIsolationAndRedaction(t *testing.T) {
	tmp := t.TempDir()
	invA := makeTestInvite(t, "192.168.10.20:48731")
	invB := makeTestInvite(t, "192.168.10.30:48731")
	rawLinkA := invA.String()
	rawLinkB := invB.String()

	ownerPath := filepath.Join(tmp, "owner-invites.json")
	ownerJSON, _ := json.Marshal([]string{rawLinkA, rawLinkB})
	if err := os.WriteFile(ownerPath, ownerJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	peersPath := filepath.Join(tmp, "peers.json")
	snap := diag.PeersSnapshot{
		OwnerPID:  os.Getpid(),
		UpdatedAt: time.Now(),
		Peers: []diag.PeerInfo{
			{
				ID:          hex.EncodeToString(invA.Fingerprint[:]),
				Name:        "Workstation-A",
				Address:     "192.168.10.20:48731",
				Fingerprint: hex.EncodeToString(invA.Fingerprint[:]),
			},
			{
				ID:          hex.EncodeToString(invB.Fingerprint[:]),
				Name:        "Lab-B",
				Address:     "192.168.10.30:48731",
				Fingerprint: hex.EncodeToString(invB.Fingerprint[:]),
			},
		},
	}
	if err := diag.WritePeersSnapshot(peersPath, snap); err != nil {
		t.Fatal(err)
	}

	redactor := NewSecretRedactor()
	resolver := &DeviceResolver{
		OwnerInvitesPath:   ownerPath,
		PeersSnapshotPaths: []string{peersPath},
		Redactor:           redactor,
	}

	var stderr bytes.Buffer
	fake := newFakeSession(PublicDevice{
		ID:      SafeDeviceID(invA.Fingerprint),
		Name:    "Workstation-A",
		Address: "192.168.10.20:48731",
		Paired:  true,
		State:   "connected",
	})
	fake.clipboardText = "copied secret: " + rawLinkA + " and linzhuo-hub://192.168.10.5:48739/" + strings.Repeat("a", 64) + "#" + strings.Repeat("b", 64) + " and Bearer " + invB.Token + " and -----BEGIN PRIVATE KEY-----\nSECRET\n-----END PRIVATE KEY-----"

	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Resolver:    resolver,
		LogOut:      &stderr,
		StepDelay:   -1,
		KeyDelay:    -1,
		Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
			// Simulate a buggy lower layer trying to leak a secret token in an error.
			if target.Public.Name == "Lab-B" {
				return nil, fmt.Errorf("dial failed with %s Authorization: Bearer %s raw=%s", rawLinkB, invB.Token, invB.Token)
			}
			return fake, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	forbiddenSecrets := []string{
		invA.Token,
		invB.Token,
		"lanremote://192.168",
		"linzhuo-hub://192.168",
		strings.Repeat("b", 64),
		srv.Supervisor().CSRFToken(),
		"-----BEGIN PRIVATE KEY-----",
	}
	assertNoSecrets := func(label, payload string) {
		t.Helper()
		for _, secret := range forbiddenSecrets {
			if secret != "" && strings.Contains(payload, secret) {
				t.Errorf("%s leaked secret %q in payload:\n%s", label, secret, payload)
			}
		}
	}

	// 1. list_devices must never contain tokens, full fingerprints, or lanremote:// URLs.
	res, rpcErr := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
	if rpcErr != nil || res.IsError {
		t.Fatalf("list_devices failed: res=%+v rpcErr=%+v", res, rpcErr)
	}
	listText := res.Content[0].Text
	assertNoSecrets("list_devices", listText)
	if !strings.Contains(listText, SafeDeviceID(invA.Fingerprint)) || !strings.Contains(listText, "Workstation-A") {
		t.Fatalf("list_devices missing expected safe device metadata:\n%s", listText)
	}

	// 2. Passing raw lanremote:// or linzhuo-hub:// URL to connect_device must be rejected without echoing token.
	rawArgs, _ := json.Marshal(map[string]string{"device": rawLinkA})
	res, _ = srv.CallTool(context.Background(), "connect_device", rawArgs)
	if !res.IsError {
		t.Fatalf("connect_device with raw lanremote:// URL should have failed")
	}
	assertNoSecrets("connect_device(raw URL)", res.Content[0].Text)

	rawHubArgs, _ := json.Marshal(map[string]string{"device": "linzhuo-hub://192.168.10.5:48739/" + strings.Repeat("a", 64) + "#" + strings.Repeat("b", 64)})
	res, _ = srv.CallTool(context.Background(), "connect_device", rawHubArgs)
	if !res.IsError {
		t.Fatalf("connect_device with raw linzhuo-hub:// URL should have failed")
	}
	assertNoSecrets("connect_device(raw Hub URL)", res.Content[0].Text)

	// 3. Connect failure returning leaked Bearer/raw token must be completely scrubbed.
	res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"Lab-B"}`))
	if !res.IsError {
		t.Fatalf("connect_device(Lab-B) expected simulated error")
	}
	assertNoSecrets("connect_device(error)", res.Content[0].Text)

	// 4. Successful connect via safe ID.
	okArgs, _ := json.Marshal(map[string]string{"device": SafeDeviceID(invA.Fingerprint)})
	res, _ = srv.CallTool(context.Background(), "connect_device", okArgs)
	if res.IsError {
		t.Fatalf("connect_device by safe ID failed: %s", res.Content[0].Text)
	}
	assertNoSecrets("connect_device(ok)", res.Content[0].Text)

	// 5. clipboard_read must scrub pairing links, Bearer tokens, and PEM keys from remote clipboard.
	res, _ = srv.CallTool(context.Background(), "clipboard_read", json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("clipboard_read failed: %s", res.Content[0].Text)
	}
	assertNoSecrets("clipboard_read", res.Content[0].Text)
	if !strings.Contains(res.Content[0].Text, "[REDACTED]") {
		t.Errorf("expected clipboard_read to contain [REDACTED] marker, got:\n%s", res.Content[0].Text)
	}

	// 6. Sensitive typed text and clipboard_write text must never appear in audit logs.
	const secretPassword = "SuperSecretPassword!9944"
	typeArgs, _ := json.Marshal(map[string]any{"action": "type_text", "text": secretPassword})
	res, _ = srv.CallTool(context.Background(), "keyboard_action", typeArgs)
	if res.IsError {
		t.Fatalf("keyboard_action type_text failed: %s", res.Content[0].Text)
	}
	clipArgs, _ := json.Marshal(map[string]any{"text": "MyClipboardSecret#7788"})
	res, _ = srv.CallTool(context.Background(), "clipboard_write", clipArgs)
	if res.IsError {
		t.Fatalf("clipboard_write failed: %s", res.Content[0].Text)
	}

	// 7. Inspect GET /api/state audit log and stderr to guarantee zero secret leakage.
	stateBytes, _ := json.Marshal(srv.Supervisor().Snapshot())
	stateStr := string(stateBytes)
	assertNoSecrets("supervisor /api/state", stateStr)
	if strings.Contains(stateStr, secretPassword) || strings.Contains(stateStr, "MyClipboardSecret#7788") {
		t.Errorf("audit log leaked raw typed or pasted text:\n%s", stateStr)
	}
	assertNoSecrets("stderr", stderr.String())
}

func TestAllowDeviceAndReadOnlyEnforcement(t *testing.T) {
	tmp := t.TempDir()
	invAllowed := makeTestInvite(t, "192.168.10.40:48731")
	invBlocked := makeTestInvite(t, "192.168.10.41:48731")

	ownerPath := filepath.Join(tmp, "owner-invites.json")
	ownerJSON, _ := json.Marshal([]string{invAllowed.String(), invBlocked.String()})
	if err := os.WriteFile(ownerPath, ownerJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	peersPath := filepath.Join(tmp, "peers.json")
	if err := diag.WritePeersSnapshot(peersPath, diag.PeersSnapshot{
		OwnerPID:  os.Getpid(),
		UpdatedAt: time.Now(),
		Peers: []diag.PeerInfo{
			{ID: hex.EncodeToString(invAllowed.Fingerprint[:]), Name: "Allowed-PC", Address: "192.168.10.40:48731", Fingerprint: hex.EncodeToString(invAllowed.Fingerprint[:])},
			{ID: hex.EncodeToString(invBlocked.Fingerprint[:]), Name: "Forbidden-PC", Address: "192.168.10.41:48731", Fingerprint: hex.EncodeToString(invBlocked.Fingerprint[:])},
		},
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("allow-device allowlist", func(t *testing.T) {
		resolver := &DeviceResolver{
			OwnerInvitesPath:   ownerPath,
			PeersSnapshotPaths: []string{peersPath},
			AllowDevices:       ParseAllowlist("Allowed-PC"),
			Redactor:           NewSecretRedactor(),
		}
		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			Resolver:    resolver,
			StepDelay:   -1,
			KeyDelay:    -1,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				return newFakeSession(target.Public), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// list_devices must only expose Allowed-PC.
		res, _ := srv.CallTool(context.Background(), "list_devices", json.RawMessage(`{}`))
		if res.IsError {
			t.Fatalf("list_devices error: %s", res.Content[0].Text)
		}
		if !strings.Contains(res.Content[0].Text, "Allowed-PC") {
			t.Errorf("expected Allowed-PC in list_devices:\n%s", res.Content[0].Text)
		}
		if strings.Contains(res.Content[0].Text, "Forbidden-PC") {
			t.Errorf("Forbidden-PC must be hidden by --allow-device:\n%s", res.Content[0].Text)
		}

		// connect_device to Forbidden-PC by name OR by safe ID must be rejected.
		res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"Forbidden-PC"}`))
		if !res.IsError || !strings.Contains(res.Content[0].Text, "allow-device") {
			t.Errorf("expected allow-device rejection for Forbidden-PC, got: %+v", res)
		}
		byID, _ := json.Marshal(map[string]string{"device": SafeDeviceID(invBlocked.Fingerprint)})
		res, _ = srv.CallTool(context.Background(), "connect_device", byID)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "allow-device") {
			t.Errorf("expected allow-device rejection by ID, got: %+v", res)
		}

		// connect_device to Allowed-PC must succeed.
		res, _ = srv.CallTool(context.Background(), "connect_device", json.RawMessage(`{"device":"Allowed-PC"}`))
		if res.IsError {
			t.Fatalf("connect_device(Allowed-PC) failed: %s", res.Content[0].Text)
		}
	})

	t.Run("read-only mode", func(t *testing.T) {
		resolver := &DeviceResolver{
			OwnerInvitesPath:   ownerPath,
			PeersSnapshotPaths: []string{peersPath},
			Redactor:           NewSecretRedactor(),
		}
		fake := newFakeSession(PublicDevice{ID: SafeDeviceID(invAllowed.Fingerprint), Name: "Allowed-PC", Address: "192.168.10.40:48731", Paired: true})
		fake.clipboardText = "read-only clipboard ok"

		srv, err := NewServer(ServerConfig{
			MonitorAddr: "127.0.0.1:0",
			ReadOnly:    true,
			Resolver:    resolver,
			StepDelay:   -1,
			KeyDelay:    -1,
			Dialer: func(_ context.Context, target ResolvedTarget, _ string) (SessionBackend, error) {
				return fake, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// All 7 read-only tools (including connect_device, fetch_file, and disconnect_device) must succeed.
		fetchDir := t.TempDir()
		fetchArgsJSON, _ := json.Marshal(map[string]string{"remote_path": "latest-download", "local_dir": fetchDir})
		for _, tc := range []struct {
			tool string
			args string
		}{
			{"list_devices", `{}`},
			{"connect_device", `{"device":"Allowed-PC"}`},
			{"agent_status", `{}`},
			{"capture_screen", `{}`},
			{"clipboard_read", `{}`},
			{"fetch_file", string(fetchArgsJSON)},
		} {
			res, rpcErr := srv.CallTool(context.Background(), tc.tool, json.RawMessage(tc.args))
			if rpcErr != nil || res.IsError {
				t.Errorf("read-only allowed tool %q failed: res=%+v rpcErr=%+v", tc.tool, res, rpcErr)
			}
		}

		// Input injection, clipboard mutation, and send_file must stay strictly hard-blocked.
		blockedFile := filepath.Join(t.TempDir(), "blocked.txt")
		_ = os.WriteFile(blockedFile, []byte("no"), 0o600)
		sendBlockedJSON, _ := json.Marshal(map[string]string{"local_path": blockedFile})
		for _, tc := range []struct {
			tool string
			args string
		}{
			{"mouse_action", `{"action":"click","x":0.5,"y":0.5}`},
			{"keyboard_action", `{"action":"press_key","key":"Enter"}`},
			{"clipboard_write", `{"text":"blocked"}`},
			{"send_file", string(sendBlockedJSON)},
		} {
			res, rpcErr := srv.CallTool(context.Background(), tc.tool, json.RawMessage(tc.args))
			if rpcErr != nil {
				t.Fatalf("unexpected RPC error for %q: %+v", tc.tool, rpcErr)
			}
			if !res.IsError || !strings.Contains(res.Content[0].Text, "--read-only") {
				t.Errorf("expected --read-only block for %q, got: %+v", tc.tool, res)
			}
		}
		if len(fake.events) != 0 {
			t.Errorf("read-only mode leaked %d input events to session", len(fake.events))
		}
		if len(fake.writtenClip) != 0 {
			t.Errorf("read-only mode leaked %d clipboard writes to session", len(fake.writtenClip))
		}

		// disconnect_device must also succeed in --read-only mode.
		res, rpcErr := srv.CallTool(context.Background(), "disconnect_device", json.RawMessage(`{}`))
		if rpcErr != nil || res.IsError {
			t.Errorf("read-only disconnect_device failed: res=%+v rpcErr=%+v", res, rpcErr)
		}
		if !fake.isClosed() {
			t.Errorf("expected disconnect_device in --read-only mode to close session")
		}
	})
}

func TestSupervisorLoopbackAndCSRFProtection(t *testing.T) {
	// Non-loopback monitor addresses must always be rejected.
	for _, badAddr := range []string{"0.0.0.0:48739", "192.168.1.10:48739", "[::]:48739", "not-an-addr"} {
		if _, err := StartSupervisor(SupervisorConfig{ListenAddr: badAddr}); err == nil {
			t.Errorf("StartSupervisor(%q) should have rejected non-loopback address", badAddr)
		}
	}

	sup, err := StartSupervisor(SupervisorConfig{ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("StartSupervisor: %v", err)
	}
	defer sup.Close()

	// GET / must serve HTML containing the embedded CSRF token.
	resp, err := http.Get(sup.URL() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status=%d", resp.StatusCode)
	}
	if !strings.Contains(string(body), sup.CSRFToken()) {
		t.Fatalf("GET / HTML missing embedded CSRF token")
	}

	// POST /api/pause without CSRF header must return 403 Forbidden.
	for _, endpoint := range []string{"/api/pause", "/api/resume", "/api/disconnect"} {
		req, _ := http.NewRequest(http.MethodPost, sup.URL()+endpoint, nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", endpoint, err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s without CSRF returned %d, want 403", endpoint, r.StatusCode)
		}

		// Wrong CSRF token must also return 403 Forbidden.
		reqBad, _ := http.NewRequest(http.MethodPost, sup.URL()+endpoint, nil)
		reqBad.Header.Set(csrfHeaderName, "deadbeef")
		rBad, err := http.DefaultClient.Do(reqBad)
		if err != nil {
			t.Fatalf("POST %s bad csrf: %v", endpoint, err)
		}
		_, _ = io.Copy(io.Discard, rBad.Body)
		rBad.Body.Close()
		if rBad.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s wrong CSRF returned %d, want 403", endpoint, rBad.StatusCode)
		}

		// Cross-origin POST even with CSRF token must return 403 Forbidden.
		reqCross, _ := http.NewRequest(http.MethodPost, sup.URL()+endpoint, nil)
		reqCross.Header.Set(csrfHeaderName, sup.CSRFToken())
		reqCross.Header.Set("Origin", "https://attacker.example")
		rCross, err := http.DefaultClient.Do(reqCross)
		if err != nil {
			t.Fatalf("POST %s cross-origin: %v", endpoint, err)
		}
		_, _ = io.Copy(io.Discard, rCross.Body)
		rCross.Body.Close()
		if rCross.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s cross-origin returned %d, want 403", endpoint, rCross.StatusCode)
		}
	}

	// Unpaired discovered device cannot be connected directly.
	unpairedInv := makeTestInvite(t, "192.168.10.55:48731")
	peersPath := filepath.Join(t.TempDir(), "peers.json")
	_ = diag.WritePeersSnapshot(peersPath, diag.PeersSnapshot{
		OwnerPID:  os.Getpid(),
		UpdatedAt: time.Now(),
		Peers: []diag.PeerInfo{
			{ID: hex.EncodeToString(unpairedInv.Fingerprint[:]), Name: "Unpaired-PC", Address: "192.168.10.55:48731", Fingerprint: hex.EncodeToString(unpairedInv.Fingerprint[:])},
		},
	})
	resolver := &DeviceResolver{PeersSnapshotPaths: []string{peersPath}, Redactor: NewSecretRedactor()}
	if _, err := resolver.ResolveForConnect(context.Background(), "Unpaired-PC"); err == nil || !strings.Contains(err.Error(), "not yet paired") {
		t.Errorf("expected not-yet-paired error, got: %v", err)
	}
	if !errors.Is(nil, nil) {
		t.Fatal("unreachable")
	}
}
