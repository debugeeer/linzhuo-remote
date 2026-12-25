package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/netrelay"
)

func TestRelayStartupRequiresExplicitConnection(t *testing.T) {
	c := netrelay.Config{Mode: "client", Host: "192.168.1.6", Port: 7890, System: true}
	var r relayRuntime
	b, _ := json.Marshal(c)
	r.readSelection(b)
	if !r.prefs.Environment || !r.prefs.AutoReconnect || !r.prefs.WinHTTP || r.pending != nil || r.armed || r.prefs.Mode != "off" {
		t.Fatal("upgrading old preferences automatically connected or lost new defaults")
	}
	c.Network = strings.Repeat("a", 64)
	c.AutoReconnect = true
	for _, test := range []struct {
		version int
		grant   string
		want    bool
	}{
		{0, "old", false}, {1, "", false}, {1, "test-only", true}, {2, "unrecognized", false},
	} {
		b, _ := json.Marshal(savedRelay{Config: c, Grant: test.grant, OptionsVersion: test.version})
		var fresh relayRuntime
		fresh.readSelection(b)
		if fresh.armed != test.want || (fresh.pending != nil) != test.want || fresh.prefs.ReconnectGrant != "" || fresh.prefs.Network != "" {
			t.Fatalf("invalid startup state for version %d", test.version)
		}
		if test.version == 1 && (fresh.prefs.Environment || fresh.prefs.WinHTTP) {
			t.Fatal("explicit options overwritten by defaults")
		}
	}
}

func TestRelayStartupManualDisconnectDisarms(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("APPDATA", temp)
	if path, err := desktopPreferencePath("netrelay.json"); err != nil || filepath.Clean(path) != filepath.Join(temp, "Linzhuo", "netrelay.json") {
		t.Fatal("test profile not isolated")
	}
	c := netrelay.Config{Mode: "client", Host: "192.168.1.6", Port: 7890, System: true, AutoReconnect: true, Network: strings.Repeat("b", 64)}
	r := relayRuntime{armed: true, pending: &c, prefs: c}
	if err := r.disarm(); err != nil {
		t.Fatal(err)
	}
	if r.pending != nil || r.armed {
		t.Fatal("still armed after disconnect")
	}
	b, err := readSavedRelayForTest()
	if err != nil {
		t.Fatal(err)
	}
	var fresh relayRuntime
	fresh.readSelection(b)
	if fresh.armed || fresh.pending != nil || fresh.prefs.Host != c.Host || !fresh.prefs.AutoReconnect {
		t.Fatal("disconnect must cancel startup without erasing selection")
	}
}
func readSavedRelayForTest() ([]byte, error) {
	path, err := desktopPreferencePath("netrelay.json")
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
