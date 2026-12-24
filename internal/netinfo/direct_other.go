//go:build !windows

package netinfo

import "net/netip"

func platformDirectLANPeer(local, remote netip.Addr) bool {
	for _, nic := range Interfaces() {
		if nic.directlyConnects(local, remote) {
			return true
		}
	}
	return false
}
