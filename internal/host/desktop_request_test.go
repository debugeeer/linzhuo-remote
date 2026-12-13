package host

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

func newApprovalTestServer(t *testing.T) (*httptest.Server, pairing.Invite, pairing.Invite) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	address := netip.MustParseAddrPort(server.Listener.Addr().String())
	service, cert, err := pairing.New(address)
	if err != nil {
		t.Fatal(err)
	}
	delegated, _, err := pairing.New(netip.AddrPortFrom(address.Addr(), address.Port()-1))
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	return server, service, delegated
}

func TestNearbyInteractiveApproval(t *testing.T) {
	const (
		needLink = "请粘贴配对链接"
		denied   = "对方已拒绝连接请求"
	)
	for _, tc := range []struct {
		name    string
		first   int
		message string
		offer   bool
		paired  bool
		second  int // zero means the second request must not happen
		want    string
	}{
		{"ordinary desktop", 200, "", false, true, 0, "grant"},
		{"legacy service", 404, "", false, true, 0, "saved"},
		{"locked paired", 403, needLink, false, true, 0, "saved"},
		{"locked unpaired", 403, needLink, false, false, 0, ""},
		{"service cannot prompt", 403, "请机主在被控电脑上登录并解锁普通桌面后重试，或使用最新的机主配对链接。", false, false, 0, ""},
		{"paired skips prompt", 403, needLink, true, true, 0, "saved"},
		{"explicit denial", 403, denied, true, true, 0, ""},
		{"changed identity approved", 403, needLink, true, false, 200, "desktop"},
		{"owner refused", 403, needLink, true, false, 403, ""},
		{"no response", 403, needLink, true, false, 408, ""},
		{"locked during request", 403, needLink, true, false, 404, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, grant, delegated := newApprovalTestServer(t)
			saved := grant
			saved.Token = strings.Repeat("A", 43)
			stored := saved
			stored.Address = netip.MustParseAddrPort("192.168.0.105:48731")
			if !tc.paired {
				stored.Fingerprint[0] ^= 1
			}
			desktop := &Desktop{}
			desktop.ownerInvites = map[[32]byte]pairing.Invite{stored.Fingerprint: stored}
			var calls atomic.Int32
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/request" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				code, message, reply := tc.first, tc.message, grant
				switch calls.Add(1) {
				case 1:
					if r.Header.Get(interactiveHeader) != "" {
						t.Error("asked for approval before checking saved pairing")
					}
					if tc.offer {
						w.Header().Set(interactiveHeader, "1")
					}
				case 2:
					if tc.second == 0 || r.Header.Get(interactiveHeader) != "1" {
						t.Error("unexpected or unmarked follow-up request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					code, message = tc.second, denied
					if code == http.StatusOK {
						w.Header().Set(interactiveHeader, interactiveDesktop)
						reply = delegated
					}
					// Even if a matching link becomes available while waiting, an
					// unsuccessful interactive attempt must never fall back to it.
					desktop.mu.Lock()
					desktop.ownerInvites[saved.Fingerprint] = saved
					desktop.mu.Unlock()
				default:
					t.Error("approval request repeated")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(code)
				if code == http.StatusOK {
					_ = json.NewEncoder(w).Encode(map[string]string{"invite": reply.String()})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
				}
			})
			server.StartTLS()
			peer := grant
			peer.Token = ""
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := desktop.requestNearby(ctx, peer, "Test desktop")
			if tc.name == "service cannot prompt" && (err == nil || !strings.Contains(err.Error(), "本机也没有匹配的机主授权")) {
				t.Fatalf("missing pairing diagnostic: %v", err)
			}
			wantCalls := int32(1)
			if tc.second != 0 {
				wantCalls++
			}
			if calls.Load() != wantCalls {
				t.Fatalf("got %d requests, want %d", calls.Load(), wantCalls)
			}
			want := map[string]string{"grant": grant.String(), "saved": saved.String(), "desktop": delegated.String()}[tc.want]
			if got != want || (err != nil) != (want == "") {
				t.Fatalf("unexpected pairing result, want %q, err=%v", tc.want, err)
			}
		})
	}
}

