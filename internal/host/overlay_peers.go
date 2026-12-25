package host

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"slices"

	"lanremote/internal/discovery"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

const maxOverlayPeers = 32

func loadOverlayPeers() []netip.Addr {
	path, err := desktopPreferencePath("overlay-peers.json")
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	seen := make(map[netip.Addr]bool, len(list))
	peers := make([]netip.Addr, 0, len(list))
	for _, item := range list {
		ip, err := netip.ParseAddr(item)
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if !ip.Is4() || ip.IsLoopback() || !pairing.IsLocal(ip) || seen[ip] {
			continue
		}
		seen[ip] = true
		peers = append(peers, ip)
		if len(peers) >= maxOverlayPeers {
			break
		}
	}
	return peers
}

func saveOverlayPeers(peers []netip.Addr) {
	list := make([]string, 0, len(peers))
	for _, ip := range peers {
		list = append(list, ip.String())
	}
	data, err := json.Marshal(list)
	if err != nil {
		return
	}
	_ = saveDesktopPreference("overlay-peers.json", string(data)+"\n")
}

func isOnAnyPhysicalLAN(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, nic := range netinfo.Interfaces() {
		if nic.Physical() && nic.Prefix.Bits() > 0 && nic.Prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func (d *Desktop) rememberOverlayPeer(ip netip.Addr) {
	ip = ip.Unmap()
	if !ip.Is4() || ip.IsLoopback() || !pairing.IsLocal(ip) || isOnAnyPhysicalLAN(ip) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if slices.Contains(d.overlayPeers, ip) {
		return
	}
	d.overlayPeers = append([]netip.Addr{ip}, d.overlayPeers...)
	if len(d.overlayPeers) > maxOverlayPeers {
		d.overlayPeers = d.overlayPeers[:maxOverlayPeers]
	}
	saveOverlayPeers(d.overlayPeers)
}

func (d *Desktop) discoveryProbeTargets(ctx context.Context, scope pairing.NetworkScope) func() []netip.Addr {
	if scope == pairing.ScopeLAN {
		return nil
	}
	return func() []netip.Addr {
		// stopPassive closes the shared discovery listener under d.mu.
		// Do not block its shutdown waiting for the same lock.
		if !d.mu.TryLock() {
			return nil
		}
		saved := slices.Clone(d.overlayPeers)
		d.mu.Unlock()
		ts := discovery.TailscalePeerIPs(ctx)
		if len(saved) == 0 {
			return ts
		}
		if len(ts) == 0 {
			return saved
		}
		merged := make([]netip.Addr, 0, len(saved)+len(ts))
		seen := make(map[netip.Addr]bool, len(saved)+len(ts))
		for _, ip := range saved {
			if !seen[ip] {
				seen[ip] = true
				merged = append(merged, ip)
			}
		}
		for _, ip := range ts {
			if !seen[ip] {
				seen[ip] = true
				merged = append(merged, ip)
			}
		}
		return merged
	}
}
