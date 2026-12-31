//go:build linux

package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	xpropActiveWinRe = regexp.MustCompile(`0x[0-9a-fA-F]+`)
	xpropPIDRe       = regexp.MustCompile(`=\s*(\d+)`)
	xpropQuotedRe    = regexp.MustCompile(`"([^"]*)"`)
)

// detectForegroundAppInfo inspects the active foreground window on Linux X11
// via xprop + /proc/<pid> with a bounded timeout. On Wayland or headless setups
// where xprop is unavailable, it fails open safely with an empty snapshot.
func detectForegroundAppInfo() foregroundAppRawInfo {
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return foregroundAppRawInfo{}
	}
	xpropPath, err := exec.LookPath("xprop")
	if err != nil {
		return foregroundAppRawInfo{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	rootOut, err := exec.CommandContext(ctx, xpropPath, "-root", "_NET_ACTIVE_WINDOW").Output()
	if err != nil {
		return foregroundAppRawInfo{}
	}
	winID := xpropActiveWinRe.FindString(string(rootOut))
	if winID == "" || winID == "0x0" {
		return foregroundAppRawInfo{}
	}

	winOut, err := exec.CommandContext(ctx, xpropPath, "-id", winID, "_NET_WM_PID", "_NET_WM_NAME", "WM_NAME", "WM_CLASS").Output()
	if err != nil {
		return foregroundAppRawInfo{}
	}
	return parseLinuxXpropForeground(string(winOut), readLinuxProcExe)
}

func readLinuxProcExe(pid int) string {
	if pid <= 0 {
		return ""
	}
	if link, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe")); err == nil && strings.TrimSpace(link) != "" {
		return strings.TrimSuffix(strings.TrimSpace(link), " (deleted)")
	}
	if comm, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm")); err == nil {
		return strings.TrimSpace(string(comm))
	}
	return ""
}

func parseLinuxXpropForeground(raw string, procLookup func(int) string) foregroundAppRawInfo {
	var (
		pid     int
		title   string
		wmClass string
	)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "_NET_WM_PID"):
			if m := xpropPIDRe.FindStringSubmatch(line); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
					pid = n
				}
			}
		case strings.HasPrefix(line, "_NET_WM_NAME"):
			if m := xpropQuotedRe.FindStringSubmatch(line); len(m) == 2 && m[1] != "" {
				title = m[1]
			}
		case strings.HasPrefix(line, "WM_NAME") && title == "":
			if m := xpropQuotedRe.FindStringSubmatch(line); len(m) == 2 && m[1] != "" {
				title = m[1]
			}
		case strings.HasPrefix(line, "WM_CLASS"):
			matches := xpropQuotedRe.FindAllStringSubmatch(line, -1)
			if len(matches) > 0 {
				wmClass = matches[len(matches)-1][1]
			}
		}
	}
	exeName := ""
	if pid > 0 && procLookup != nil {
		exeName = procLookup(pid)
	}
	if exeName == "" {
		exeName = wmClass
	}
	return foregroundAppRawInfo{
		ExeName:     exeName,
		WindowTitle: title,
		BundleID:    wmClass,
	}
}

func detectForegroundApp() ForegroundGuardResult {
	info := detectForegroundAppInfo()
	return ClassifyForegroundApp(info.ExeName, info.WindowTitle, info.BundleID)
}
