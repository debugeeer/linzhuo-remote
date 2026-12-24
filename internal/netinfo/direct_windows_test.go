package netinfo

import (
	"net/netip"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsLinkEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, alias, desc string
		kind, medium      uint32
		flags             uint8
		want              Link
	}{
		{"renamed Ethernet", "Fortune LAN", "Realtek PCIe GbE Family Controller", 6, 14, 5, Wired},
		{"renamed WiFi", "办公 VPN 排除", "Intel Wi-Fi 6", 71, 9, 1, WiFi},
		{"unknown medium, suspicious alias", "Fortune LAN", "Ethernet", 6, 0, 1, Virtual},
		{"ordinary virtual name", "Ethernet", "Network adapter", 6, 14, 0, Virtual},
		{"filter", "Ethernet", "Network adapter", 6, 14, 3, Virtual},
		{"bridge", "Network Bridge", "Ethernet", 6, 14, 5, Virtual},
		{"bridge driver", "Ethernet", "Microsoft Network Bridge", 6, 14, 5, Virtual},
		{"VPN driver", "Ethernet", "Wintun Userspace Tunnel", 6, 14, 5, Overlay},
		{"proxy", "Ethernet", "Proxy TAP adapter", 6, 14, 5, Virtual},
		{"local proxy", "Clash", "Ethernet", 6, 14, 5, Virtual},
		{"tunnel", "LAN", "Network adapter", 131, 14, 5, Virtual},
		{"wrong medium", "LAN", "Network adapter", 6, 9, 5, Virtual},
		{"driver absent", "LAN", "", 6, 14, 5, Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := windows.MibIfRow2{InterfaceLuid: 7, InterfaceIndex: 4, Type: tc.kind, OperStatus: 1, PhysicalMediumType: tc.medium, InterfaceAndOperStatusFlags: tc.flags}
			if got := windowsLink(tc.kind, 7, 4, &row, netip.MustParseAddr("192.168.1.5"), tc.alias, tc.desc); got != tc.want {
				t.Fatalf("link = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestWindowsDirectPeer(t *testing.T) {
	n := windowsInterface{Interface: Interface{Addr: netip.MustParseAddr("192.168.10.7"), Prefix: netip.MustParsePrefix("192.168.10.0/24"), Link: WiFi}, index: 4, luid: 7}
	v := n
	v.Link = Virtual
	v.index = 5
	peer := netip.MustParseAddr("192.168.10.11")
	yes := func(windowsInterface, netip.Addr) bool { return true }
	no := func(windowsInterface, netip.Addr) bool { return false }
	other := n
	other.Addr = netip.MustParseAddr("10.0.0.7")
	other.Prefix = netip.MustParsePrefix("10.0.0.0/24")
	if !windowsDirectPeer([]windowsInterface{other, n}, n.Addr, peer, yes) ||
		windowsDirectPeer([]windowsInterface{other, n}, other.Addr, peer, yes) ||
		windowsDirectPeer([]windowsInterface{n}, n.Addr, peer, no) ||
		windowsDirectPeer([]windowsInterface{n, v}, n.Addr, peer, yes) ||
		windowsDirectPeer([]windowsInterface{v}, n.Addr, peer, yes) ||
		windowsDirectPeer([]windowsInterface{n}, n.Addr, n.Addr, yes) ||
		windowsDirectPeer([]windowsInterface{n}, n.Addr, netip.MustParseAddr("192.168.11.11"), yes) {
		t.Fatal("expected only a unique physical on-link peer")
	}
	n.Name = "WLAN"
	n.Addr = netip.MustParseAddr("fe80::1%WLAN")
	n.Prefix = netip.MustParsePrefix("fe80::/64")
	if !windowsDirectPeer([]windowsInterface{n}, n.Addr, netip.MustParseAddr("fe80::2%4"), yes) ||
		windowsDirectPeer([]windowsInterface{n}, n.Addr, netip.MustParseAddr("fe80::2%5"), yes) {
		t.Fatal("unexpected IPv6 zone match")
	}
}

func TestWindowsOnLinkRoute(t *testing.T) {
	n := windowsInterface{Interface: Interface{Prefix: netip.MustParsePrefix("192.168.1.0/24")}, index: 4, luid: 7}
	route := windows.MibIpForwardRow2{InterfaceIndex: n.index, InterfaceLuid: n.luid}
	route.DestinationPrefix.Prefix.Family = windows.AF_INET
	route.DestinationPrefix.PrefixLength = 24
	route.NextHop.Family = windows.AF_INET
	if !matchesOnLink(n, windows.AF_INET, route) {
		t.Fatal("valid physical route refused")
	}
	for _, change := range []func(*windows.MibIpForwardRow2){
		func(r *windows.MibIpForwardRow2) { r.NextHop.Data[0] = 1 },
		func(r *windows.MibIpForwardRow2) { r.InterfaceIndex++ },
		func(r *windows.MibIpForwardRow2) { r.InterfaceLuid++ },
		func(r *windows.MibIpForwardRow2) { r.Loopback = 1 },
		func(r *windows.MibIpForwardRow2) { r.DestinationPrefix.PrefixLength = 0 },
	} {
		r := route
		change(&r)
		if matchesOnLink(n, windows.AF_INET, r) {
			t.Fatal("gateway, loopback or changed route trusted")
		}
	}
}
