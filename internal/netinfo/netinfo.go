// Package netinfo classifies local network interfaces (wired, Wi-Fi, overlay, virtual)
// so hosts can pick the best LAN/private address and tune streaming for the link.
package netinfo

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	"lanremote/internal/pairing"
)

// Link describes the physical or logical medium of a local interface.
type Link string

const (
	Wired   Link = "wired"
	WiFi    Link = "wifi"
	Overlay Link = "vpn"
	Routed  Link = "routed"
	Virtual Link = "virtual"
	Unknown Link = "unknown"
)

// Interface is one private/overlay network address on an active local interface.
type Interface struct {
	Name        string
	Addr        netip.Addr
	Prefix      netip.Prefix
	Link        Link
	Gateway     bool
	NetworkID   string
	IfIndex     uint32
	IPv4Gateway netip.Addr
}

// virtualHints match adapters created by hypervisors, VPNs, proxies and
// remote-desktop tools. Their addresses are rarely reachable by direct LAN peers.
var virtualHints = []string{
	"virtual", "hyper-v", "vethernet", "vmware", "vmnet", "virtualbox", "vbox",
	"tap-", "tap ", "tun", "wintun", "wireguard", "tailscale", "zerotier", "openvpn",
	"easytier", "npcap", "loopback", "parsec", "gameviewer", "radmin", "hamachi",
	"vpn", "clash", "mihomo", "sing-box", "docker", "wsl", "bluetooth", "bridge",
	"utun", "awdl", "llw", "veth", "virbr", "br-",
}

// localVirtualHints match host-local bridges, hypervisors, containers, and local
// proxy TUN devices that should stay Virtual even if they carry private/CGNAT IPs.
var localVirtualHints = []string{
	"docker", "wsl", "hyper-v", "vethernet", "vmware", "vmnet", "virtualbox", "vbox",
	"virbr", "veth", "br-", "awdl", "llw", "loopback", "bluetooth", "bridge",
	"parsec", "gameviewer", "npcap", "clash", "mihomo", "sing-box",
}

func looksVirtual(names ...string) bool {
	for _, name := range names {
		lower := strings.ToLower(name)
		for _, hint := range virtualHints {
			if strings.Contains(lower, hint) {
				return true
			}
		}
	}
	return false
}

func looksLocalVirtual(names ...string) bool {
	for _, name := range names {
		lower := strings.ToLower(name)
		for _, hint := range localVirtualHints {
			if strings.Contains(lower, hint) {
				return true
			}
		}
	}
	return false
}

func classifyAddress(link Link, addr netip.Addr, names ...string) Link {
	if looksLocalVirtual(names...) {
		return Virtual
	}
	addr = addr.Unmap()
	for _, name := range names {
		name = strings.ToLower(name)
		switch {
		case strings.Contains(name, "tailscale"), strings.Contains(name, "wireguard"),
			strings.Contains(name, "zerotier"), strings.Contains(name, "openvpn"),
			strings.Contains(name, "easytier"), strings.Contains(name, "wintun"),
			strings.Contains(name, "headscale"), strings.Contains(name, "nebula"),
			strings.HasPrefix(name, "tun"), strings.HasPrefix(name, "wg"),
			strings.HasPrefix(name, "zt") && (addr.IsPrivate() || pairing.IsOverlayAddress(addr)),
			strings.HasPrefix(name, "utun") && (addr.IsPrivate() || pairing.IsOverlayAddress(addr)):
			return Overlay
		}
	}
	// CGNAT 100.64.0.0/10 on any non-bridge/container adapter (including Windows
	// tunnel/proprietary-virtual adapters) represents an overlay/VPN link.
	if pairing.IsOverlayAddress(addr) {
		return Overlay
	}
	return link
}

// Interfaces lists private IPv4 and IPv6 addresses on active, non-loopback interfaces.
func Interfaces() []Interface {
	return platformInterfaces()
}

// genericInterfaces enumerates addresses with the standard library and uses
// classify to determine the link type of each interface name.
func genericInterfaces(classify func(name string) Link) []Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var result []Interface
	for _, nic := range ifaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		link := classify(nic.Name)
		for _, address := range addrs {
			ipNet, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipNet.IP)
			addr = addr.Unmap()
			if !ok || !pairing.IsLocal(addr) || addr.IsLoopback() {
				continue
			}
			prefixLength, _ := ipNet.Mask.Size()
			prefix := netip.PrefixFrom(addr, prefixLength).Masked()
			if addr.Is6() && addr.IsLinkLocalUnicast() {
				addr = addr.WithZone(nic.Name)
			}
			result = append(result, Interface{Name: nic.Name, Addr: addr, Prefix: prefix, Link: classifyAddress(link, addr, nic.Name)})
		}
	}
	return result
}

