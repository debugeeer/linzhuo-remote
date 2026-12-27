package host

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"lanremote/internal/pairing"
)

func TestLANApprovalPolicyPersistence(t *testing.T) {
	p := accessTestProfile(t)
	const legacy = `{"mode":"known","service":false,"denyLogs":true,"denyUpdates":false,"denyFiles":true,"proxyPort":0}`
	h := &host{ctx: t.Context(), options: Options{policy: p}}
	for _, tc := range []struct {
		extra string
		want  bool
	}{
		{"", false},
		{`,"requireLANApproval":true`, true},
		{"", true}, // An older client saving unrelated settings.
		{`,"requireLANApproval":false`, false},
	} {
		var change AccessChange
		if err := json.Unmarshal([]byte(strings.TrimSuffix(legacy, "}")+tc.extra+"}"), &change); err != nil {
			t.Fatal(err)
		}
		h.grant = &approvalGrant{token: "stale", expires: time.Now().Add(time.Minute)}
		report, err := h.managePolicy(&change)
		if err != nil || !report.CanRequireLANApproval || report.RequireLANApproval != tc.want || h.grant != nil {
			t.Fatalf("save %q failed or left an earlier grant valid: %v", tc.extra, err)
		}
		loaded := newPolicyStore(false).read()
		if loaded.Invalid || loaded.RequireLANApproval != tc.want || loaded.AccessPolicy != change.AccessPolicy {
			t.Fatalf("unexpected policy after reload: %+v", loaded)
		}
	}
	for _, value := range []string{"null", `"yes"`, `true,"requireLANApproval":false`} {
		data := strings.TrimSuffix(legacy, "}") + `,"requireLANApproval":` + value + "}"
		if json.Unmarshal([]byte(data), &AccessChange{}) == nil {
			t.Errorf("accepted malformed value %s", value)
		}
	}
	if err := os.WriteFile(p.path, []byte(`{"mode":"lan"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if broken := newPolicyStore(false).read(); !broken.Invalid || !broken.RequireLANApproval {
		t.Fatal("invalid policy allowed unattended LAN access")
	}
}

func newLANApprovalHost(t *testing.T, service bool) *host {
	t.Helper()
	invite, _, err := pairing.New(netip.MustParseAddrPort("192.168.44.10:48731"))
	if err != nil {
		t.Fatal(err)
	}
	return &host{ctx: t.Context(), invite: invite, options: Options{
		approvals: true, serviceMode: service, requireInvite: service,
		isDirectLAN: func(_, _ netip.Addr) bool { return true },
		policy:      &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "lan"}, Service: service, RequireLANApproval: true}},
	}}
}

func lanApprovalRequest(path string) *http.Request {
	body := `{"name":"Office"}`
	if path == "/connect" {
		// A fixed preset avoids hardware queries. The request must stop before
		// the peer connection is created.
		body = `{"preset":"balanced","offer":{"type":"offer","sdp":"test"}}`
	}
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = "192.168.44.11:55000"
	return r
}

func TestLANApprovalPolicyRemembered(t *testing.T) {
	h := newLANApprovalHost(t, false)
	h.options.policy.report.Mode = "known"
	h.options.remembered = rememberedDevices(t.TempDir())
	request := func() *http.Request {
		r := lanApprovalRequest("/request")
		r.TLS = &tls.ConnectionState{HandshakeComplete: true, PeerCertificates: []*x509.Certificate{{RawSubjectPublicKeyInfo: []byte("remembered")}}}
		return r
	}
	id := requestDeviceFingerprint(request())
	if err := h.options.remembered.add(id); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		h.ctx = t.Context()
		for _, allow := range []bool{false, true} {
			w := httptest.NewRecorder()
			go h.requestApproval(w, request())
			synctest.Wait()
			pending := h.pendingRequest()
			if pending == nil || pending.CanRemember || h.grant != nil {
				t.Fatal("remembered caller did not require one-time consent")
			}
			if h.approve(pending.ID, true, true) == nil {
				t.Fatal("allowed remembering a one-time consent")
			}
			if err := h.approve(pending.ID, allow, false); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if w.Header().Get(lanApprovalHeader) != "required" {
				t.Fatal("missing mandatory approval marker")
			}
			if !allow {
				if w.Code != http.StatusForbidden || h.grant != nil {
					t.Fatal("declined request created a grant")
				}
				continue
			}
			if w.Code != http.StatusOK || h.grant == nil || !h.grant.approved || h.grant.rememberedFingerprint != "" ||
				h.validGrant(netip.MustParseAddr("192.168.44.12"), h.grant.token) {
				t.Fatal("missing explicit single-peer grant")
			}
			time.Sleep(grantWindow)
			if h.liveGrant() {
				t.Fatal("expired grant is still valid")
			}
		}
	})
	if !h.options.remembered.contains(id) {
		t.Fatal("changed the owner's trusted device list")
	}
	// Returning to the old policy must retain the existing remembered entry.
	h.ctx = t.Context()
	h.options.policy.report.RequireLANApproval = false
	w := httptest.NewRecorder()
	h.requestApproval(w, request())
	if w.Code != http.StatusOK || h.grant == nil || h.grant.approved || h.grant.rememberedFingerprint != id {
		t.Fatal("old remembered behavior was not restored")
	}
}

func TestLANApprovalPolicyConnectChallenge(t *testing.T) {
	for _, service := range []bool{false, true} {
		h := newLANApprovalHost(t, service)
		auto, err := h.issueGrant("automatic", netip.MustParseAddr("192.168.44.11"))
		if err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{h.invite.Token, auto} {
			for _, header := range []string{"", "Forwarded", "X-Real-IP", "X-Forwarded-For"} {
				r := lanApprovalRequest("/connect")
				r.Header.Set("Authorization", "Bearer "+token)
				if header != "" {
					r.Header.Set(header, "100.90.0.4")
				}
				w := httptest.NewRecorder()
				h.connect(w, r)
				if w.Code != http.StatusPreconditionRequired || w.Header().Get(lanApprovalHeader) != "required" || h.active != nil || strings.Contains(w.Body.String(), token) {
					t.Fatalf("service=%v manual=%v header=%q got status=%d", service, token == h.invite.Token, header, w.Code)
				}
			}
		}
		r := lanApprovalRequest("/connect")
		r.Header.Set("Authorization", "Bearer unknown")
		w := httptest.NewRecorder()
		h.connect(w, r)
		if w.Code != http.StatusUnauthorized || w.Header().Get(lanApprovalHeader) != "" {
			t.Fatal("invalid credential offered an approval challenge")
		}
	}
}

func TestLANApprovalPolicyServiceNoOwnerFallback(t *testing.T) {
	// Real loopback TLS pinned by the viewer. Only request metadata is
	// simulated, so the service evaluates a physical direct LAN request.
	server, service, _ := newApprovalTestServer(t)
	h := newLANApprovalHost(t, true)
	h.invite.Token = service.Token
	var unlocked atomic.Bool
	var prompts atomic.Int32
	h.options.interactive = &desktopBroker{
		check: testDesktopCheck(&unlocked),
		confirm: func(_ context.Context, req ApprovalRequest) error {
			if req.CanRemember || req.Address != "192.168.44.11" {
				t.Error("not a one-time LAN request")
			}
			prompts.Add(1)
			return errInteractiveDenied
		},
		serve: func(context.Context, netip.Addr, netip.Addr, chan<- pairing.Invite, func()) error {
			t.Error("started worker on denial")
			return errInteractiveDenied
		},
	}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.44.11:55000"
		ctx := context.WithValue(r.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(h.invite.Address))
		h.requestApproval(w, r.WithContext(ctx))
	})
	server.StartTLS()
	peer := service
	peer.Token = ""
	viewer := &Desktop{ownerInvites: map[[32]byte]pairing.Invite{service.Fingerprint: service}}
	for _, open := range []bool{false, true} {
		unlocked.Store(open)
		got, err := viewer.requestNearby(t.Context(), peer, "Office")
		var refusal *requestStatusError
		if got != "" || !errors.As(err, &refusal) || !refusal.requireLANApproval || refusal.canFallbackToOwnerInvite() {
			t.Fatalf("cached owner invite used after refusal, unlocked=%v, err=%v", open, err)
		}
	}
	if prompts.Load() != 1 {
		t.Fatalf("expected a single owner prompt, got %d", prompts.Load())
	}
	if saved, ok := viewer.savedOwnerInvite(peer.Fingerprint, peer.Address); !ok || saved != service.String() {
		t.Fatal("the cached owner link should be preserved for other authorized uses")
	}
}
