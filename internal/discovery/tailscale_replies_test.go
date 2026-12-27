package discovery

import (
	"net/netip"
	"testing"
	"time"

	"lanremote/internal/netinfo"
)

func TestTailscaleRepliesRequireRecentAllowedTarget(t *testing.T) {
	now := time.Now()
	good := netip.MustParseAddr("100.88.1.1")
	denied := netip.MustParseAddr("100.88.1.2")
	stale := netip.MustParseAddr("100.88.1.3")
	unknown := netip.MustParseAddr("100.88.1.4")
	s := Service{
		opts:         Options{repliesOnly: true, AllowPeer: func(ip netip.Addr) bool { return ip != denied }},
		devices:      make(map[string]seenDevice),
		subnets:      []subnet{{network: netip.MustParsePrefix("100.88.1.0/24"), link: netinfo.Overlay}},
		probeTargets: map[netip.Addr]time.Time{good: now, denied: now, stale: now.Add(-probeExpiry)},
	}
	for _, ip := range []netip.Addr{unknown, denied, stale, good} {
		s.record(Device{ID: ip.String(), MAC: "mac", ProxyPort: 1234}, ip, now)
	}
	if len(s.devices) != 1 {
		t.Fatalf("got %d devices, expected only the allowed reply", len(s.devices))
	}
	got := s.devices[good.String()].device
	if got.Link != string(netinfo.Overlay) || got.MAC != "" || got.ProxyPort != 0 || got.Paired {
		t.Fatalf("unexpected overlay reply: %+v", got)
	}
}
