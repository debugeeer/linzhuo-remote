//go:build !windows

package host

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func overrideWindowsServiceHubTrustDirs(func() (string, error), func() string) (restore func(), supported bool) {
	return func() {}, false
}

func platformHubTrustPaths(_ bool) (writePath string, cleanupPaths []string, err error) {
	dir, dirErr := os.UserConfigDir()
	if dirErr != nil || strings.TrimSpace(dir) == "" {
		return "", nil, errors.New("无法定位当前用户的配置目录")
	}
	p := filepath.Join(strings.TrimSpace(dir), "Linzhuo", hubTrustFileName)
	return p, []string{p}, nil
}

// WakeConsoleDesktopForHubSetup is a no-op on non-Windows platforms where the
// desktop application hosts the listener directly and handles OnBringToFront.
func WakeConsoleDesktopForHubSetup() error {
	return nil
}
