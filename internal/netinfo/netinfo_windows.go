package netinfo

import (
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/pairing"
)

const (
	ifTypeEthernet         = 6
	ifTypeIEEE80211        = 71
	ifTypePropVirtual      = 53
	ifTypeTunnel           = 131
	ifOperStatusUp         = 1
	gaaFlagIncludeGateways = 0x0080
	gaaFlagSkipAnycast     = 0x0002
	gaaFlagSkipMulticast   = 0x0004
	gaaFlagSkipDNSServer   = 0x0008
)

func platformInterfaces() []Interface {
	var result []Interface
	for _, n := range windowsInterfaces() {
		result = append(result, n.Interface)
	}
	return result
}

type windowsInterface struct {
	Interface
	index uint32
	luid  uint64
}

func windowsInterfaces() []windowsInterface {
	var result []windowsInterface
	size := uint32(16 << 10)
	var buffer []byte
	for range 3 {
		buffer = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			gaaFlagIncludeGateways|gaaFlagSkipAnycast|gaaFlagSkipMulticast|gaaFlagSkipDNSServer,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			for _, nic := range genericInterfaces(func(name string) Link {
				if looksVirtual(name) {
					return Virtual
				}
				return Unknown
			}) {
				result = append(result, windowsInterface{Interface: nic})
			}
			return result
		}
		buffer = nil
	}
	if buffer == nil {
		return nil
	}
	for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
		if adapter.OperStatus != ifOperStatusUp {
			continue
		}
		friendly := windows.UTF16PtrToString(adapter.FriendlyName)
		description := windows.UTF16PtrToString(adapter.Description)
		if adapter.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		row := windows.MibIfRow2{InterfaceLuid: adapter.Luid}
		if adapter.Luid != 0 && (adapter.IfType == ifTypeEthernet || adapter.IfType == ifTypeIEEE80211) {
			if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) != nil {
				row = windows.MibIfRow2{}
			}
		}
		gateway := adapter.FirstGatewayAddress != nil
		var gateway4 netip.Addr
		for g := adapter.FirstGatewayAddress; g != nil; g = g.Next {
			if g.Address.Sockaddr == nil {
				continue
			}
			sa, err := g.Address.Sockaddr.Sockaddr()
			if ip, ok := sa.(*syscall.SockaddrInet4); err == nil && ok {
				gateway4 = netip.AddrFrom4(ip.Addr)
				if gateway4.IsGlobalUnicast() {
					break
				}
			}
		}
		networkID := ""
		if adapter.NetworkGuid != (windows.GUID{}) {
			networkID = adapter.NetworkGuid.String()
		}
		for unicast := adapter.FirstUnicastAddress; unicast != nil; unicast = unicast.Next {
			if unicast.DadState != windows.IpDadStatePreferred {
				continue
			}
			sockaddr, err := unicast.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			var addr netip.Addr
			switch ip := sockaddr.(type) {
			case *syscall.SockaddrInet4:
				addr = netip.AddrFrom4(ip.Addr)
			case *syscall.SockaddrInet6:
				addr = netip.AddrFrom16(ip.Addr).Unmap()
				if addr.Is6() && addr.IsLinkLocalUnicast() {
					zone := friendly
					if zone == "" || (adapter.IfIndex != 0 && adapter.Ipv6IfIndex != adapter.IfIndex) {
						zone = strconv.FormatUint(uint64(adapter.Ipv6IfIndex), 10)
					}
					addr = addr.WithZone(zone)
				}
			default:
				continue
			}
			if !pairing.IsLocal(addr) || addr.IsLoopback() {
				continue
			}
			prefix := netip.PrefixFrom(addr.WithZone(""), int(unicast.OnLinkPrefixLength)).Masked()
			index := adapter.IfIndex
			if addr.Is6() {
				index = adapter.Ipv6IfIndex
			}
			link := windowsLink(adapter.IfType, adapter.Luid, index, &row, addr, friendly, description)
			nic := Interface{Name: friendly, Addr: addr, Prefix: prefix, Link: link, Gateway: gateway,
				NetworkID: networkID, IfIndex: index, IPv4Gateway: gateway4}
			result = append(result, windowsInterface{Interface: nic, index: index, luid: adapter.Luid})
		}
	}
	return result
}

// A user may rename the connection. Only a verified physical medium can
// override an incidental hint in the alias, never in the driver description.
func windowsLink(kind uint32, luid uint64, index uint32, row *windows.MibIfRow2, addr netip.Addr, alias, description string) Link {
	const (
		hardware    = 1 << 0
		connector   = 1 << 2
		wirelessLAN = 1
		native80211 = 9
		ethernet    = 14
	)
	desc := strings.ToLower(description)
	aliasLower := strings.ToLower(alias)
	if kind == ifTypePropVirtual || kind == ifTypeTunnel || looksVirtual(desc) || looksLocalVirtual(aliasLower) ||
		strings.Contains(desc, "proxy") || strings.Contains(desc, "虚拟") || strings.Contains(desc, "桥") ||
		strings.Contains(aliasLower, "proxy") || strings.Contains(aliasLower, "虚拟") || strings.Contains(aliasLower, "桥") ||
		classifyAddress(Unknown, addr, alias) == Overlay {
		return classifyAddress(Virtual, addr, alias, description)
	}
	if kind != ifTypeIEEE80211 && kind != ifTypeEthernet || index == 0 || luid == 0 || desc == "" ||
		row.InterfaceLuid != luid || row.InterfaceIndex != index || row.Type != kind || row.OperStatus != ifOperStatusUp {
		return classifyAddress(Unknown, addr, alias, description)
	}
	// MIB_IF_ROW2 flags other than HardwareInterface and ConnectorPresent
	// indicate a filter, endpoint, unauthenticated or unavailable connection.
	if row.InterfaceAndOperStatusFlags&^connector != hardware {
		return classifyAddress(Virtual, addr, alias, description)
	}
	link := Wired
	confirmed := row.PhysicalMediumType == ethernet
	if kind == ifTypeIEEE80211 {
		link = WiFi
		confirmed = row.PhysicalMediumType == native80211 || row.PhysicalMediumType == wirelessLAN
	}
	if !confirmed && (looksVirtual(alias) || row.PhysicalMediumType != 0) {
		return classifyAddress(Virtual, addr, alias, description)
	}
	return classifyAddress(link, addr, description)
}
