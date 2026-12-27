package discovery

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

var tailscaleCache struct {
	mu      sync.Mutex
	checked time.Time
	peers   []netip.Addr
}

// TailscalePeerIPs returns online IPv4 overlay peers from a local Tailscale
// client when a 100.64.0.0/10 overlay interface is active. Results are cached
// for 15 seconds and return nil immediately if Tailscale is not active.
func TailscalePeerIPs(ctx context.Context) []netip.Addr {
	if !hasCGNATOverlayInterface() {
		tailscaleCache.mu.Lock()
		tailscaleCache.checked = time.Time{}
		tailscaleCache.peers = nil
		tailscaleCache.mu.Unlock()
		return nil
	}
	now := time.Now()
	tailscaleCache.mu.Lock()
	if !tailscaleCache.checked.IsZero() && now.Sub(tailscaleCache.checked) < 15*time.Second {
		cached := append([]netip.Addr(nil), tailscaleCache.peers...)
		tailscaleCache.mu.Unlock()
		return cached
	}
	tailscaleCache.mu.Unlock()

	peers := queryTailscalePeers(ctx)
	if ctx.Err() != nil {
		return nil
	}
	tailscaleCache.mu.Lock()
	tailscaleCache.checked = time.Now()
	tailscaleCache.peers = peers
	cached := append([]netip.Addr(nil), peers...)
	tailscaleCache.mu.Unlock()
	return cached
}

// TailscaleDiscoveryStatus reports only whether discovery has recently read
// the local client and found online peers. Never expose the tailnet directory.
func TailscaleDiscoveryStatus() (checked, online bool) {
	tailscaleCache.mu.Lock()
	defer tailscaleCache.mu.Unlock()
	return time.Since(tailscaleCache.checked) < 20*time.Second, len(tailscaleCache.peers) > 0
}

func hasCGNATOverlayInterface() bool {
	for _, nic := range netinfo.Interfaces() {
		if nic.Link == netinfo.Overlay && pairing.IsOverlayAddress(nic.Addr) {
			return true
		}
	}
	return false
}

func findTailscaleBinary() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			`C:\Program Files\Tailscale\tailscale.exe`,
			`C:\Program Files (x86)\Tailscale\tailscale.exe`,
		}
	case "darwin":
		candidates = []string{
			"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
			"/opt/homebrew/bin/tailscale",
			"/usr/local/bin/tailscale",
		}
	default:
		candidates = []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale"}
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func queryTailscalePeers(ctx context.Context) []netip.Addr {
	binary := findTailscaleBinary()
	if binary == "" {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binary, "status", "--json")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	return parseTailscaleStatusJSON(out)
}

func parseTailscaleStatusJSON(data []byte) []netip.Addr {
	var status struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Self"`
		Peer map[string]struct {
			Online       bool     `json:"Online"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Peer"`
	}
	if json.Unmarshal(data, &status) != nil {
		return nil
	}
	if status.BackendState != "" && status.BackendState != "Running" {
		return nil
	}
	self := make(map[netip.Addr]bool, len(status.Self.TailscaleIPs))
	for _, raw := range status.Self.TailscaleIPs {
		if ip, err := netip.ParseAddr(raw); err == nil {
			self[ip.Unmap()] = true
		}
	}
	seen := make(map[netip.Addr]bool)
	var peers []netip.Addr
	for _, peer := range status.Peer {
		if !peer.Online {
			continue
		}
		for _, raw := range peer.TailscaleIPs {
			ip, err := netip.ParseAddr(raw)
			if err != nil {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || !pairing.IsOverlayAddress(ip) || self[ip] || seen[ip] {
				continue
			}
			seen[ip] = true
			peers = append(peers, ip)
		}
	}
	return peers
}
