//go:build windows

package host

import (
	"bufio"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/pairing"
)

func TestInteractiveWorkerScope(t *testing.T) {
	for _, row := range []struct{ local, peer, other string }{
		{"192.168.0.1", "192.168.0.2", "192.168.0.3"},
		{"fd01::1", "fd01::2", "fd01::3"},
	} {
		reader := bufio.NewReader(strings.NewReader(row.local + " " + row.peer + "\n"))
		opts, peer, err := interactiveWorkerOptions(reader)
		if err != nil {
			t.Fatal(err)
		}
		if opts.Listen != netip.AddrPortFrom(netip.MustParseAddr(row.local), 0) ||
			opts.MultiInterface || opts.NetworkScope != pairing.ScopeCustom ||
			len(opts.AllowedCIDRs) != 1 || peer != netip.MustParseAddr(row.peer) ||
			!pairing.IsAllowedPeer(peer, opts.AllowedCIDRs) ||
			pairing.IsAllowedPeer(netip.MustParseAddr(row.other), opts.AllowedCIDRs) {
			t.Fatal("worker must bind a random port on one interface and allow only the approved peer")
		}
		if !opts.requireInvite || !opts.approvals || opts.serviceMode || opts.identityPath != "" {
			t.Fatal("worker must use a fresh ordinary desktop identity and reject new approvals")
		}
	}
	for _, line := range []string{
		"10.1.0.1 10.1.0.2", "10.1.0.1\n", "10.1.0.1 10.1.0.2 extra\n",
		"0.0.0.0 10.1.0.2\n", "10.1.0.1 127.0.0.1\n", "10.1.0.1 10.1.0.1\n",
		"10.1.0.1 1.1.1.1\n", "10.1.0.1 fd01::2\n", "10.1.0.1 10.1.0.0/24\n",
	} {
		if _, _, err := interactiveWorkerOptions(bufio.NewReader(strings.NewReader(line))); err == nil {
			t.Errorf("accepted invalid worker input %q", line)
		}
	}
}

func TestAccessWorkerDenyFiles(t *testing.T) {
	for _, deny := range []bool{true, false} {
		line := "10.1.0.1 10.1.0.2"
		if deny {
			line += " deny-files"
		}
		opts, _, err := interactiveWorkerOptions(bufio.NewReader(strings.NewReader(line + "\n")))
		if err != nil {
			t.Fatal(err)
		}
		p := opts.policy.read()
		if p.LockOnDisconnect || p.DenyFiles != deny || !p.DenyLogs || !p.DenyUpdates || p.Mode != "strict" || p.ProxyPort != 0 {
			t.Fatalf("unexpected worker access: %+v", p)
		}
		opts, _, err = interactiveWorkerOptions(bufio.NewReader(strings.NewReader(line + " lock-on-disconnect\n")))
		if err != nil || !opts.policy.read().LockOnDisconnect || opts.policy.read().DenyFiles != deny {
			t.Fatalf("lost worker lock/file policy: %v", err)
		}
	}
}

func TestInteractiveWorkerSingleUseGrant(t *testing.T) {
	opts, peer, err := interactiveWorkerOptions(bufio.NewReader(strings.NewReader("10.1.0.1 10.1.0.2\n")))
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := pairing.New(netip.MustParseAddrPort("10.1.0.1:50481"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opts.onSession = func(connected bool, _ string) {
		if connected {
			t.Error("unexpected connection")
		}
		cancel()
	}
	h := &host{ctx: ctx, options: opts, invite: owner, api: webrtc.NewAPI(),
		input: &testInput{released: make(chan struct{}, 1)}, logger: log.New(io.Discard, "", 0)}
	grant, err := interactiveGrant(h, peer)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Fingerprint != owner.Fingerprint || grant.Address != owner.Address || grant.Token == owner.Token ||
		h.invite.Token != owner.Token || !h.validGrant(peer, grant.Token) ||
		h.validGrant(netip.MustParseAddr("10.1.0.3"), grant.Token) || time.Until(h.grant.expires) > grantWindow {
		t.Fatal("worker grant does not enforce the intended scope")
	}
	if _, err := interactiveGrant(h, peer); err == nil {
		t.Fatal("issued a second grant")
	}
	req := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(
			`{"preset":"wifi","offer":{"type":"offer","sdp":"bad sdp"}}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+grant.Token)
		r.RemoteAddr = netip.AddrPortFrom(peer, 55233).String()
		return r
	}
	if _, ok := h.ownerRequest(httptest.NewRecorder(), req("/update")); ok {
		t.Fatal("worker grant authorized an administrative operation")
	}
	w := httptest.NewRecorder()
	h.requestApproval(w, req("/request"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("nested /request returned %d", w.Code)
	}
	// Exercise the real /connect handler without opening a listener or capturing
	// a display. A failed negotiation must consume the grant and end the worker.
	w = httptest.NewRecorder()
	h.connect(w, req("/connect"))
	if w.Code != http.StatusBadRequest || ctx.Err() == nil || h.grant != nil || h.active != nil {
		t.Fatal("failed negotiation did not consume the grant and release the session")
	}
	w = httptest.NewRecorder()
	h.connect(w, req("/connect"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed grant returned %d", w.Code)
	}
}
