package netrelay

import (
	"os"
	"testing"
)

// Optional read-only integration check. Never log PAC data, environment
// values, hardware identifiers or the addresses of the user's interfaces.
func TestRelayWindowsReadOnly(t *testing.T) {
	if os.Getenv("LINZHUO_CHECK_NATIVE_RELAY") != "1" {
		t.Skip("opt-in local read-only check")
	}
	if _, err := readInetSetting(); err != nil {
		t.Fatal(err)
	}
	nets := Networks()
	t.Logf("Eligible LAN bindings: %d", len(nets))
	for _, n := range nets {
		if len(n.ID) != 64 || !n.Prefix.IsValid() {
			t.Fatal("invalid binding")
		}
	}
	if err := userWinHTTP(""); err != nil {
		t.Log("User-scoped WinHTTP unavailable")
	} else {
		t.Log("User-scoped WinHTTP detected")
	}
}
