package netrelay

import (
	"encoding/json"
	"net/netip"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// legacyBaseline proposes the value to restore only after the user explicitly
// takes over this endpoint. It never edits the original rollback snapshot.
func legacyBaseline(entry proxyEntry, address string) (string, bool) {
	target, err := netip.ParseAddrPort(address)
	if err != nil || !validLANProxy(target) || target.String() != address {
		return entry.Before, false
	}
	switch entry.Key {
	case "wininet":
		var current inetSetting
		if json.Unmarshal([]byte(entry.Before), &current) != nil ||
			current.Flags&^(inetDirect|inetManual) != 0 || configuredLANProxy(current) != target {
			return entry.Before, false
		}
		// Disabled PAC text and user exceptions are independent of the
		// manual server and must survive a takeover.
		current.Flags = inetDirect
		current.Server = ""
		return proxyJSON(current), true
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
		var current proxyEnvValue
		if json.Unmarshal([]byte(entry.Before), &current) != nil ||
			(current.Kind != registry.SZ && current.Kind != registry.EXPAND_SZ) {
			return entry.Before, false
		}
		// Only a literal HTTP proxy. Do not resolve variables or discard
		// credentials, protocol-specific settings, paths or query strings.
		raw := strings.TrimSpace(current.Value)
		if raw == address || strings.EqualFold(raw, "http://"+address) || strings.EqualFold(raw, "http://"+address+"/") {
			return "", true
		}
	}
	return entry.Before, false
}
