package host

import (
	"context"
	"net/http"
	"net/netip"
	"testing"

	"lanremote/internal/pairing"
)

func TestManualLANApprovalGrant(t *testing.T) {
	owner, _, err := pairing.New(netip.MustParseAddrPort("192.168.44.10:48731"))
	if err != nil {
		t.Fatal(err)
	}
	worker, _, err := pairing.New(netip.MustParseAddrPort("192.168.44.10:48732"))
	if err != nil {
		t.Fatal(err)
	}
	ticket := owner
	ticket.Token = worker.Token
	for _, test := range []struct {
		name                  string
		required, interactive bool
		result                pairing.Invite
		ok                    bool
		calls                 int
	}{
		{"ordinary", false, false, ticket, true, 1},
		{"owner-cannot-be-reused", false, false, owner, false, 1},
		{"no-implicit-delegation", false, false, worker, false, 1},
		{"legacy-service", false, true, worker, false, 1},
		{"declined", true, false, worker, false, 1},
		{"authorized-worker", true, true, worker, true, 2},
		{"no-service-grant", true, true, ticket, false, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			post := func(ctx context.Context, peer pairing.Invite, name string, interactive bool) (string, error) {
				calls++
				if peer != owner || name != "test" || interactive != (calls == 2) {
					t.Fatal("incorrect invitation or approval stage")
				}
				if !interactive && (test.required || test.interactive) {
					return "", &requestStatusError{status: http.StatusForbidden, interactive: test.interactive, requireLANApproval: test.required}
				}
				return test.result.String(), nil
			}
			got, err := requestManualLANApproval(t.Context(), owner, "test", post)
			if (err == nil) != test.ok || calls != test.calls || (test.ok && got != test.result.String()) || (!test.ok && got != "") {
				t.Fatalf("expected success=%v, calls=%d, got err=%v, calls=%d", test.ok, test.calls, err, calls)
			}
		})
	}
}
