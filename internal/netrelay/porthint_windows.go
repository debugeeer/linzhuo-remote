package netrelay

import (
	"encoding/binary"
	"golang.org/x/sys/windows"
	"lanremote/internal/discovery"
	"net/netip"
	"unsafe"
)

var getTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetTcpTable")

// Offer a hint only for hosts already visible through ordinary LAN
// discovery. Do not probe other ports, inspect traffic, or request PIDs.
func connectedProxyHints(devices []discovery.Device, nets []Network) map[string]uint16 {
	if len(devices) == 0 || getTCPTable.Find() != nil {
		return nil
	}
	allowed := make(map[netip.Addr]netip.Addr)
	for _, dev := range devices {
		ep, err := netip.ParseAddrPort(dev.Address)
		if err != nil {
			continue
		}
		if n, ok := directNetwork(ep.Addr(), nets); ok {
			local, err := netip.ParseAddr(n.Address)
			if err == nil {
				allowed[ep.Addr()] = local
			}
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	size := uint32(32 << 10)
	for range 3 {
		buf := make([]byte, size)
		rc, _, _ := getTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
		if rc == 0 && size <= uint32(len(buf)) {
			return proxyHintsFromTCP(buf[:size], allowed)
		}
		if rc != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size <= uint32(len(buf)) || size > 2<<20 {
			return nil
		}
	}
	return nil
}

func proxyHintsFromTCP(table []byte, allowed map[netip.Addr]netip.Addr) map[string]uint16 {
	// MIB_TCPTABLE holds a DWORD count followed by MIB_TCPROW entries.
	const rowSize = 20
	if len(table) < 4 {
		return nil
	}
	count := binary.LittleEndian.Uint32(table)
	table = table[4:]
	if count > uint32(len(table)/rowSize) {
		return nil
	}
	ports := make(map[netip.Addr]uint16)
	hints := make(map[string]uint16)
	for range count {
		row := table[:rowSize]
		table = table[rowSize:]
		if binary.LittleEndian.Uint32(row) != 5 {
			continue
		} // MIB_TCP_STATE_ESTAB
		port := binary.BigEndian.Uint16(row[16:])
		switch port {
		case 7890, 10809, 8080, 3128:
		default:
			continue
		}
		remote := netip.AddrFrom4([4]byte(row[12:16]))
		if allowed[remote] != netip.AddrFrom4([4]byte(row[4:8])) {
			continue
		}
		// Require repeated use of one common port. Multiple candidates are
		// ambiguous, and none should override the user's choice.
		if prev, seen := ports[remote]; !seen {
			ports[remote] = port
		} else if prev == port {
			hints[remote.String()] = port
		} else {
			delete(hints, remote.String())
			ports[remote] = 0
		}
	}
	return hints
}
