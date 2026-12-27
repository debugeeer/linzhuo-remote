package host

import (
	"context"
	"testing"

	"lanremote/internal/netrelay"
)

func TestMacUpdatePausesPendingRelayWithoutRevokingGrant(t *testing.T) {
	d := &Desktop{}
	r := &d.relay
	r.client = netrelay.NewManager(t.TempDir())
	r.enabled.Store(true)
	pending := &netrelay.Config{Mode: "client", ReconnectGrant: "test"}
	r.armed, r.pending = true, pending
	resume, err := d.PrepareRelayForUpdate(context.Background())
	if err != nil || resume == nil || r.enabled.Load() || !r.armed || r.pending != pending {
		t.Fatalf("prepare lost authorization or allowed a reconnect: %v", err)
	}
	if _, err := d.Relay(context.Background(), &netrelay.Config{Mode: "off"}); err == nil {
		t.Fatal("relay changes allowed during handoff")
	}
	resume()
	if !r.enabled.Load() || !r.armed || r.pending != pending {
		t.Fatal("failed launch did not return relay controls")
	}
	d.closeRelay()
	resume()
	if r.enabled.Load() {
		t.Fatal("closed desktop reactivated")
	}
}
