//go:build !windows

package capture

// EnumerateDXGIAdapters is a no-op stub on non-Windows hosts.
func EnumerateDXGIAdapters() []DXGIAdapterInfo { return nil }

// EnumerateDXGIOutputs is a no-op stub on non-Windows hosts.
func EnumerateDXGIOutputs() []DXGIOutputInfo { return nil }

func resolveDXGITarget(string) (DXGIOutputInfo, bool) { return DXGIOutputInfo{}, false }

func noMonitorChild(string) bool { return false }
