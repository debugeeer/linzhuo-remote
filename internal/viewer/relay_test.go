package viewer

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"lanremote/internal/host"
)

func TestRelayDesktopGuard(t *testing.T) {
	origin := "http://127.0.0.1:48733"
	for _, browser := range []bool{true, false} {
		mux := http.NewServeMux()
		d := desktopEndpoints{key: "test", host: &host.Desktop{}, linuxDesktop: browser}
		d.reportRelay = func(bool) { t.Error("failed request reported successful access") }
		d.register(mux, origin)
		for _, c := range []struct {
			path, source, key, body string
			want                    int
		}{
			{"config", origin, "", `{"mode":"off"}`, 403},
			{"favorites", origin, "", `{"action":"add"}`, 403},
			{"favorites", "https://example.invalid", "test", `{"action":"add"}`, 403},
			{"favorites", origin, "test", `{"action":"add","host":"192.168.1.5"}`, 400},
			{"favorites", origin, "test", `{"action":"switch"}`, 400},
			{"favorites", origin, "test", `{"action":"add"}`, 409},
			{"config", origin, "test", `{"mode":"off","replace":"192.168.1.6:7890"}`, 400},
			{"config", origin, "test", `{"mode":"off","favoriteId":"stale"}`, 400},
			{"config", "https://example.invalid", "test", `{"mode":"exit"}`, 403},
			{"config", origin, "test", `{"mode":"unexpected"}`, 400},
			{"config", origin, "test", `{"mode":"exit","network":"` + strings.Repeat("a", 64) + `","upstream":"http://127.0.0.1:7890"}`, 400},
			{"config", origin, "test", `{"mode":"exit","network":"` + strings.Repeat("a", 64) + `"}`, 400},
			{"config", origin, "test", `{"mode":"off","confirmation":"abc"}`, 400},
			{"config", origin, "test", `{"mode":"client","deviceId":"` + strings.Repeat("a", 64) + `"}`, 400},
			{"config", origin, "test", `{"mode":"client","system":true,"host":"192.168.1.6","port":7890,"deviceId":"` + strings.Repeat("a", 64) + `","confirmation":"abc"}`, 409},
			{"config", origin, "test", `{"mode":"client","system":true,"host":"127.0.0.1","port":7890}`, 400},
			{"test", origin, "test", `{"host":"192.168.1.6","port":48731}`, 400},
			{"test", origin, "test", `{"host":"192.168.1.6","port":7890}`, 409},
			{"test", origin, "test", `{"address":"192.168.1.15"}`, 400},
			{"status", origin, "", "", 403},
			{"status", origin, "test", "", 409},
			{"verify", origin, "", `{}`, 403},
			{"verify", origin, "test", `{"host":"192.168.1.6"}`, 400},
			{"verify", origin, "test", `null`, 400},
			{"verify", origin, "test", `{}`, 409},
			{"restore-backup", origin, "", `{}`, 403},
			{"restore-backup", origin, "test", `{"path":"external"}`, 400},
			{"restore-backup", origin, "test", `{}`, 409},
			{"machine", "https://example.invalid", "test", `{"action":"sync","endpoint":"192.168.1.6:7890"}`, 403},
			{"machine", origin, "", `{"action":"sync","endpoint":"192.168.1.6:7890"}`, 403},
			{"machine", origin, "test", `{"action":"other","endpoint":"192.168.1.6:7890"}`, 400},
			{"machine", origin, "test", `{"action":"clear","endpoint":"192.168.1.6:7890","command":"other"}`, 400},
			{"machine", origin, "test", `{"action":"sync","endpoint":"192.168.1.6:7890"}`, 409},
			{"config", origin, "test", `{"mode":"off","adopt":true}`, 400},
			{"config", origin, "test", `{"mode":"off","reclaim":true}`, 400},
			{"config", origin, "test", `{"mode":"client","system":true,"host":"192.168.1.6","port":7890,"reclaim":true,"confirmation":"abc"}`, 400},
		} {
			method := "POST"
			if c.path == "status" {
				method = "GET"
			}
			req := httptest.NewRequest(method, origin+"/api/host/relay/"+c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", c.source)
			req.Header.Set("X-LanRemote-Desktop", c.key)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			want := c.want
			if browser && runtime.GOOS != "linux" {
				want = http.StatusNotFound
			}
			if rec.Code != want {
				t.Errorf("browser=%v %s got %d want %d", browser, c.path, rec.Code, want)
			}
		}
	}
}
