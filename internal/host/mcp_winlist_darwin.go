//go:build darwin

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func enumerateDesktopWindows() ([]rawDesktopWindow, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Uses AppKit NSWorkspace running regular applications (no Automation prompt required).
	const script = `
ObjC.import("AppKit");
var ws = $.NSWorkspace.sharedWorkspace;
var front = ws.frontmostApplication;
var frontPid = front ? front.processIdentifier : -1;
var apps = ws.runningApplications;
var out = [];
for (var i = 0; i < apps.count; i++) {
  var a = apps.objectAtIndex(i);
  if (a.activationPolicy !== $.NSApplicationActivationPolicyRegular) continue;
  var pid = a.processIdentifier;
  var name = ObjC.unwrap(a.localizedName) || "";
  var bid = ObjC.unwrap(a.bundleIdentifier) || "";
  out.push({
    id: "pid:" + pid,
    exeName: name,
    bundleId: bid,
    title: name,
    active: pid === frontPid,
    minimized: Boolean(a.isHidden)
  });
}
JSON.stringify(out);
`
	out, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Output()
	if err != nil {
		return nil, errors.New("无法读取 macOS 可见窗口列表")
	}
	var items []struct {
		ID        string `json:"id"`
		ExeName   string `json:"exeName"`
		BundleID  string `json:"bundleId"`
		Title     string `json:"title"`
		Active    bool   `json:"active"`
		Minimized bool   `json:"minimized"`
	}
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, errors.New("解析 macOS 应用列表失败")
	}
	res := make([]rawDesktopWindow, 0, len(items))
	for _, it := range items {
		res = append(res, rawDesktopWindow{
			ID:        it.ID,
			ExeName:   it.ExeName,
			BundleID:  it.BundleID,
			Title:     it.Title,
			Active:    it.Active,
			Minimized: it.Minimized,
		})
	}
	return res, nil
}

func focusDesktopWindow(windowID string) error {
	pidStr := strings.TrimPrefix(strings.TrimSpace(windowID), "pid:")
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return errors.New("无效的 macOS 应用窗口 ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	script := `ObjC.import("AppKit"); var a = $.NSRunningApplication.runningApplicationWithProcessIdentifier(` + strconv.Itoa(pid) + `); if (!a || !a.activateWithOptions($.NSApplicationActivateIgnoringOtherApps)) { throw new Error("not found"); }`
	if err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Run(); err != nil {
		return errors.New("无法激活目标 macOS 应用窗口")
	}
	return nil
}
