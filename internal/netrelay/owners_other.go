//go:build !windows

package netrelay

// RunningProxyApps is unavailable outside Windows.
func RunningProxyApps() []string { return nil }
