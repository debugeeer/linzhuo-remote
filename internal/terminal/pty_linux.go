//go:build linux

package terminal

import (
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

func preparePTS(ptmxFD int) (string, error) {
	if err := unix.IoctlSetPointerInt(ptmxFD, unix.TIOCSPTLCK, 0); err != nil {
		return "", fmt.Errorf("TIOCSPTLCK: %w", err)
	}
	n, err := unix.IoctlGetInt(ptmxFD, unix.TIOCGPTN)
	if err != nil {
		return "", fmt.Errorf("TIOCGPTN: %w", err)
	}
	return fmt.Sprintf("/dev/pts/%d", n), nil
}

func defaultUnixShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if path, err := exec.LookPath(sh); err == nil {
			return path
		}
	}
	for _, candidate := range []string{"/bin/bash", "/usr/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/bin/sh"
}
