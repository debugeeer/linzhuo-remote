//go:build darwin

package host

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const macCGSessionPath = "/System/Library/CoreServices/Menu Extras/User.menu/Contents/Resources/CGSession"

func systemActionsPlatformSupported() bool { return true }

func runMacCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("%s: %w (%s)", name, err, detail)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func platformLockWorkstation(serviceMode bool) error {
	// Prefer native login.framework SACLockScreenImmediate via disconnect_lock_darwin.go
	// when built with CGO on macOS; fall back cleanly on non-CGO builds or when unavailable.
	if lock, err := bindDisconnectLock(serviceMode); err == nil {
		if err := lock(); err == nil {
			return nil
		}
	}
	if _, err := os.Stat(macCGSessionPath); err == nil {
		if err := runMacCommand(macCGSessionPath, "-suspend"); err == nil {
			return nil
		}
	}
	return runMacCommand("/usr/bin/pmset", "displaysleepnow")
}

func platformReboot() error {
	if err := runMacCommand("/usr/bin/osascript", "-e", `tell application "System Events" to restart`); err == nil {
		return nil
	}
	return runMacCommand("/sbin/shutdown", "-r", "now")
}

func platformShutdown() error {
	if err := runMacCommand("/usr/bin/osascript", "-e", `tell application "System Events" to shut down`); err == nil {
		return nil
	}
	return runMacCommand("/sbin/shutdown", "-h", "now")
}
