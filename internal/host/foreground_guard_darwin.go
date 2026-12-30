//go:build darwin

package host

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// detectForegroundApp queries macOS NSWorkspace.sharedWorkspace.frontmostApplication
// via JXA osascript (which does not trigger System Events Automation prompts)
// and returns ONLY the sanitized ForegroundGuardResult.
func detectForegroundApp() ForegroundGuardResult {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	const script = `ObjC.import("AppKit"); var a = $.NSWorkspace.sharedWorkspace.frontmostApplication; a ? (ObjC.unwrap(a.bundleIdentifier) || "") + "\n" + (ObjC.unwrap(a.localizedName) || "") : ""`
	out, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Output()
	if err != nil {
		return ForegroundGuardResult{}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var bundleID, appName string
	if len(lines) >= 1 {
		bundleID = strings.TrimSpace(lines[0])
	}
	if len(lines) >= 2 {
		appName = strings.TrimSpace(lines[1])
	}
	return ClassifyForegroundApp(appName, "", bundleID)
}
