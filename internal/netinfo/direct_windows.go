package netinfo

import (
	"net/netip"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/pairing"
)

var getBestRoute2 = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestRoute2")

func platformDirectLANPeer(local, remote netip.Addr) bool {
	return windowsDirectPeer(windowsInterfaces(), local, remote, windowsOnLink)
}

func windowsDirectPeer(ifaces []windowsInterface, local, remote netip.Addr, onLink func(windowsInterface, netip.Addr) bool) bool {
	if !pairing.IsLocal(remote) || remote.IsLoopback() || pairing.IsOverlayAddress(remote) ||
		local.WithZone("") == remote.WithZone("") {
		return false
	}
	// Search all addresses, not the default route or first IP on the NIC.
	// A duplicate bound address on another adapter is ambiguous.
	var n *windowsInterface
	for i := range ifaces {
		if ifaces[i].Addr.WithZone("") == local.WithZone("") {
			if n != nil {
				return false
			}
			n = &ifaces[i]
		}
	}
	if n == nil || !n.directlyConnects(local, remote) || n.index == 0 || n.luid == 0 {
		return false
	}
	for _, zone := range []string{local.Zone(), remote.Zone()} {
		if zone != "" && zone != n.Name && zone != strconv.FormatUint(uint64(n.index), 10) {
			return false
		}
	}
	return onLink(*n, remote)
}

func windowsOnLink(n windowsInterface, peer netip.Addr) bool {
	// First check the unconstrained route. Asking only for a route through
	// this NIC would miss a more specific route installed by a TUN adapter.
	var sa windows.Sockaddr
	var dst windows.RawSockaddrInet
	if peer.Is4() {
		sa = &windows.SockaddrInet4{Addr: peer.As4()}
		*(*windows.RawSockaddrInet4)(unsafe.Pointer(&dst)) = windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: peer.As4()}
	} else {
		var scope uint32
		if peer.IsLinkLocalUnicast() {
			scope = n.index
		}
		sa = &windows.SockaddrInet6{Addr: peer.As16(), ZoneId: scope}
		*(*windows.RawSockaddrInet6)(unsafe.Pointer(&dst)) = windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: peer.As16(), Scope_id: scope}
	}
	var index uint32
	if windows.GetBestInterfaceEx(sa, &index) != nil || index != n.index || getBestRoute2.Find() != nil {
		return false
	}
	// GetBestInterfaceEx alone does not distinguish a gateway on the same NIC.
	var route windows.MibIpForwardRow2
	var src windows.RawSockaddrInet
	status, _, _ := getBestRoute2.Call(0, uintptr(index), 0, uintptr(unsafe.Pointer(&dst)), 0,
		uintptr(unsafe.Pointer(&route)), uintptr(unsafe.Pointer(&src)))
	return status == 0 && matchesOnLink(n, dst.Family, route)
}

func matchesOnLink(n windowsInterface, family uint16, route windows.MibIpForwardRow2) bool {
	return route.InterfaceIndex == n.index && route.InterfaceLuid == n.luid && route.Loopback == 0 &&
		route.DestinationPrefix.Prefix.Family == family && int(route.DestinationPrefix.PrefixLength) >= n.Prefix.Bits() &&
		route.NextHop.Family == family && route.NextHop.Data == [6]uint32{}
}
