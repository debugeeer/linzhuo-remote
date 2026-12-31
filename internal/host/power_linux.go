//go:build linux

package host

import (
	"fmt"
	"os/exec"
	"strings"
)

func systemActionsPlatformSupported() bool { return true }

func runLinuxCommand(name string, args ...string) error {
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
	// Prefer systemd-logind D-Bus lock via disconnect_lock_linux.go first.
	if lock, err := bindDisconnectLock(serviceMode); err == nil {
		if err := lock(); err == nil {
			return nil
		}
	}
	if err := runLinuxCommand("loginctl", "lock-session"); err == nil {
		return nil
	}
	return runLinuxCommand("xdg-screensaver", "lock")
}

func platformReboot() error {
	if err := runLinuxCommand("systemctl", "reboot"); err == nil {
		return nil
	}
	return runLinuxCommand("loginctl", "reboot")
}

func platformShutdown() error {
	if err := runLinuxCommand("systemctl", "poweroff"); err == nil {
		return nil
	}
	return runLinuxCommand("loginctl", "poweroff")
}
