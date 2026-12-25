package netrelay

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestRelayPassivePortHints(t *testing.T) {
	remote := netip.MustParseAddr("192.168.1.6")
	local := netip.MustParseAddr("192.168.1.4")
	allowed := map[netip.Addr]netip.Addr{remote: local}
	table := make([]byte, 4)
	appendRow := func(state byte, src, dst netip.Addr, port uint16) {
		row := make([]byte, 20)
		row[0] = state
		copy(row[4:], src.AsSlice())
		copy(row[12:], dst.AsSlice())
		binary.BigEndian.PutUint16(row[16:], port)
		table = append(table, row...)
		table[0]++
	}
	check := func(want uint16) {
		t.Helper()
		hints := proxyHintsFromTCP(table, allowed)
		if hints[remote.String()] != want || (want == 0 && len(hints) > 0) {
			t.Fatalf("invalid port selection %v", hints)
		}
	}
	for range 2 {
		appendRow(2, local, remote, 7890)
		appendRow(5, local, remote, 48731)
		appendRow(5, local, remote.Next(), 10809)
		appendRow(5, local.Next(), remote, 7890)
	}
	appendRow(5, local, remote, 10809)
	check(0)
	appendRow(5, local, remote, 10809)
	check(10809)
	if len(proxyHintsFromTCP(table[:len(table)-1], allowed)) > 0 {
		t.Fatal("accepted truncated table")
	}
	appendRow(5, local, remote, 7890)
	appendRow(5, local, remote, 10809)
	check(0)
}
