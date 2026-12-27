package host

import (
	"strings"
	"testing"

	"lanremote/internal/netrelay"
)

func TestRelayDesktopPreferences(t *testing.T) {
	peer := strings.Repeat("a", 64)
	data := []byte(`{"mode":"client","system":true,"deviceId":"` + peer + `","host":"192.168.1.6","port":7890,"confirmation":"stale","network":"old"}`)
	prefs := relayPreferences(data)
	if prefs.Mode != "off" || !prefs.System || prefs.DeviceID != peer || prefs.Host != "192.168.1.6" || prefs.Port != 7890 || prefs.Network != "" || prefs.Confirmation != "" {
		t.Fatalf("unexpected saved selection %+v", prefs)
	}
	for _, legacy := range []string{
		`{"mode":"client","system":true,"deviceId":"` + peer + `"}`,
		`{"mode":"exit","network":"old","upstream":"http://127.0.0.1:7890"}`,
		`{"mode":"client","system":true,"host":"127.0.0.1","port":48735}`,
		`{"mode":"client","system":true,"host":"192.168.1.6","port":48731}`,
	} {
		prefs = relayPreferences([]byte(legacy))
		if prefs.Mode != "off" || !prefs.System || prefs.Host != "" || prefs.Port != 0 || prefs.DeviceID != "" {
			t.Fatalf("restored obsolete proxy configuration %+v", prefs)
		}
	}
}

func TestRelayReadback(t *testing.T) {
	for _, tc := range []struct {
		state  string
		status netrelay.Status
	}{
		{"off", netrelay.Status{}},
		{"active", netrelay.Status{Online: true}},
		{"failed", netrelay.Status{ProxyChange: "auth"}},
		{"paused", netrelay.Status{Paused: true, Suspended: true, ProxyChange: "https"}},
		{"pending", netrelay.Status{ReconnectPending: true, Error: "waiting"}},
		{"suspended", netrelay.Status{Suspended: true, Error: "offline"}},
	} {
		got := relayReadback(&tc.status)
		if got.State != tc.state || got.Change != tc.status.ProxyChange {
			t.Errorf("expected %s, got %+v", tc.state, got)
		}
	}
	readback := relayReadback(&netrelay.Status{Online: true, Verification: "ok", ProxyChange: "bypass"})
	if readback.Verification != "ok" || readback.Change != "bypass" {
		t.Fatal("missing safe labels")
	}
	readback.State, readback.Change, readback.Verification = "peer address", "PAC URL", "secret"
	if got := readback.Safe(); got.State != "unknown" || got.Change != "" || got.Verification != "" {
		t.Fatal("accepted non-enum proxy metadata")
	}
}

func TestRelayDesktopOnly(t *testing.T) {
	d := &Desktop{ctx: t.Context(), serviceMode: true}
	d.InitRelay()
	if d.relay.enabled.Load() || d.relay.client != nil || d.relay.cancel != nil {
		t.Fatal("service initialized user proxy controls")
	}
	if _, err := d.Relay(t.Context(), nil); err == nil {
		t.Fatal("service exposed user proxy settings")
	}
	d.closeRelay()

	user := &Desktop{ctx: t.Context()}
	user.relay.client = netrelay.NewManager(t.TempDir())
	user.relay.enabled.Store(true)
	defer user.closeRelay()
	legacy := netrelay.Config{Mode: "exit", Network: strings.Repeat("b", 64)}
	if _, err := user.Relay(t.Context(), &legacy); err == nil {
		t.Fatal("accepted a legacy exit")
	}
	if _, err := user.TestRelay(t.Context(), legacy); err == nil {
		t.Fatal("accepted a legacy test")
	}
	if user.run != nil || user.passive != nil || user.relay.client.Active() {
		t.Fatal("invalid request changed the desktop state")
	}
}
