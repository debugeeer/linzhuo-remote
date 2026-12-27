package netrelay

import (
	"crypto/sha256"
	"fmt"
	"net/netip"

	"lanremote/internal/netinfo"
)

type Network struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Address string       `json:"address"`
	Prefix  netip.Prefix `json:"-"`
}

// Never use the subnet alone as consent. A move to another private Wi-Fi
// often retains the exact same subnet, local IP and physical interface.
func Networks() []Network {
	nets, _ := DesktopNetworks()
	return nets
}

func DesktopNetworks() ([]Network, string) {
	result := []Network{}
	reason := "未找到有线或 Wi-Fi 的局域网 IPv4 地址。虚拟网卡和跨网段地址不能用作出口。"
	for _, nic := range netinfo.Interfaces() {
		if !nic.Physical() || !nic.Addr.Is4() || !nic.Addr.IsPrivate() || nic.Prefix.Bits() <= 0 || nic.Prefix.Bits() > 30 {
			continue
		}
		identity := networkIdentity(nic)
		if identity == "" {
			reason = "已连接局域网，但暂时无法确认默认网关身份。请检查路由器连接，稍后再试。"
			continue
		}
		key := fmt.Sprintf("%s\x00%s\x00%s", nic.Name, nic.Prefix.Masked(), identity)
		result = append(result, Network{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Name: nic.Name, Address: nic.Addr.String(), Prefix: nic.Prefix.Masked()})
	}
	if len(result) == 0 {
		return result, reason
	}
	return result, ""
}
func (n Network) Allows(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.Is4() || !ip.IsPrivate() || !n.Prefix.IsValid() || !n.Prefix.Contains(ip) || ip.String() == n.Address || ip == n.Prefix.Addr() {
		return false
	}
	// Also exclude the directed broadcast.
	return n.Prefix.Contains(ip.Next())
}
func FindNetwork(networks []Network, id string) (Network, bool) {
	for _, n := range networks {
		if n.ID == id && id != "" {
			return n, true
		}
	}
	return Network{}, false
}
