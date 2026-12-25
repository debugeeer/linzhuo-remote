package netrelay

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/netinfo"
)

var getIPNetEntry2 = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetIpNetEntry2")

// MIB_IPNET_ROW2 from netioapi.h. SOCKADDR_INET occupies 28 bytes even for
// an IPv4 address. Only read cached entries, never resolve or probe a router.
type wireNeighborRow struct {
	Address          windows.RawSockaddrInet4
	_                [12]byte
	Index            uint32
	LUID             uint64
	Physical         [32]byte
	Length           uint32
	State            uint32
	Flags            byte
	_                [3]byte
	ReachabilityTime uint32
}

func networkIdentity(n netinfo.Interface) string {
	if n.IfIndex == 0 || !n.IPv4Gateway.Is4() || !n.IPv4Gateway.IsGlobalUnicast() ||
		!n.Prefix.Contains(n.IPv4Gateway) || getIPNetEntry2.Find() != nil {
		return ""
	}
	row := wireNeighborRow{
		Address: windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: n.IPv4Gateway.As4()},
		Index:   n.IfIndex,
	}
	if rc, _, _ := getIPNetEntry2.Call(uintptr(unsafe.Pointer(&row))); rc != 0 {
		return ""
	}
	return wireRouterID(n, row)
}

func wireRouterID(n netinfo.Interface, row wireNeighborRow) string {
	// NL_NEIGHBOR_STATE 2..6 have a link address (probe through permanent).
	// An unavailable or incomplete entry is never a basis for sharing.
	if n.IfIndex == 0 || !n.IPv4Gateway.Is4() || row.Index != n.IfIndex || row.Address.Family != windows.AF_INET || row.Address.Addr != n.IPv4Gateway.As4() ||
		row.Length != 6 || row.State < 2 || row.State > 6 || row.Flags&2 != 0 ||
		row.Physical[0]&1 != 0 || [6]byte(row.Physical[:6]) == [6]byte{} {
		return ""
	}
	return n.NetworkID + "/" + n.IPv4Gateway.String() + "/" + net.HardwareAddr(row.Physical[:6]).String()
}
