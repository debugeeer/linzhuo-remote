//go:build linux

package host

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func enumerateDesktopWindows() ([]rawDesktopWindow, error) {
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return nil, errors.New("当前 Linux 会话未提供 X11 DISPLAY，暂不支持枚举窗口")
	}
	wmctrlPath, err := exec.LookPath("wmctrl")
	if err != nil {
		return nil, errors.New("未安装 wmctrl，无法枚举 Linux 窗口")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var activeWinID string
	if xpropPath, err := exec.LookPath("xprop"); err == nil {
		if out, err := exec.CommandContext(ctx, xpropPath, "-root", "_NET_ACTIVE_WINDOW").Output(); err == nil {
			activeWinID = strings.ToLower(xpropActiveWinRe.FindString(string(out)))
		}
	}

	out, err := exec.CommandContext(ctx, wmctrlPath, "-l", "-p", "-G", "-x").Output()
	if err != nil {
		return nil, errors.New("读取 Linux 窗口列表失败")
	}
	var res []rawDesktopWindow
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		winID := strings.ToLower(fields[0])
		pid, _ := strconv.Atoi(fields[2])
		x, _ := strconv.Atoi(fields[3])
		y, _ := strconv.Atoi(fields[4])
		w, _ := strconv.Atoi(fields[5])
		h, _ := strconv.Atoi(fields[6])
		wmClass := fields[7]
		title := strings.Join(fields[9:], " ")
		exe := readLinuxProcExe(pid)
		if exe == "" {
			exe = wmClass
		}
		res = append(res, rawDesktopWindow{
			ID:       winID,
			ExeName:  exe,
			BundleID: wmClass,
			Title:    title,
			X:        x,
			Y:        y,
			Width:    w,
			Height:   h,
			Active:   activeWinID != "" && normalizeHexWinID(winID) == normalizeHexWinID(activeWinID),
		})
	}
	return res, nil
}

func normalizeHexWinID(s string) string {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "0x")
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	return s
}

func focusDesktopWindow(windowID string) error {
	id := strings.TrimSpace(windowID)
	if !strings.HasPrefix(strings.ToLower(id), "0x") {
		return errors.New("无效的 Linux 窗口 ID")
	}
	wmctrlPath, err := exec.LookPath("wmctrl")
	if err != nil {
		return errors.New("未安装 wmctrl，无法切换 Linux 窗口")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, wmctrlPath, "-i", "-a", id).Run(); err != nil {
		return errors.New("无法激活目标 Linux 窗口")
	}
	return nil
}
