//go:build !windows && !darwin

package capture

func canCaptureAtNativeSize(Config) bool { return false }
func canCaptureAtNativeSizeForOutput(Config, DXGIOutputInfo, bool) bool {
	return false
}
func acquireDisplayAwake() func() { return func() {} }

// WakeDisplay is a no-op on non-Windows hosts.
func WakeDisplay() {}

// NudgeDesktopFrame is a no-op on non-Windows hosts.
func NudgeDesktopFrame() {}

// FindRDPSessionToReclaim is a no-op on non-Windows hosts.
func FindRDPSessionToReclaim() (uint32, string, string) { return 0, "", "" }

// ReclaimSessionToConsole is a no-op on non-Windows hosts.
func ReclaimSessionToConsole(uint32) error { return nil }

// DesktopDiagnostics returns basic display diagnostics on non-Windows hosts.
func DesktopDiagnostics() DesktopDiag {
	w, h, gpu := PrimaryDisplayInfo()
	var adapters []string
	if gpu != "" {
		adapters = []string{gpu}
	}
	return DesktopDiag{Width: w, Height: h, Adapters: adapters}
}
