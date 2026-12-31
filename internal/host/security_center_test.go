package host

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

func guardRealOSLockInTest(t *testing.T) {
	t.Helper()
	prev := defaultLockFunc
	defaultLockFunc = func(bool) error {
		t.Fatal("real OS lockScreen must NEVER be invoked during unit tests")
		return errors.New("blocked in test")
	}
	t.Cleanup(func() {
		defaultLockFunc = prev
	})
}

func TestSecurityAuditRingCapAndRedaction(t *testing.T) {
	ring := newSecurityAuditRing(securityAuditCapacity)
	for i := range 100 {
		ring.record(SecurityAuditEntry{
			Time:    time.Date(2026, 12, 31, 8, 0, i, 0, time.UTC).Format(time.RFC3339),
			Kind:    "screen",
			Peer:    "192.168.1.50",
			Action:  "session_start",
			Outcome: "ok",
			Detail:  strings.Repeat("x", 10),
		})
	}

	all := ring.recent(200)
	if len(all) != securityAuditCapacity {
		t.Fatalf("ring length = %d, want %d", len(all), securityAuditCapacity)
	}
	// Newest entry (i=99) must be first; oldest retained is i=20.
	wantNewest := time.Date(2026, 12, 31, 8, 0, 99, 0, time.UTC).Format(time.RFC3339)
	wantOldest := time.Date(2026, 12, 31, 8, 0, 20, 0, time.UTC).Format(time.RFC3339)
	if all[0].Time != wantNewest {
		t.Fatalf("newest entry time = %q, want %q", all[0].Time, wantNewest)
	}
	if all[len(all)-1].Time != wantOldest {
		t.Fatalf("oldest retained time = %q, want %q", all[len(all)-1].Time, wantOldest)
	}

	capped := ring.recent(0) // default 25
	if len(capped) != defaultAuditResultLimit {
		t.Fatalf("default recent limit = %d, want %d", len(capped), defaultAuditResultLimit)
	}

	// Secret redaction check.
	ring.record(SecurityAuditEntry{
		Kind:    "trust",
		Peer:    "192.168.1.88\r\nInjected",
		Action:  "peer_remembered",
		Outcome: "ok",
		Detail: "link=lanremote://192.168.1.88:48731?t=SUPERSECRET#deadbeef " +
			"Bearer TopSecretBearer123 " +
			"http://127.0.0.1:48733/#desktop=DESKTOPKEY999 " +
			"token=abc123456 secret=mySecretValue " +
			"fp=" + strings.Repeat("a", 64) + " -----BEGIN PRIVATE KEY-----",
	})
	latest := ring.recent(1)[0]
	for _, forbidden := range []string{
		"SUPERSECRET",
		"TopSecretBearer123",
		"DESKTOPKEY999",
		"abc123456",
		"mySecretValue",
		strings.Repeat("a", 64),
		"BEGIN PRIVATE KEY",
		"\n",
		"\r",
	} {
		if strings.Contains(latest.Detail, forbidden) || strings.Contains(latest.Peer, forbidden) {
			t.Fatalf("sanitized audit entry leaked %q: %+v", forbidden, latest)
		}
	}
}

