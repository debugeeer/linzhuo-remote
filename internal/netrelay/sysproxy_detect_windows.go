package netrelay

import (
	"net/netip"
	"strings"
)

// CurrentLANProxy only exposes an unambiguous HTTP endpoint. Never return
// raw WinINet data, disabled settings, credentials, or PAC URLs.
func CurrentLANProxy() netip.AddrPort {
	current, err := readInetSetting()
	if err != nil {
		return netip.AddrPort{}
	}
	return configuredLANProxy(current)
}

func configuredLANProxy(v inetSetting) netip.AddrPort {
	if v.Flags&inetManual == 0 || v.Flags&(inetPAC|inetAutoDetect) != 0 {
		return netip.AddrPort{}
	}
	server := strings.ToLower(strings.TrimSpace(v.Server))
	if strings.Contains(server, "=") {
		// HTTP and HTTPS must point at the same HTTP proxy. A SOCKS
		// mapping or partial list is not equivalent to a global proxy.
		left, right, ok := strings.Cut(strings.TrimSuffix(server, ";"), ";")
		left, right = strings.TrimSpace(left), strings.TrimSpace(right)
		if strings.HasPrefix(left, "https=") {
			left, right = right, left
		}
		http, hasHTTP := strings.CutPrefix(left, "http=")
		https, hasHTTPS := strings.CutPrefix(right, "https=")
		if !ok || !hasHTTP || !hasHTTPS || http != https {
			return netip.AddrPort{}
		}
		server = http
	}
	ep, err := netip.ParseAddrPort(strings.TrimPrefix(server, "http://"))
	if err != nil || !validLANProxy(ep) {
		return netip.AddrPort{}
	}
	return ep
}
