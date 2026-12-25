//go:build !windows

package netrelay

import (
	"lanremote/internal/discovery"
	"net/netip"
)

// Do not infer a system proxy from a single process's environment.
func CurrentLANProxy() netip.AddrPort                                     { return netip.AddrPort{} }
func connectedProxyHints([]discovery.Device, []Network) map[string]uint16 { return nil }
