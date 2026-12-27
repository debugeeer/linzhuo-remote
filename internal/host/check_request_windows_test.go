//go:build relaytrial

package host

import (
	"lanremote/internal/update"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrialCheckAuth(t *testing.T) {
	old := update.BuildID
	defer func() { update.BuildID = old }()
	h := &host{}
	h.options.serviceMode = true
	h.invite.Token = "test-token"
	h.options.policy = &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "lan"}}}
	for _, tc := range []struct {
		build, path, auth string
		want              int
	}{
		{"release-test", "version", "test-token", 404},
		{"trial-test", "proxy", "", 401},
		{"trial-test", "proxy", "wrong", 401},
		{"trial-test", "version", "test-token", 200},
		{"trial-test", "version", "test-token", 403},
		{"trial-test", "proxy?cmd=x", "test-token", 400},
		{"trial-test", "exec", "test-token", 400},
	} {
		h.options.policy.report.DenyLogs = tc.want == 403
		update.BuildID = tc.build
		mux := http.NewServeMux()
		h.registerTrialChecks(mux)
		r := httptest.NewRequest("GET", "/trial/check/"+tc.path, nil)
		r.RemoteAddr = "192.168.1.3:5000"
		r.Header.Set("Authorization", "Bearer "+tc.auth)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s got %d want %d", tc.path, w.Code, tc.want)
		}
	}
}
