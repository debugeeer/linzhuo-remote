package host

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func testDesktopCheck(open *atomic.Bool) func() error {
	return func() error {
		if !open.Load() {
			return errors.New("test console inaccessible")
		}
		return nil
	}
}

func TestInteractiveEndToEnd(t *testing.T) {
	// Real TLS and the normal desktop client, with a fake local UI and worker.
	// Never display an OS prompt, read saved credentials or share the desktop.
	server, service, desktop := newApprovalTestServer(t)
	var unlocked atomic.Bool
	var prompts atomic.Int32
	events := make(chan bool, 2)
	broker := &desktopBroker{
		check: testDesktopCheck(&unlocked),
		confirm: func(ctx context.Context, req ApprovalRequest) error {
			if req.Name != "Office" || req.Address != "127.0.0.1" || req.CanRemember {
				t.Errorf("invalid consent request: %+v", req)
			}
			prompts.Add(1)
			return nil
		},
		serve: func(ctx context.Context, local, peer netip.Addr, ready chan<- pairing.Invite, connected func()) error {
			if local != service.Address.Addr() || peer != local {
				t.Error("unexpected local desktop endpoints")
			}
			select {
			case ready <- desktop:
			case <-ctx.Done():
				return ctx.Err()
			}
			connected()
			<-ctx.Done()
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h := &host{ctx: ctx, invite: service, options: Options{
		serviceMode: true, requireInvite: true, interactive: broker,
		isDirectLAN: func(_, _ netip.Addr) bool { return true },
		onSession:   func(connected bool, _ string) { events <- connected },
	}}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source, ok := localRequester(w, r)
		if !ok {
			return
		}
		h.requestInteractive(w, r, service.Address, source)
	})
	server.StartTLS()
	peer := service
	peer.Token = ""
	paired := &Desktop{ownerInvites: map[[32]byte]pairing.Invite{service.Fingerprint: service}}
	for _, open := range []bool{false, true} {
		unlocked.Store(open)
		got, err := paired.requestNearby(ctx, peer, "Office")
		if err != nil || got != service.String() || prompts.Load() != 0 {
			t.Fatalf("valid pairing disturbed (unlocked=%v): %v", open, err)
		}
	}
	// A stale fingerprint cannot be silently upgraded into unattended access.
	stale := service
	stale.Fingerprint[0] ^= 1
	viewer := &Desktop{ownerInvites: map[[32]byte]pairing.Invite{stale.Fingerprint: stale}}
	got, err := viewer.requestNearby(ctx, peer, "Office")
	if err != nil || got != desktop.String() || prompts.Load() != 1 {
		t.Fatalf("expected one approved desktop, prompts=%d, err=%v", prompts.Load(), err)
	}
	if _, ok := viewer.savedOwnerInvite(service.Fingerprint, peer.Address); ok {
		t.Fatal("one-time consent saved as an owner link")
	}
	wait := func(want bool) {
		t.Helper()
		select {
		case state := <-events:
			if state != want {
				t.Fatalf("session state=%v, want %v", state, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for session state %v", want)
		}
	}
	wait(true)
	if _, err := viewer.requestNearby(ctx, peer, "Office"); err == nil || prompts.Load() != 1 {
		t.Fatal("second simultaneous interactive request was allowed")
	}
	unlocked.Store(false)
	wait(false)
	if _, err := viewer.requestNearby(ctx, peer, "Office"); err == nil || prompts.Load() != 1 {
		t.Fatal("lock did not require owner pairing")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.grant != nil || h.pending != nil || h.active != nil {
		t.Fatal("service created an elevated grant or session")
	}
}

func TestInteractiveServiceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		prompt bool
	}{
		{"locked", 403, false}, {"overlay", 403, false}, {"elevated app", 403, false},
		{"occupied", 409, false}, {"malformed", 400, false}, {"local denial", 403, true},
		{"lock during approval", 403, true}, {"timeout", 408, true}, {"canceled request", 403, true},
		{"legacy request", 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := netip.MustParseAddrPort("192.168.0.4:48731")
			var open atomic.Bool
			open.Store(tc.name != "locked")
			called := false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			broker := &desktopBroker{
				check: testDesktopCheck(&open),
				confirm: func(_ context.Context, _ ApprovalRequest) error {
					called = true
					switch tc.name {
					case "timeout":
						return context.DeadlineExceeded
					case "lock during approval":
						open.Store(false)
						return nil
					case "canceled request":
						cancel()
						return nil
					}
					return errInteractiveDenied
				},
				serve: func(context.Context, netip.Addr, netip.Addr, chan<- pairing.Invite, func()) error {
					t.Error("started user desktop without approval")
					return errInteractiveDenied
				},
			}
			h := &host{ctx: t.Context(), invite: pairing.Invite{Address: local}, options: Options{
				serviceMode: tc.name != "elevated app", requireInvite: true, interactive: broker,
				isDirectLAN: func(_, _ netip.Addr) bool { return tc.name != "overlay" },
			}}
			if tc.name == "occupied" {
				h.active = &session{}
			}
			body := `{"name":"Office"}`
			if tc.name == "malformed" {
				body = `{"name":""}`
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/request", strings.NewReader(body))
			var logs strings.Builder
			h.logger = log.New(&logs, "", 0)
			req.RemoteAddr = "192.168.0.13:55440"
			req.Header.Set("Content-Type", "application/json")
			if tc.name != "legacy request" {
				req.Header.Set(interactiveHeader, "1")
			}
			w := httptest.NewRecorder()
			if tc.name == "elevated app" {
				h.requestApproval(w, req)
			} else {
				h.requestInteractive(w, req, local, netip.MustParseAddr("192.168.0.13"))
			}
			if w.Code != tc.status || called != tc.prompt || h.grant != nil || h.pending != nil {
				t.Fatalf("status=%d prompt=%v", w.Code, called)
			}
			if (w.Header().Get(interactiveHeader) == "1") != (tc.name == "legacy request") {
				t.Fatal("unexpected confirmation offer")
			}
			if tc.name == "locked" || tc.name == "overlay" {
				message := w.Body.String()
				if !strings.Contains(message, "配对链接") || strings.Contains(message, "test console inaccessible") {
					t.Fatal("missing owner fallback or leaked console details", message)
				}
				if tc.name == "locked" && (!strings.Contains(message, "登录并解锁") || !strings.Contains(logs.String(), "test console inaccessible")) {
					t.Fatal("missing local diagnostic or remote approval guidance")
				}
				if tc.name == "overlay" && (!strings.Contains(message, "局域网直连") || logs.Len() != 0) {
					t.Fatal("non-direct peer should not probe the console")
				}
			}
		})
	}
}

func TestDirectLANUnattendedServiceConnectsWithoutPairing(t *testing.T) {
	local := netip.MustParseAddrPort("192.168.10.48:48731")
	invite, _, err := pairing.New(local)
	if err != nil {
		t.Fatal(err)
	}
	h := &host{ctx: t.Context(), invite: invite, options: Options{
		approvals: true, serviceMode: true, requireInvite: true,
		isDirectLAN: func(_, _ netip.Addr) bool { return true },
	}}
	req := httptest.NewRequest(http.MethodPost, "/request", strings.NewReader(`{"name":"Host"}`))
	req.RemoteAddr = "192.168.10.47:55440"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.requestApproval(w, req)
	if w.Code != http.StatusOK || h.grant == nil {
		t.Fatalf("direct LAN unattended service should grant without pairing: status=%d body=%s", w.Code, w.Body.String())
	}

	hOverlay := &host{ctx: t.Context(), invite: invite, options: Options{
		approvals: true, serviceMode: true, requireInvite: true,
		isDirectLAN: func(_, _ netip.Addr) bool { return false },
	}}
	req2 := httptest.NewRequest(http.MethodPost, "/request", strings.NewReader(`{"name":"Remote"}`))
	req2.RemoteAddr = "100.64.0.2:55440"
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	hOverlay.requestApproval(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("overlay unattended service should still require invite: status=%d", w2.Code)
	}
}
