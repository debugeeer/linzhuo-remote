//go:build !linux && !windows && !darwin

package netrelay

import "lanremote/internal/netinfo"

func networkIdentity(n netinfo.Interface) string { return "" }
