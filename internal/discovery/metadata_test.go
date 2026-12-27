package discovery

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"lanremote/internal/netinfo"
)

func TestAnnouncementOptionalMetadata(t *testing.T) {
	ip := netip.MustParseAddr("192.168.4.5")
	for _, tc := range []struct {
		fields, platform, app string
		proxy                 uint16
	}{
		{"", "", "", 0},
		{`,"os":"linux","appVersion":"v0.9.4","proxyPort":7890,"paired":true`, "linux", "0.9.4", 7890},
		{`,"os":"darwin","appVersion":"0.0.0-dev","proxyPort":48731`, "darwin", "0.0.0-dev", 0},
		{`,"os":"unknown","appVersion":"--v","proxyPort":8080`, "", "", 0},
		{`,"os":[],"appVersion":3,"proxyPort":-1`, "", "", 0},
		{`,"os":"ios","proxyPort":"7890"`, "ios", "", 0},
	} {
		packet := fmt.Sprintf(`{"protocol":"lanremote","version":1,"name":"host","port":8080,"fingerprint":%q%s}`, strings.Repeat("b", 64), tc.fields)
		got, ok := decode([]byte(packet), ip, "")
		if !ok || got.Address != "192.168.4.5:8080" || got.Paired || got.OS != tc.platform || got.Version != tc.app || got.ProxyPort != tc.proxy {
			t.Fatalf("unexpected optional fields %s: %+v", tc.fields, got)
		}
	}
}

func TestAnnouncementProxyHintOnlyOnDirectLAN(t *testing.T) {
	prefix := netip.MustParsePrefix("192.168.4.4/24")
	ip := netip.MustParseAddr("192.168.4.5")
	for _, link := range []netinfo.Link{netinfo.Wired, netinfo.WiFi, netinfo.Overlay, netinfo.Routed} {
		s := Service{devices: map[string]seenDevice{}, subnets: []subnet{{local: prefix.Addr(), network: prefix.Masked(), broadcast: broadcastAddress(prefix), link: link}}}
		s.record(Device{ID: "peer", ProxyPort: 7890}, ip, time.Now())
		seen, ok := s.devices["peer"]
		if !ok || (seen.device.ProxyPort == 7890) != (link == netinfo.Wired || link == netinfo.WiFi) {
			t.Fatal("unexpected proxy hint", link)
		}
	}
}
