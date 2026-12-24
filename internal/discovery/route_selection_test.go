package discovery

import (
	"lanremote/internal/netinfo"
	"net/netip"
	"testing"
	"time"
)

func TestOverlappingSubnetsUseMostSpecificRoute(t *testing.T) {
	physical := subnet{network: netip.MustParsePrefix("192.168.4.0/24"), link: netinfo.Wired}
	tunnel := subnet{network: netip.MustParsePrefix("192.168.0.0/16"), link: netinfo.Overlay}
	target := netip.MustParseAddr("192.168.4.78")
	for _, networks := range [][]subnet{{tunnel, physical}, {physical, tunnel}} {
		if got, ok := subnetFor(target, networks); !ok || got != physical {
			t.Fatalf("selected %+v", got)
		}
	}
	tunnel.network = netip.MustParsePrefix("192.168.4.0/25")
	if got, ok := subnetFor(target, []subnet{physical, tunnel}); !ok || got != tunnel {
		t.Fatalf("more specific tunnel ignored: %+v", got)
	}
}
func TestDiscoveryNetworkChangeDropsStaleRoutePreference(t *testing.T) {
	wired := subnet{network: netip.MustParsePrefix("10.1.1.0/24"), link: netinfo.Wired}
	wifi := subnet{network: netip.MustParsePrefix("192.168.4.0/24"), link: netinfo.WiFi}
	s := Service{devices: make(map[string]seenDevice), subnets: []subnet{wired, wifi}}
	now := time.Now()
	record := func(addr string, delta time.Duration) {
		ip := netip.MustParseAddr(addr)
		s.record(Device{ID: "host", Address: netip.AddrPortFrom(ip, 48731).String()}, ip, now.Add(delta))
	}
	record("10.1.1.41", 0)
	record("192.168.4.42", time.Millisecond)
	if got := s.devices["host"].link; got != netinfo.Wired {
		t.Fatal(got)
	}
	s.subnets = []subnet{wifi}
	record("192.168.4.42", time.Second)
	if got := s.devices["host"].link; got != netinfo.WiFi {
		t.Fatalf("lost LAN: %s", got)
	}
}
