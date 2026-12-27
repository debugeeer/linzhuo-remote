package host

import (
	"net/netip"
	"testing"

	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
)

func TestServiceOverlayPolicy(t *testing.T) {
	for _, settings := range []*DesktopNetworkSettings{nil, {}, {Scope: pairing.ScopeLAN}, {Scope: pairing.ScopeCustom}} {
		if _, enabled := overlayPolicy(settings); enabled {
			t.Fatalf("unexpected overlay discovery with %+v", settings)
		}
	}
	settings := &DesktopNetworkSettings{Scope: pairing.ScopeCustom, CIDRs: []netip.Prefix{netip.MustParsePrefix("100.71.1.0/24")}}
	policy, enabled := overlayPolicy(settings)
	if !enabled || !pairing.IsAllowedPeer(netip.MustParseAddr("100.71.1.1"), policy.CIDRs) || pairing.IsAllowedPeer(netip.MustParseAddr("100.71.2.1"), policy.CIDRs) {
		t.Fatal("custom policy must preserve allowed prefixes")
	}
}

func TestServiceOverlayMergePrefersLAN(t *testing.T) {
	lan := discovery.Device{ID: "one", Name: "pc", Address: "192.168.1.10:48731"}
	overlay := []discovery.Device{
		{ID: "one", Name: "pc", Address: "100.74.1.1:48731"},
		{ID: "two", Name: "pc", Address: "100.74.1.2:48731"},
	}
	got := mergeServiceDevices([]discovery.Device{lan}, overlay)
	if len(got) != 2 || got[0] != lan || got[1] != overlay[1] {
		t.Fatalf("LAN must win by fingerprint, not by name: %+v", got)
	}
	if got := mergeServiceDevices(nil, overlay); len(got) != 2 {
		t.Fatalf("empty service snapshot lost overlay peers: %+v", got)
	}
}
