package viewer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplicitSyncTargets(t *testing.T) {
	id := strings.Repeat("a7", 32)
	if !validUpdateTargets([]string{id}) {
		t.Fatal("valid pin rejected")
	}
	for _, ids := range [][]string{nil, {""}, {"other"}, {id, id}, {strings.Repeat("z", 64)}} {
		if validUpdateTargets(ids) {
			t.Fatalf("accepted invalid targets %v", ids)
		}
	}
	var d desktopEndpoints
	for _, data := range []string{`{}`, `{"install":true,"targets":[]}`, `{"install":true,"targets":["bad"]}`} {
		w := httptest.NewRecorder()
		d.syncUpdateTrigger(w, httptest.NewRequest(http.MethodPost, "/api/host/sync-update", strings.NewReader(data)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unsafe default for %s: %d", data, w.Code)
		}
	}
	w := httptest.NewRecorder()
	d.syncUpdateStatus(w, httptest.NewRequest(http.MethodGet, "/api/host/sync-update?target=", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty target became a network-wide query: %d", w.Code)
	}
}
