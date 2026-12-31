package viewer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lanremote/internal/host"
)

func TestWebShareLocalAPIAuthorizationAndRoutes(t *testing.T) {
	isolateDesktopProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &desktopEndpoints{key: "web-share-test-key", host: host.NewDesktop(ctx)}
	defer d.host.Close()
	server, listener, origin, err := localServer(0, d)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	tests := []struct {
		name, method, path, key, reqOrigin, body string
		want                                     int
	}{
		{name: "anonymous_status_forbidden", method: http.MethodGet, path: "/api/web-share/status", want: http.StatusForbidden},
		{name: "cross_origin_status_forbidden", method: http.MethodGet, path: "/api/web-share/status", key: d.key, reqOrigin: "https://evil.test", want: http.StatusForbidden},
		{name: "authorized_status_ok", method: http.MethodGet, path: "/api/web-share/status", key: d.key, reqOrigin: origin, want: http.StatusOK},
		{name: "invalid_start_json", method: http.MethodPost, path: "/api/web-share/start", key: d.key, reqOrigin: origin, body: `{"unknown":1}`, want: http.StatusBadRequest},
		{name: "invalid_mode_rejected", method: http.MethodPost, path: "/api/web-share/start", key: d.key, reqOrigin: origin, body: `{"mode":"bad","allowInput":false}`, want: http.StatusConflict},
		{name: "stop_null_body_rejected", method: http.MethodPost, path: "/api/web-share/stop", key: d.key, reqOrigin: origin, body: `null`, want: http.StatusBadRequest},
		{name: "authorized_stop_ok", method: http.MethodPost, path: "/api/web-share/stop", key: d.key, reqOrigin: origin, body: `{}`, want: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, origin+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Origin", tc.reqOrigin)
			req.Header.Set("X-LanRemote-Desktop", tc.key)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			server.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s status=%d, want %d (body=%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
			}
			if rec.Code == http.StatusOK {
				var st host.WebShareStatus
				if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
					t.Fatalf("failed to decode WebShareStatus: %v", err)
				}
				if st.Enabled {
					t.Fatalf("expected disabled status, got %+v", st)
				}
			}
		})
	}
}

func TestWebShareCLIUnavailable(t *testing.T) {
	server, listener, origin, err := localServer(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	req := httptest.NewRequest(http.MethodGet, origin+"/api/web-share/status", nil)
	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("CLI mode /api/web-share/status = %d, want 404", rec.Code)
	}
}
