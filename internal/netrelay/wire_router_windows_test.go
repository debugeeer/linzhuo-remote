package netrelay

import (
	"net/netip"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/netinfo"
)

func TestWireRouterID(t *testing.T) {
	n := netinfo.Interface{IfIndex: 3, IPv4Gateway: netip.MustParseAddr("192.168.0.1")}
	row := wireNeighborRow{
		Index:   n.IfIndex,
		Address: windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: n.IPv4Gateway.As4()},
		Length:  6, State: 5, Physical: [32]byte{2, 3, 4, 5, 6, 7},
	}
	if unsafe.Sizeof(row) != 88 || unsafe.Offsetof(row.Physical) != 40 || unsafe.Offsetof(row.Flags) != 80 {
		t.Fatal("unexpected MIB_IPNET_ROW2 layout")
	}
	id := wireRouterID(n, row)
	if id == "" {
		t.Fatal("missing router fallback")
	}
	row.Physical[5]++
	if wireRouterID(n, row) == id {
		t.Fatal("MAC change did not revoke old identity")
	}
	n.NetworkID = "profile"
	withProfile := wireRouterID(n, row)
	if withProfile == "" || withProfile == id {
		t.Fatal("missing profile identity")
	}
	n.NetworkID = "other"
	if wireRouterID(n, row) == withProfile {
		t.Fatal("profile change did not revoke old identity")
	}
	for _, mutate := range []func(*wireNeighborRow){
		func(r *wireNeighborRow) { r.Index++ },
		func(r *wireNeighborRow) { r.Address.Addr[3]++ },
		func(r *wireNeighborRow) { r.Length = 0 },
		func(r *wireNeighborRow) { r.State = 1 },
		func(r *wireNeighborRow) { r.Flags = 2 },
		func(r *wireNeighborRow) { r.Physical = [32]byte{} },
		func(r *wireNeighborRow) { r.Physical[0] = 255 },
	} {
		bad := row
		mutate(&bad)
		if wireRouterID(n, bad) != "" {
			t.Errorf("accepted invalid row %+v", bad)
		}
	}
}
