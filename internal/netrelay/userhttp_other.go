//go:build !windows

package netrelay

func userHTTPAvailable() bool { return false }