func TestSecurityRevokeSingleTrustedPeerPreservesOthers(t *testing.T) {
	guardRealOSLockInTest(t)
	p := accessTestProfile(t)
	remembered := rememberedDevices(filepath.Join(t.TempDir(), "remembered"))
	toolsPol := newToolsPolicyStoreAt(filepath.Join(t.TempDir(), "tools.json"))

	fpA := strings.Repeat("a", 64)
	fpB := strings.Repeat("b", 64)
	fpC := strings.Repeat("c", 64)
	for _, fp := range []string{fpA, fpB, fpC} {
		if err := remembered.add(fp); err != nil {
			t.Fatal(err)
		}
	}
	// Bind CurtainFor to fpB to confirm single-peer revoke clears matching curtain target.
	p.report.CurtainFor = fpB

	d := &Desktop{
		policy:        p,
		toolsPolicy:   toolsPol,
		remembered:    remembered,
		securityAudit: newSecurityAuditRing(securityAuditCapacity),
		peerHints:     newPeerHintStore(),
	}
	d.hintStore().put(fpA, "Office-Mac", "192.168.10.21")
	d.hintStore().put(fpB, "Lab-PC", "192.168.10.22")

	ov := d.SecurityOverview(t.Context())
	if len(ov.TrustedPeers) != 3 {
		t.Fatalf("expected 3 trusted peers, got %d: %+v", len(ov.TrustedPeers), ov.TrustedPeers)
	}
	for _, tp := range ov.TrustedPeers {
		if len(tp.ID) != trustedPeerShortIDLen {
			t.Fatalf("trusted peer ID must be safe 12-char prefix, got %q (len=%d)", tp.ID, len(tp.ID))
		}
		if strings.Contains(tp.Name, fpA) || strings.Contains(tp.Name, fpB) || strings.Contains(tp.Name, fpC) {
			t.Fatalf("trusted peer summary leaked full fingerprint: %+v", tp)
		}
	}

	// Reject malformed or unknown IDs without touching valid peers.
	for _, bad := range []string{"", "short", "../etc/passwd", strings.Repeat("z", 12), strings.Repeat("9", 12)} {
		if err := d.RevokeTrustedPeer(t.Context(), bad); err == nil {
			t.Fatalf("expected error revoking invalid/unknown ID %q", bad)
		}
	}
	if remembered.count() != 3 {
		t.Fatalf("invalid revocations altered remembered count: %d", remembered.count())
	}

	// Revoke ONLY fpB using its 12-char prefix.
	if err := d.RevokeTrustedPeer(t.Context(), fpB[:12]); err != nil {
		t.Fatalf("RevokeTrustedPeer(%q) failed: %v", fpB[:12], err)
	}
	if remembered.contains(fpB) {
		t.Fatal("fpB was not removed")
	}
	if !remembered.contains(fpA) || !remembered.contains(fpC) {
		t.Fatal("revoking fpB removed other trusted peers")
	}
	if p.read().CurtainFor != "" {
		t.Fatalf("revoking fpB did not clear CurtainFor: %q", p.read().CurtainFor)
	}

	after := d.SecurityOverview(t.Context())
	if len(after.TrustedPeers) != 2 {
		t.Fatalf("expected 2 trusted peers after single revoke, got %+v", after.TrustedPeers)
	}
	if len(after.Audit) == 0 || after.Audit[0].Action != "peer_revoked" || after.Audit[0].Detail != fpB[:12] {
		t.Fatalf("expected peer_revoked audit entry, got %+v", after.Audit)
	}

	// Existing "Revoke All" (ForgetControllers) remains intact.
	if err := d.ForgetControllers(); err != nil {
		t.Fatalf("ForgetControllers failed: %v", err)
	}
	if remembered.count() != 0 {
		t.Fatalf("expected 0 remembered peers after ForgetControllers, got %d", remembered.count())
	}
	cleared := d.SecurityOverview(t.Context())
	if len(cleared.TrustedPeers) != 0 {
		t.Fatalf("expected empty trusted peers after clear, got %+v", cleared.TrustedPeers)
	}
	if len(cleared.Audit) == 0 || cleared.Audit[0].Action != "peers_cleared" {
		t.Fatalf("expected peers_cleared audit entry, got %+v", cleared.Audit)
	}
}

