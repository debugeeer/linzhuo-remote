//go:build windows

package main

import (
	"log"
	"os"
	"path/filepath"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/update"
)

// The desktop app and unattended service can be updated independently.
// Only report the version of a running console instance, never its path.
func logConsoleComponents() {
	log.Printf("[service-agent] display drivers: %s", capture.DisplayDriverSummary())
	// Let the temporary service update helper finish before enumerating.
	time.Sleep(5 * time.Second)
	c, dwm := diag.ReadConsole(update.BuildVersion, update.BuildID)
	log.Printf("[service-agent] console desktop=%s image=%s pid=%d dwm=%t", c.State, c.ImageVersion, c.PID, dwm)
	// The installer may have updated a desktop that isn't running. Check
	// only standard local installations, never log profile names or paths.
	var versions []string
	paths := installedUserLinzhuoBinaries()
	if base := os.Getenv("ProgramFiles"); base != "" {
		paths = append(paths, filepath.Join(base, "Linzhuo", "Linzhuo.exe"))
	}
	for _, file := range paths {
		if v := diag.DesktopBinaryVersion(file); v != "" && v[0] >= '0' && v[0] <= '9' {
			versions = append(versions, v)
		}
	}
	log.Printf("[service-agent] installed desktop versions=%v", versions)
}