func TestRejectInvalidDesktopDelegation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interactive bool
		header      string
		alter       func(*pairing.Invite, pairing.Invite)
	}{
		{"unsolicited delegation", false, interactiveDesktop, nil},
		{"unmarked delegation", true, "", nil},
		{"wrong marker", true, "1", nil},
		{"different host", true, interactiveDesktop, func(i *pairing.Invite, _ pairing.Invite) {
			i.Address = netip.MustParseAddrPort("192.168.0.115:48731")
		}},
		{"same port", true, interactiveDesktop, func(i *pairing.Invite, s pairing.Invite) { i.Address = s.Address }},
		{"same certificate", true, interactiveDesktop, func(i *pairing.Invite, s pairing.Invite) { i.Fingerprint = s.Fingerprint }},
		{"same token", true, interactiveDesktop, func(i *pairing.Invite, s pairing.Invite) { i.Token = s.Token }},
		{"service invite", true, interactiveDesktop, func(i *pairing.Invite, s pairing.Invite) { *i = s }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, service, reply := newApprovalTestServer(t)
			if tc.alter != nil {
				tc.alter(&reply, service)
			}
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set(interactiveHeader, tc.header)
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"invite": reply.String()})
			})
			server.StartTLS()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := postConnectionRequest(ctx, service, "Test desktop", tc.interactive)
			if err == nil || got != "" || !strings.Contains(err.Error(), "无效的连接响应") {
				t.Fatalf("expected invalid response, got err=%v", err)
			}
		})
	}
}

func TestRequireInviteRequestAndOwnerFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:        netip.MustParseAddrPort("127.0.0.1:0"),
		approvals:     true,
		requireInvite: true,
		routing:       func() func() { return func() {} },
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	var invite pairing.Invite
	select {
	case invite = <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	discovered := invite
	discovered.Token = ""
	_, err := requestConnection(ctx, discovered, "Test Mac")
	if err == nil {
		t.Fatal("expected requireInvite host to reject /request")
	}
	var statusErr *requestStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected *requestStatusError, got %T: %v", err, err)
	}
	if statusErr.status != http.StatusForbidden || !statusErr.requireInvite || !statusErr.canFallbackToOwnerInvite() {
		t.Fatalf("unexpected statusErr: %+v", statusErr)
	}
	if !strings.Contains(statusErr.Error(), "配对链接") {
		t.Fatalf("expected pairing-link guidance, got %q", statusErr.Error())
	}

	// Verify explicit user rejection (403 without requireInvite) does NOT fallback,
	// while legacy v1.0.7 service 404 DOES allow fallback.
	if (&requestStatusError{status: http.StatusForbidden}).canFallbackToOwnerInvite() {
		t.Fatal("explicit 403 rejection must not fallback to saved owner invite")
	}
	if !(&requestStatusError{status: http.StatusNotFound}).canFallbackToOwnerInvite() {
		t.Fatal("legacy 404 service response must allow saved owner invite fallback")
	}

	// Verify savedOwnerInvite matches fingerprint and updates to freshly discovered address.
	desktop := &Desktop{}
	if _, ok := desktop.savedOwnerInvite(invite.Fingerprint, invite.Address); ok {
		t.Fatal("unexpected saved owner invite before RememberOwnerInvite")
	}
	oldAddr := netip.MustParseAddrPort("192.168.0.105:48731")
	oldInvite := invite
	oldInvite.Address = oldAddr
	if _, err := desktop.RememberOwnerInvite(oldInvite.String()); err != nil {
		t.Fatal(err)
	}
	newAddr := netip.MustParseAddrPort("192.168.0.101:48731")
	gotRaw, ok := desktop.savedOwnerInvite(invite.Fingerprint, newAddr)
	if !ok {
		t.Fatal("expected savedOwnerInvite to hit stored invite")
	}
	got, err := pairing.Parse(gotRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != newAddr || got.Token != invite.Token || got.Fingerprint != invite.Fingerprint {
		t.Fatalf("savedOwnerInvite = %+v, want addr=%s token=%s", got, newAddr, invite.Token)
	}
}
