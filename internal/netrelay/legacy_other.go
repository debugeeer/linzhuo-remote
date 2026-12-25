//go:build !windows

package netrelay

func legacyBaseline(entry proxyEntry, _ string) (string, bool) {
	return entry.Before, false
}
