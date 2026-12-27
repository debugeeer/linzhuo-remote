package viewer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"lanremote/internal/pairing"
)

func TestManualLANChallengeOnce(t *testing.T) {
	addr := netip.MustParseAddrPort("192.168.44.10:48731")
	owner, _, err := pairing.New(addr)
	if err != nil {
		t.Fatal(err)
	}
	dns, err := owner.WithEndpoint("pc.example.test:48731")
	if err != nil {
		t.Fatal(err)
	}
	a := newLANApprovals(nil)
	issued := 0
	a.approve = func(_ context.Context, peer pairing.Invite) (string, error) {
		issued++
		if peer != owner {
			t.Fatal("changed pinned peer or owner capability")
		}
		return "temporary", nil
	}
	response := &http.Response{StatusCode: http.StatusPreconditionRequired, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("untrusted"))}
	w := httptest.NewRecorder()
	if a.challenge(w, response, dns, &addr) {
		t.Fatal("accepted unmarked response")
	}
	response.Header.Set(lanApprovalHeader, "required")
	if !a.challenge(w, response, dns, &addr) || w.Code != 428 || w.Header().Get(lanApprovalHeader) != "required" {
		t.Fatal("missing real challenge")
	}
	var result struct{ Challenge string }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Challenge == "" || strings.Contains(w.Body.String(), owner.Token) {
		t.Fatal("invalid challenge payload")
	}
	request := func(data string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/pairing/lan-approval", strings.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		a.request(w, r)
		return w.Code
	}
	if request(`{"challenge":"other"}`) != 403 || request(w.Body.String()) != 200 || request(w.Body.String()) != 403 || issued != 1 {
		t.Fatal("challenge must be valid once")
	}
	a.mu.Lock()
	a.pending["expired"] = lanChallenge{peer: owner}
	a.mu.Unlock()
	if request(`{"challenge":"expired"}`) != 403 || issued != 1 {
		t.Fatal("expired challenge must not prompt the owner")
	}
	w = httptest.NewRecorder()
	wrong := netip.MustParseAddrPort("192.168.44.11:48731")
	if !a.challenge(w, response, owner, &wrong) || w.Code != 502 {
		t.Fatal("accepted changed numeric endpoint")
	}
}