func TestSecurityEmergencyLockdownDisconnectsAllAndUsesMockLock(t *testing.T) {
	guardRealOSLockInTest(t)
	p := accessTestProfile(t)
	toolsPol := newToolsPolicyStoreAt(filepath.Join(t.TempDir(), "tools.json"))
	allowTerm := true
	if _, err := toolsPol.update(&ToolsPolicyChange{AllowTerminal: &allowTerm}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	auditRing := newSecurityAuditRing(securityAuditCapacity)
	d := &Desktop{
		ctx:           ctx,
		cancel:        cancel,
		policy:        p,
		toolsPolicy:   toolsPol,
		remembered:    rememberedDevices(filepath.Join(t.TempDir(), "remembered")),
		securityAudit: auditRing,
		peerHints:     newPeerHintStore(),
	}

	var lockCalls atomic.Int32
	var lockErr atomic.Value
	d.SetLockScreenFunc(func(serviceMode bool) error {
		lockCalls.Add(1)
		if v := lockErr.Load(); v != nil {
			if err, ok := v.(error); ok && err != nil {
				return err
			}
		}
		return nil
	})

	attachActiveSessions := func(t *testing.T) (
		screenCanceled *atomic.Bool,
		disconnectLockCalled *atomic.Bool,
		termKilled *atomic.Int32,
		tunnelKilled *atomic.Int32,
		kvmCanceled *atomic.Bool,
		kvmConnPeer net.Conn,
	) {
		t.Helper()
		screenCanceled = &atomic.Bool{}
		disconnectLockCalled = &atomic.Bool{}
		termKilled = &atomic.Int32{}
		tunnelKilled = &atomic.Int32{}
		kvmCanceled = &atomic.Bool{}

		sessCtx, sessCancel := context.WithCancel(ctx)
		sessDone := make(chan struct{})
		s := &session{
			id:     "sess-1",
			ctx:    sessCtx,
			done:   sessDone,
			source: netip.MustParseAddr("192.168.10.5"),
			lockOnEnd: func() error {
				disconnectLockCalled.Store(true)
				return nil
			},
			cancel: func() {
				screenCanceled.Store(true)
				sessCancel()
				select {
				case <-sessDone:
				default:
					close(sessDone)
				}
			},
		}

		c1, c2 := net.Pipe()
		t.Cleanup(func() {
			_ = c1.Close()
			_ = c2.Close()
		})
		kvmConnPeer = c2

		h := &host{
			ctx:   ctx,
			input: &testInput{released: make(chan struct{}, 4)},
			options: Options{
				policy:        p,
				toolsPolicy:   toolsPol,
				remembered:    d.remembered,
				securityAudit: auditRing,
				peerHints:     d.peerHints,
			},
			audit:           auditRing,
			peerHints:       d.peerHints,
			active:          s,
			grant:           &approvalGrant{token: "grant-tok", expires: time.Now().Add(time.Minute)},
			pending:         &pendingApproval{info: ApprovalRequest{ID: "p1"}, deadline: time.Now().Add(time.Minute), result: make(chan approvalResult, 1)},
			activeTerminals: 2,
			terminalCancels: map[uint64]func(){
				1: func() { termKilled.Add(1) },
				2: func() { termKilled.Add(1) },
			},
			tunnelCancels: map[uint64]func(){
				1: func() { tunnelKilled.Add(1) },
			},
			kvmCancel: func() { kvmCanceled.Store(true) },
			kvmConn:   c1,
		}
		h.active.host = h

		runCtx, runCancel := context.WithCancel(ctx)
		t.Cleanup(runCancel)
		d.mu.Lock()
		d.run = &desktopRun{ctx: runCtx, cancel: runCancel, done: make(chan struct{}), host: h}
		ws := newWebShareManager(ctx, d)
		ws.bindAddrs = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		ws.preferredPort = 0
		ws.vddStatusFn = func() (bool, string) { return false, "" }
		ws.connectFn = func(_ context.Context, _ browserShareOffer) (signaling.Answer, int, string) {
			return signaling.Answer{Session: "ws-1"}, http.StatusOK, ""
		}
		ws.disconnectFn = func(_ context.Context, _ string) {}
		if _, err := ws.Start(ctx, WebShareModeMirror, false); err != nil {
			d.mu.Unlock()
			t.Fatalf("start webShare: %v", err)
		}
		ws.mu.Lock()
		ws.activeSessionID = "ws-1"
		ws.activeClient = "iPad (192.168.10.99)"
		ws.mu.Unlock()
		d.webShare = ws
		d.mu.Unlock()
		t.Cleanup(func() { ws.Close() })
		return
	}

	// 1. Verify overview counts all active channels before lockdown.
	screenCanceled, disconnectLockCalled, termKilled, tunnelKilled, kvmCanceled, _ := attachActiveSessions(t)
	ov := d.SecurityOverview(ctx)
	if ov.ActiveScreen != 1 || ov.ActiveTerminal != 2 || ov.ActiveTunnels != 1 || ov.ActiveKVM != 1 || ov.ActiveWebShare != 1 || ov.ActiveTotal != 6 {
		t.Fatalf("unexpected overview counts: %+v", ov)
	}
	if !ov.PolicySummary.AllowTerminal || !ov.PolicySummary.AllowTunnels {
		t.Fatalf("unexpected policy summary: %+v", ov.PolicySummary)
	}
	wantCanLock := runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	if ov.CanLockScreen != wantCanLock {
		t.Fatalf("CanLockScreen = %v, want %v", ov.CanLockScreen, wantCanLock)
	}

	// 2. Lockdown with LockScreen=false: disconnects everything, does NOT lock screen.
	resNoLock := d.EmergencyLockdownWithOptions(ctx, EmergencyLockdownOptions{LockScreen: false})
	if resNoLock.Disconnected != 6 || resNoLock.ScreenLocked || resNoLock.LockError != "" {
		t.Fatalf("unexpected disconnect-only result: %+v", resNoLock)
	}
	if lockCalls.Load() != 0 || disconnectLockCalled.Load() {
		t.Fatalf("lock must not be called when LockScreen=false (lockCalls=%d disconnectLock=%v)", lockCalls.Load(), disconnectLockCalled.Load())
	}
	if !screenCanceled.Load() || termKilled.Load() != 2 || tunnelKilled.Load() != 1 || !kvmCanceled.Load() {
		t.Fatalf("not all sessions stopped: screen=%v term=%d tun=%d kvm=%v",
			screenCanceled.Load(), termKilled.Load(), tunnelKilled.Load(), kvmCanceled.Load())
	}
	if d.WebShareStatus().Enabled {
		t.Fatal("webShare should be stopped by EmergencyLockdown")
	}

	// 3. Lockdown with default LockScreen=true: disconnects everything AND invokes mocked lock once.
	screenCanceled2, disconnectLockCalled2, termKilled2, tunnelKilled2, kvmCanceled2, _ := attachActiveSessions(t)
	resLock := d.EmergencyLockdown(ctx)
	if resLock.Disconnected != 6 || !resLock.ScreenLocked || resLock.LockError != "" {
		t.Fatalf("unexpected lockdown+lock result: %+v", resLock)
	}
	if lockCalls.Load() != 1 || disconnectLockCalled2.Load() {
		t.Fatalf("expected exactly 1 mocked lock call and 0 session disconnectLock calls, got lockCalls=%d disconnectLock=%v",
			lockCalls.Load(), disconnectLockCalled2.Load())
	}
	if !screenCanceled2.Load() || termKilled2.Load() != 2 || tunnelKilled2.Load() != 1 || !kvmCanceled2.Load() {
		t.Fatal("second lockdown did not sever all sessions")
	}

	// 4. Lockdown when OS lock returns an error: still disconnects and sanitizes error.
	lockErr.Store(errors.New("desktop unavailable Bearer secret-token-abc"))
	attachActiveSessions(t)
	resErr := d.EmergencyLockdown(ctx)
	if resErr.Disconnected != 6 || resErr.ScreenLocked || resErr.LockError == "" {
		t.Fatalf("expected lock error reported, got %+v", resErr)
	}
	if strings.Contains(resErr.LockError, "secret-token-abc") {
		t.Fatalf("lock error leaked bearer token: %q", resErr.LockError)
	}
	latestAudit := d.SecurityOverview(ctx).Audit
	if len(latestAudit) == 0 || latestAudit[0].Action != "emergency_lockdown" || latestAudit[0].Outcome != "error" {
		t.Fatalf("expected error lockdown audit entry, got %+v", latestAudit)
	}
}

func TestSecurityHostAuditHooksForFilesAndTrust(t *testing.T) {
	guardRealOSLockInTest(t)
	invite, _, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	sampleFile := filepath.Join(tmpDir, "notes.txt")
	if err := os.WriteFile(sampleFile, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	auditRing := newSecurityAuditRing(securityAuditCapacity)
	h := &host{
		ctx:    t.Context(),
		invite: invite,
		options: Options{
			policy:        &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "lan"}}},
			securityAudit: auditRing,
		},
		audit: auditRing,
	}

	// File browse audit
	req := httptest.NewRequest(http.MethodGet, "/fs/list?path="+tmpDir, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	rec := httptest.NewRecorder()
	h.handleFSList(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handleFSList status = %d: %s", rec.Code, rec.Body.String())
	}

	// File preview audit
	reqPrev := httptest.NewRequest(http.MethodGet, "/fs/preview?path="+sampleFile, nil)
	reqPrev.RemoteAddr = "127.0.0.1:54321"
	reqPrev.Header.Set("Authorization", "Bearer "+invite.Token)
	recPrev := httptest.NewRecorder()
	h.handleFSPreview(recPrev, reqPrev)
	if recPrev.Code != http.StatusOK {
		t.Fatalf("handleFSPreview status = %d: %s", recPrev.Code, recPrev.Body.String())
	}

	entries := auditRing.recent(10)
	if len(entries) < 2 {
		t.Fatalf("expected >= 2 file audit entries, got %+v", entries)
	}
	if entries[0].Kind != "file" || entries[0].Action != "file_preview" || entries[0].Detail != "notes.txt" {
		t.Fatalf("unexpected latest file audit: %+v", entries[0])
	}
	if entries[1].Kind != "file" || entries[1].Action != "file_browse" {
		t.Fatalf("unexpected browse audit: %+v", entries[1])
	}
	for _, e := range entries {
		if strings.Contains(e.Detail, invite.Token) {
			t.Fatalf("audit leaked invite token: %+v", e)
		}
	}
}
