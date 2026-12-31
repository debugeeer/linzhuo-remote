//go:build !windows && !darwin && !linux

package host

func detectForegroundAppInfo() foregroundAppRawInfo {
	return foregroundAppRawInfo{}
}

// detectForegroundApp is a safe no-op on unsupported platforms.
func detectForegroundApp() ForegroundGuardResult {
	return ForegroundGuardResult{}
}
