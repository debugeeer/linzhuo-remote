//go:build !windows && !darwin

package host

// detectForegroundApp is a safe no-op on unsupported platforms.
func detectForegroundApp() ForegroundGuardResult {
	return ForegroundGuardResult{}
}
