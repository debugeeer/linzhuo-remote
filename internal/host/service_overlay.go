package host

import (
	"net/netip"
	"slices"
	"time"

	"lanremote/internal/discovery"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

// The Windows service owns the LAN discovery port. Its account need not have
// access to the interactive user's local Tailscale client.
type serviceOverlay struct {
	search  *discovery.Service
	policy  DesktopNetworkSettings
	lastTry time.Time
}

func (o *serviceOverlay) stop() {
	if o.search != nil {
		_ = o.search.Close()
	}
	*o = serviceOverlay{}
}

func overlayPolicy(settings *DesktopNetworkSettings) (DesktopNetworkSettings, bool) {
	if settings == nil || settings.Scope == pairing.ScopeLAN {
		return DesktopNetworkSettings{}, false
	}
	policy, err := validateDesktopNetwork(*settings)
	return policy, err == nil
}

func (d *Desktop) serviceOverlayDevices(settings *DesktopNetworkSettings) []discovery.Device {
	policy, enabled := overlayPolicy(settings)
	d.mu.Lock()
	defer d.mu.Unlock()
	o := &d.serviceOverlay
	if !enabled || d.ctx.Err() != nil || d.serviceMode || d.network.Scope == pairing.ScopeLAN {
		o.stop()
		return nil
	}
	if policy.Scope != o.policy.Scope || !slices.Equal(policy.CIDRs, o.policy.CIDRs) {
		o.stop()
		o.policy = policy
	}
	if o.search == nil && time.Since(o.lastTry) >= 5*time.Second {
		o.lastTry = time.Now()
		local := slices.Clone(d.network.CIDRs)
		o.search, _ = discovery.ListenTailscale(d.ctx, func(ip netip.Addr) bool {
			return pairing.IsOverlayAddress(ip) && pairing.IsAllowedPeer(ip, policy.CIDRs) && pairing.IsAllowedPeer(ip, local)
		})
	}
	if o.search == nil {
		return nil
	}
	return o.search.Devices()
}

// The snapshotted service has already selected its best route, including any
// directly connected LAN route. A second reply must never replace that route.
func mergeServiceDevices(primary, overlay []discovery.Device) []discovery.Device {
	if len(overlay) == 0 {
		return primary
	}
	merged := slices.Clone(primary)
	seen := make(map[string]bool, len(primary)+len(overlay))
	for _, device := range primary {
		seen[device.ID] = true
	}
	for _, device := range overlay {
		if device.ID != "" && !seen[device.ID] {
			merged = append(merged, device)
			seen[device.ID] = true
		}
	}
	return merged
}

func overlayNotice(settings *DesktopNetworkSettings, devices []discovery.Device) string {
	if _, enabled := overlayPolicy(settings); !enabled {
		return ""
	}
	checked, online := discovery.TailscaleDiscoveryStatus()
	if !checked {
		return ""
	}
	if !online {
		return "未读取到在线的 Tailscale 节点，请检查客户端登录状态和设备列表。"
	}
	for _, peer := range devices {
		if peer.Link == string(netinfo.Overlay) {
			return "已通过 Tailscale 查找组网设备。首次无人值守连接仍需机主配对。"
		}
	}
	return "正在通过 Tailscale 查找设备。若一直找不到，请检查双方的网络范围、组网访问策略和防火墙。"
}