// IsDirectLANPeer checks the current prefix of the physical interface the
// listener is bound to. A private address on a routed network isn't enough.
func IsDirectLANPeer(local, remote netip.Addr) bool {
	if local.IsLoopback() {
		return remote.IsLoopback()
	}
	return platformDirectLANPeer(local.Unmap(), remote.Unmap())
}

func (nic Interface) directlyConnects(local, peer netip.Addr) bool {
	return nic.Addr.WithZone("") == local.Unmap().WithZone("") && nic.Physical() &&
		nic.Prefix.Bits() > 0 && nic.Prefix.Contains(peer.Unmap().WithZone(""))
}

func (nic Interface) Physical() bool {
	return nic.Link == Wired || nic.Link == WiFi
}

func score(i Interface) int {
	s := 0
	switch i.Link {
	case Wired:
		s = 30
	case WiFi:
		s = 20
	case Unknown:
		s = 10
	case Overlay:
		s = 5
	case Virtual:
		s = 0
	}
	if i.Gateway && i.Link != Virtual && i.Link != Overlay {
		s += 15
	}
	if i.Addr.Is4() && i.Link != Virtual {
		s += 2
	}
	if i.Addr.Is6() && i.Addr.IsLinkLocalUnicast() {
		s -= 3
	}
	return s
}

// Ranked returns candidates ordered from most to least suitable for LAN peers.
func Ranked(candidates []Interface) []Interface {
	ranked := append([]Interface(nil), candidates...)
	sort.SliceStable(ranked, func(a, b int) bool { return score(ranked[a]) > score(ranked[b]) })
	return ranked
}

// Preferred picks the local private address peers are most likely to reach.
// The interface carrying the default route wins when it is a physical LAN
// adapter; otherwise (for example a VPN or proxy owns the default route) the
// best ranked physical interface is used. ok reports whether the choice is
// unambiguous enough to make without asking the user.
func Preferred(ctx context.Context) (choice Interface, ok bool) {
	var candidates []Interface
	for _, nic := range Interfaces() {
		if nic.Link != Virtual {
			candidates = append(candidates, nic)
		}
	}
	if len(candidates) == 0 {
		return Interface{}, false
	}
	if routed, found := defaultRouteAddr(ctx); found {
		for _, c := range candidates {
			if c.Addr == routed && c.Link != Overlay {
				return c, true
			}
		}
	}
	ranked := Ranked(candidates)
	if len(ranked) == 1 {
		return ranked[0], true
	}
	return ranked[0], score(ranked[0]) > score(ranked[1])
}

func defaultRouteAddr(ctx context.Context) (netip.Addr, bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// UDP connect only selects the outgoing interface; nothing is transmitted.
	for _, target := range []struct{ network, addr string }{
		{"udp4", "192.0.2.1:9"},
		{"udp6", "[2001:db8::1]:9"},
	} {
		probe, err := (&net.Dialer{}).DialContext(ctx, target.network, target.addr)
		if err != nil {
			continue
		}
		local := probe.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		_ = probe.Close()
		if local.IsValid() && !local.IsLoopback() {
			return local, true
		}
	}
	return netip.Addr{}, false
}

// LinkOf reports the link type of the interface that owns addr.
func LinkOf(addr netip.Addr) Link {
	for _, c := range Interfaces() {
		if c.Addr.WithZone("") == addr.Unmap().WithZone("") {
			return c.Link
		}
	}
	return Unknown
}

// PeerLink identifies tunnel paths and routed traffic before applying a
// direct-LAN quality preset.
func PeerLink(local, remote netip.Addr) Link {
	return peerLinkIn(Interfaces(), local, remote)
}

func peerLinkIn(ifaces []Interface, local, remote netip.Addr) Link {
	local = local.Unmap()
	remote = remote.Unmap()
	if local.IsLoopback() && remote.IsLoopback() {
		return Unknown
	}
	for _, nic := range ifaces {
		if nic.Addr.WithZone("") != local.WithZone("") {
			continue
		}
		if nic.Link == Overlay || pairing.IsOverlayAddress(remote) {
			return Overlay
		}
		if nic.directlyConnects(local, remote) || (nic.Link == Unknown && nic.Prefix.Bits() > 0 && nic.Prefix.Contains(remote.WithZone(""))) {
			return nic.Link
		}
		break
	}
	if pairing.IsOverlayAddress(local) || pairing.IsOverlayAddress(remote) {
		return Overlay
	}
	return Routed
}

// RouteLink reports the path used to reach a remote address.
func RouteLink(ctx context.Context, remote netip.AddrPort) Link {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	probe, err := (&net.Dialer{}).DialContext(ctx, "udp", remote.String())
	if err != nil {
		return Unknown
	}
	defer probe.Close()
	return PeerLink(probe.LocalAddr().(*net.UDPAddr).AddrPort().Addr(), remote.Addr())
}
