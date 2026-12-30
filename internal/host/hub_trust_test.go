package host

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/discovery"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

func TestHubTrustEndToEndPushAuthValidationAndRevoke(t *testing.T) {
	targetDir := t.TempDir()
	primaryPath := filepath.Join(targetDir, "user", "Linzhuo", hubTrustFileName)
	fallbackPath := filepath.Join(targetDir, "programdata", "Linzhuo", hubTrustFileName)

	prevPathsFunc := hubTrustPathsFunc
	hubTrustPathsFunc = func(bool) (string, []string, error) {
		return primaryPath, []string{primaryPath, fallbackPath}, nil
	}
	t.Cleanup(func() { hubTrustPathsFunc = prevPathsFunc })

	// Pre-create a stale fallback file to verify writing to primary cleans it up.
	if err := os.MkdirAll(filepath.Dir(fallbackPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fallbackPath, []byte(`{"stale":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)
	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:      netip.MustParseAddrPort("127.0.0.1:0"),
		approvals:   true,
		isDirectLAN: func(netip.Addr, netip.Addr) bool { return true },
		routing:     func() func() { return func() {} },
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, logger, func(inv pairing.Invite, _ *host) {
			ready <- inv
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	invite := <-ready

	hubFP := strings.Repeat("ab", 32)
	hubToken := strings.Repeat("cd", 32)
	payload := HubTrustPayload{
		Address:     "192.168.1.5:48739",
		Fingerprint: strings.ToUpper(hubFP),
		Token:       hubToken,
		Name:        "Studio-Host",
	}

	// 1. Owner-authenticated push succeeds and writes mcp-hub.json atomically.
	if err := PushHubTrust(ctx, invite, payload); err != nil {
		t.Fatalf("PushHubTrust failed: %v", err)
	}
	info, err := os.Stat(primaryPath)
	if err != nil {
		t.Fatalf("expected mcp-hub.json at %s: %v", primaryPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mcp-hub.json mode = %o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(primaryPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved savedHubTrustFile
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("unmarshal saved mcp-hub.json: %v", err)
	}
	if saved.Address != "192.168.1.5:48739" || saved.Fingerprint != hubFP || saved.Token != hubToken || saved.Name != "Studio-Host" {
		t.Fatalf("unexpected saved mcp-hub.json: %+v", saved)
	}
	if _, err := os.Stat(fallbackPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale fallback %s to be removed, got err=%v", fallbackPath, err)
	}

	// 2. Host logs must NEVER contain the Hub secret token.
	if strings.Contains(logBuf.String(), hubToken) {
		t.Fatalf("hub secret token leaked into host logs: %s", logBuf.String())
	}

	// 3. Wrong owner token is rejected with 401.
	wrongTokenInv := invite
	wrongTokenInv.Token = strings.Repeat("Z", 43)
	if err := PushHubTrust(ctx, wrongTokenInv, payload); err == nil {
		t.Fatal("expected wrong owner token to be rejected")
	}

	// 4. Missing owner token is rejected before dialing.
	noTokenInv := invite
	noTokenInv.Token = ""
	if err := PushHubTrust(ctx, noTokenInv, payload); err == nil {
		t.Fatal("expected missing owner token to be rejected")
	}

	// 5. Wrong TLS fingerprint is rejected.
	wrongPinInv := invite
	wrongPinInv.Fingerprint[0] ^= 0xff
	if err := PushHubTrust(ctx, wrongPinInv, payload); err == nil {
		t.Fatal("expected wrong TLS fingerprint to be rejected")
	}

	// 6. Revoke removes mcp-hub.json cleanly and is idempotent.
	if err := PushHubTrust(ctx, invite, HubTrustPayload{Revoke: true}); err != nil {
		t.Fatalf("PushHubTrust revoke failed: %v", err)
	}
	if _, err := os.Stat(primaryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected mcp-hub.json to be deleted after revoke, got err=%v", err)
	}
	if err := PushHubTrust(ctx, invite, HubTrustPayload{Revoke: true}); err != nil {
		t.Fatalf("second idempotent revoke failed: %v", err)
	}
}

func TestHubTrustHandlerRejectsPublicIPUnauthAndInvalidPayloads(t *testing.T) {
	targetPath := filepath.Join(t.TempDir(), "Linzhuo", hubTrustFileName)
	prevPathsFunc := hubTrustPathsFunc
	hubTrustPathsFunc = func(bool) (string, []string, error) {
		return targetPath, []string{targetPath}, nil
	}
	t.Cleanup(func() { hubTrustPathsFunc = prevPathsFunc })

	h := &host{
		invite: pairing.Invite{
			Address: netip.MustParseAddrPort("192.168.1.6:48731"),
			Token:   "owner-secret-token-1234567890",
		},
		logger: log.New(io.Discard, "", 0),
	}

	validBody, _ := json.Marshal(HubTrustPayload{
		Address:     "192.168.1.5:48739",
		Fingerprint: strings.Repeat("12", 32),
		Token:       strings.Repeat("34", 32),
		Name:        "Host",
	})

	// Public remote IP must be rejected with 403 even with valid owner token.
	req := httptest.NewRequest(http.MethodPost, "https://192.168.1.6:48731/hub-trust", bytes.NewReader(validBody))
	req.RemoteAddr = "8.8.8.8:55555"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.invite.Token)
	rec := httptest.NewRecorder()
	h.handleHubTrust(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("public IP status = %d, want 403", rec.Code)
	}

	// Local IP without Bearer token must be rejected with 401.
	req = httptest.NewRequest(http.MethodPost, "https://192.168.1.6:48731/hub-trust", bytes.NewReader(validBody))
	req.RemoteAddr = "192.168.1.5:55555"
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.handleHubTrust(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing bearer token status = %d, want 401", rec.Code)
	}

	// Invalid payloads must be rejected with 400 and never echo the bad token.
	badCases := []struct {
		name    string
		payload HubTrustPayload
	}{
		{
			name: "public hub IP",
			payload: HubTrustPayload{
				Address:     "8.8.8.8:48739",
				Fingerprint: strings.Repeat("aa", 32),
				Token:       strings.Repeat("bb", 32),
			},
		},
		{
			name: "zero port",
			payload: HubTrustPayload{
				Address:     "192.168.1.5:0",
				Fingerprint: strings.Repeat("aa", 32),
				Token:       strings.Repeat("bb", 32),
			},
		},
		{
			name: "short fingerprint",
			payload: HubTrustPayload{
				Address:     "192.168.1.5:48739",
				Fingerprint: "abcdef",
				Token:       strings.Repeat("bb", 32),
			},
		},
		{
			name: "short token",
			payload: HubTrustPayload{
				Address:     "192.168.1.5:48739",
				Fingerprint: strings.Repeat("aa", 32),
				Token:       "deadbeef",
			},
		},
		{
			name: "non-hex token",
			payload: HubTrustPayload{
				Address:     "192.168.1.5:48739",
				Fingerprint: strings.Repeat("aa", 32),
				Token:       strings.Repeat("zz", 32),
			},
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := json.Marshal(tc.payload)
			r := httptest.NewRequest(http.MethodPost, "https://192.168.1.6:48731/hub-trust", bytes.NewReader(b))
			r.RemoteAddr = "192.168.1.5:55555"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+h.invite.Token)
			w := httptest.NewRecorder()
			h.handleHubTrust(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400 (body=%s)", tc.name, w.Code, w.Body.String())
			}
			if tc.payload.Token != "" && strings.Contains(w.Body.String(), tc.payload.Token) {
				t.Fatalf("response echoed token: %s", w.Body.String())
			}
		})
	}
}

func TestHubTrustWindowsServiceModePathResolution(t *testing.T) {
	consoleRoot := filepath.Join(t.TempDir(), "ConsoleUserRoaming")
	pdRoot := filepath.Join(t.TempDir(), "ProgramDataLinzhuo")

	restore, supported := overrideWindowsServiceHubTrustDirs(
		func() (string, error) { return consoleRoot, nil },
		func() string { return pdRoot },
	)
	if !supported {
		t.Skip("Windows serviceMode path resolution only runs on Windows")
	}
	defer restore()

	// 1. Active console user present -> prefers console user's Roaming AppData, cleans ProgramData too.
	writePath, cleanupPaths, err := platformHubTrustPaths(true)
	if err != nil {
		t.Fatalf("platformHubTrustPaths(true) with console user failed: %v", err)
	}
	wantUser := filepath.Join(consoleRoot, "Linzhuo", hubTrustFileName)
	wantPD := filepath.Join(pdRoot, hubTrustFileName)
	if writePath != wantUser {
		t.Fatalf("writePath = %q, want %q", writePath, wantUser)
	}
	if len(cleanupPaths) != 2 || cleanupPaths[0] != wantUser || cleanupPaths[1] != wantPD {
		t.Fatalf("cleanupPaths = %v, want [%q %q]", cleanupPaths, wantUser, wantPD)
	}

	// 2. No active console user -> graceful fallback to ProgramData\Linzhuo\mcp-hub.json.
	restoreNoConsole, _ := overrideWindowsServiceHubTrustDirs(
		func() (string, error) { return "", errors.New("no console session") },
		func() string { return pdRoot },
	)
	defer restoreNoConsole()

	writePath, cleanupPaths, err = platformHubTrustPaths(true)
	if err != nil {
		t.Fatalf("platformHubTrustPaths(true) fallback failed: %v", err)
	}
	if writePath != wantPD || len(cleanupPaths) != 1 || cleanupPaths[0] != wantPD {
		t.Fatalf("fallback = (%q, %v), want (%q, [%q])", writePath, cleanupPaths, wantPD, wantPD)
	}
}

func TestHubTrustOwnerInviteLookupAndPairedPeers(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "owner-invites.json")
	inv, _, err := pairing.New(netip.MustParseAddrPort("192.168.1.20:48731"))
	if err != nil {
		t.Fatal(err)
	}
	fpHex := hex.EncodeToString(inv.Fingerprint[:])
	d := &Desktop{ownerInvitesPath: storePath}
	if _, err := d.RememberOwnerInvite(inv.String()); err != nil {
		t.Fatal(err)
	}

	got, ok := d.OwnerInviteForPeer(fpHex[:12], "192.168.1.99:48731")
	if !ok {
		t.Fatal("expected OwnerInviteForPeer to match 12-hex prefix")
	}
	if got.Authority() != "192.168.1.99:48731" || got.Token != inv.Token {
		t.Fatalf("unexpected updated invite: addr=%s tokenMatch=%v", got.Authority(), got.Token == inv.Token)
	}

	// Verify OwnerPairedPeers returns saved peer without exposing token.
	paired := d.OwnerPairedPeers()
	if len(paired) != 1 || paired[0].ID != fpHex[:12] || !paired[0].HasOwnerInvite {
		t.Fatalf("unexpected OwnerPairedPeers: %+v", paired)
	}

	// Verify managementPeersLocked merges discovery metadata safely.
	peers := d.managementPeersLocked([]discovery.Device{{
		ID:          fpHex,
		Fingerprint: fpHex,
		Name:        "eagle",
		OS:          "windows",
		Address:     "192.168.1.6:48731",
	}})
	if len(peers) != 1 || peers[0].Name != "eagle" || peers[0].Address != "192.168.1.6:48731" {
		t.Fatalf("unexpected management peer merge: %+v", peers)
	}
}

func TestSessionHandleHubTrustControlChannelAndRevoke(t *testing.T) {
	targetDir := t.TempDir()
	primaryPath := filepath.Join(targetDir, "Linzhuo", hubTrustFileName)
	prevPathsFunc := hubTrustPathsFunc
	hubTrustPathsFunc = func(bool) (string, []string, error) {
		return primaryPath, []string{primaryPath}, nil
	}
	t.Cleanup(func() { hubTrustPathsFunc = prevPathsFunc })

	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewerPC.Close()
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer hostPC.Close()

	var logBuf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &session{
		host: &host{
			options: Options{approvals: true},
			logger:  log.New(&logBuf, "", 0),
		},
		ctx:    ctx,
		cancel: cancel,
		source: netip.MustParseAddr("192.168.1.5"),
	}

	results := make(chan hubTrustControlResult, 4)
	hostReady := make(chan struct{})
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			sess.controlDC.Store(dc)
			close(hostReady)
		})
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var header controlMessage
			if json.Unmarshal(msg.Data, &header) == nil {
				sess.handleHubTrust(dc, header.Type, msg.Data)
			}
		})
	})

	ordered := true
	controlDC, err := viewerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}
	dcOpen := make(chan struct{})
	controlDC.OnOpen(func() { close(dcOpen) })
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var res hubTrustControlResult
		if json.Unmarshal(msg.Data, &res) == nil && res.Type == "hub-trust-result" {
			results <- res
		}
	})

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherViewer := webrtc.GatheringCompletePromise(viewerPC)
	if err := viewerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherViewer
	if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherHost := webrtc.GatheringCompletePromise(hostPC)
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gatherHost
	if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-dcOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for viewer control channel open")
	}
	select {
	case <-hostReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for host control channel open")
	}

	hubFP := strings.Repeat("ef", 32)
	hubToken := strings.Repeat("9a", 32)
	pushMsg, _ := json.Marshal(hubTrustControlMessage{
		Type:        "hub-trust",
		ID:          "req-1",
		Address:     "192.168.1.5:48739",
		Fingerprint: hubFP,
		Token:       hubToken,
		Name:        "Host",
	})
	if err := controlDC.SendText(string(pushMsg)); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if !res.OK || res.ID != "req-1" || res.Fingerprint != hubFP[:12] || res.Revoked {
			t.Fatalf("unexpected hub-trust-result: %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hub-trust-result")
	}

	raw, err := os.ReadFile(primaryPath)
	if err != nil {
		t.Fatalf("expected mcp-hub.json written via control channel: %v", err)
	}
	var saved savedHubTrustFile
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Address != "192.168.1.5:48739" || saved.Fingerprint != hubFP || saved.Token != hubToken || saved.Name != "Host" {
		t.Fatalf("unexpected saved credential: %+v", saved)
	}
	if strings.Contains(logBuf.String(), hubToken) {
		t.Fatalf("hub token leaked into host logs: %s", logBuf.String())
	}

	// Revoke via control channel.
	revokeMsg, _ := json.Marshal(hubTrustControlMessage{
		Type:   "hub-trust",
		ID:     "req-2",
		Revoke: true,
	})
	if err := controlDC.SendText(string(revokeMsg)); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if !res.OK || res.ID != "req-2" || !res.Revoked {
			t.Fatalf("unexpected revoke hub-trust-result: %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for revoke hub-trust-result")
	}
	if _, err := os.Stat(primaryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected mcp-hub.json removed after control-channel revoke, err=%v", err)
	}

	// Restricted host rejects control-channel hub-trust cleanly.
	sess.host.options.restrictedHost = true
	pushMsg2, _ := json.Marshal(hubTrustControlMessage{
		Type:        "hub-trust",
		ID:          "req-3",
		Address:     "192.168.1.5:48739",
		Fingerprint: hubFP,
		Token:       hubToken,
		Name:        "Host",
	})
	if err := controlDC.SendText(string(pushMsg2)); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if res.OK || res.ID != "req-3" || res.Error == "" {
			t.Fatalf("expected restrictedHost rejection, got %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restrictedHost rejection")
	}
}
