package host

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"testing/synctest"
)

func newCurtainGrantRequest(t *testing.T) (*host, *http.Request, string) {
	t.Helper()
	h := newLANApprovalHost(t, false)
	h.options.policy.report.RequireLANApproval = false
	h.options.remembered = rememberedDevices(t.TempDir())
	r := lanApprovalRequest("/request")
	r.TLS = &tls.ConnectionState{
		HandshakeComplete: true,
		PeerCertificates:  []*x509.Certificate{{RawSubjectPublicKeyInfo: []byte("selected controller")}},
	}
	id := requestDeviceFingerprint(r)
	if err := h.options.remembered.add(id); err != nil {
		t.Fatal(err)
	}
	h.options.policy.report.CurtainFor = id
	return h, r, id
}

// Model /connect after the ticket has been checked, without negotiating WebRTC.
func consumeCurtainGrant(t *testing.T, h *host, want string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	source := netip.MustParseAddr("192.168.44.11")
	if h.grant == nil || !h.validGrant(source, h.grant.token) || h.grant.rememberedFingerprint != "" {
		t.Fatal("missing ticket or unexpected remembered-device exemption")
	}
	token := h.grant.token
	s := &session{host: h, source: source, token: token}
	h.bindApprovedSession(s, false)
	if h.grant != nil || h.validGrant(source, token) || h.active != s {
		t.Fatal("ticket was not consumed exactly once")
	}
	if s.curtainPrincipal != want || s.curtainAllowed() != (want != "") {
		t.Fatalf("unexpected curtain identity %q, want %q", s.curtainPrincipal, want)
	}
}

func TestCurtainGrantDirectLAN(t *testing.T) {
	for _, scenario := range []string{"selected", "disabled", "other-device", "owner-link-required", "no-tls", "restricted", "service"} {
		t.Run(scenario, func(t *testing.T) {
			h, r, id := newCurtainGrantRequest(t)
			want := ""
			switch scenario {
			case "selected":
				want = id
			case "disabled":
				h.options.policy.report.CurtainFor = ""
			case "other-device":
				r.TLS.PeerCertificates[0].RawSubjectPublicKeyInfo = []byte("other")
			case "owner-link-required":
				h.options.policy.report.CurtainFor = "owner"
			case "no-tls":
				h.options.policy.report.CurtainFor = "owner"
				r.Header.Set("Authorization", "Bearer "+h.invite.Token)
				r.TLS = nil
			case "restricted":
				h.options.restrictedHost = true
			case "service":
				h.options.serviceMode = true
				h.options.requireInvite = true
			}
			w := httptest.NewRecorder()
			h.requestApproval(w, r)
			if w.Code != http.StatusOK || h.grant == nil || h.grant.approved {
				t.Fatal("changed default LAN admission")
			}
			consumeCurtainGrant(t, h, want)
		})
	}
}

func TestCurtainGrantAfterLocalApproval(t *testing.T) {
	for _, scenario := range []string{"owner", "wrong-token", "selected", "strict", "denied"} {
		t.Run(scenario, func(t *testing.T) {
			h, r, id := newCurtainGrantRequest(t)
			h.options.policy.report.RequireLANApproval = true
			want := ""
			switch scenario {
			case "owner", "denied":
				h.options.policy.report.CurtainFor = "owner"
				r.Header.Set("Authorization", "Bearer "+h.invite.Token)
				r.TLS.PeerCertificates = nil
				want = "owner"
			case "wrong-token":
				h.options.policy.report.CurtainFor = "owner"
				r.Header.Set("Authorization", "Bearer unknown")
			case "selected":
				want = id
			case "strict":
				h.options.policy.report.Mode = "strict"
			}
			synctest.Test(t, func(t *testing.T) {
				h.ctx = t.Context()
				w := httptest.NewRecorder()
				go h.requestApproval(w, r)
				synctest.Wait()
				p := h.pendingRequest()
				if p == nil || p.CanRemember || h.grant != nil {
					t.Fatal("screen identity bypassed one-time approval")
				}
				if err := h.approve(p.ID, scenario != "denied", false); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if scenario == "denied" {
					if w.Code != http.StatusForbidden || h.grant != nil {
						t.Fatal("issued a ticket after rejection")
					}
					return
				}
				if w.Code != http.StatusOK || h.grant == nil || !h.grant.approved {
					t.Fatal("missing confirmed ticket")
				}
				consumeCurtainGrant(t, h, want)
			})
		})
	}
}

func TestCurtainGrantRevocation(t *testing.T) {
	h, r, id := newCurtainGrantRequest(t)
	h.options.policy = accessTestProfile(t)
	h.options.policy.report.CurtainFor = id
	h.requestApproval(httptest.NewRecorder(), r)
	if h.grant == nil || h.grant.curtainPrincipal != id {
		t.Fatal("missing authorized ticket")
	}
	if _, err := h.managePolicy(&AccessChange{Revoke: id}); err != nil {
		t.Fatal(err)
	}
	if h.grant != nil || h.options.remembered.contains(id) {
		t.Fatal("revocation retained the outstanding ticket or trust entry")
	}
	retry := lanApprovalRequest("/request")
	retry.TLS = r.TLS
	h.requestApproval(httptest.NewRecorder(), retry)
	consumeCurtainGrant(t, h, "")
}

func TestCurtainGrantOwnerDoesNotInheritTicket(t *testing.T) {
	h, r, id := newCurtainGrantRequest(t)
	h.requestApproval(httptest.NewRecorder(), r)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.grant == nil || h.grant.curtainPrincipal != id {
		t.Fatal("missing authorized ticket")
	}
	s := &session{host: h, token: h.invite.Token}
	h.bindApprovedSession(s, true)
	if h.grant != nil || s.curtainPrincipal != "owner" || s.curtainAllowed() {
		t.Fatal("owner connection reused a pending device's permission")
	}
}
