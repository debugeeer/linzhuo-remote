package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"lanremote/internal/diag"
	"lanremote/internal/update"
)

func upgradeEventName(pid uint32) string {
	return fmt.Sprintf("Local\\Linzhuo-Desktop-SaveForUpgrade-%d", pid)
}

// Only stage the current viewer sessions. This signal conveys no commands,
// arguments or paths. Only the already running replacement owns the restart.
func (u *desktopUpdater) saveForServiceUpdate() {
	ack := openEvent(upgradeEventName(uint32(os.Getpid())) + "-Saved")
	if ack == 0 {
		return
	}
	u.mu.Lock()
	if u.resuming || u.status.State == "installing" || u.ctx.Err() != nil {
		u.mu.Unlock()
		windows.CloseHandle(ack)
		return
	}
	u.resuming = true
	u.mu.Unlock()
	go func() {
		defer windows.CloseHandle(ack)
		defer func() { u.mu.Lock(); u.resuming = false; u.mu.Unlock() }()
		// A signal on its own is not an update. Our mapped image must
		// have been moved to a known backup in this installation.
		var path [1024]uint16
		n := uint32(len(path))
		if windows.QueryFullProcessImageName(windows.CurrentProcess(), 0, &path[0], &n) != nil || !replacedDesktopPath(windows.UTF16ToString(path[:n])) {
			return
		}
		if !u.prepareRestart() {
			return
		}
		_ = windows.SetEvent(ack)
		// Retire staged entries if the replacement is unable to continue.
		select {
		case <-u.ctx.Done():
			return
		case <-time.After(25 * time.Second):
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.ctx.Err() == nil && u.status.State != "installing" {
				u.window.Dispatch(func() { u.window.Eval("window.dispatchEvent(new Event('linzhuo:update-cancelled'))") })
			}
		}
	}()
}

// Only the verified same-user, older process is eligible for this step.
// A non-responsive modern client stays running. Older clients (without
// this protocol) continue using the Windows installer lifecycle.
func stageBeforeReplacement(pid uint32) bool {
	name := upgradeEventName(pid)
	signal := openEvent(name)
	if signal == 0 {
		return true
	}
	defer windows.CloseHandle(signal)
	ack, err := createEvent(name + "-Saved")
	if err != nil || ack == 0 {
		return false
	}
	defer windows.CloseHandle(ack)
	if windows.ResetEvent(ack) != nil || windows.SetEvent(signal) != nil {
		return false
	}
	result, err := windows.WaitForSingleObject(ack, 9000)
	return err == nil && result == windows.WAIT_OBJECT_0
}

func desktopVersion(resource string) string {
	if strings.Count(resource, ".") == 3 {
		resource = strings.TrimSuffix(resource, ".0")
	}
	if !update.IsNewerVersion(resource, "0.0.0") {
		return ""
	}
	return resource
}

func runningDesktopVersion() string {
	report, _ := diag.ReadConsole(update.BuildVersion, update.BuildID)
	if report == nil || (report.State != "candidate" && report.State != "replaced") {
		return ""
	}
	if report.RelayAdvertised || report.RelayStatusRead {
		return update.BuildVersion
	}
	// A file may have been replaced since the GUI started. Only its live
	// receipt can prove that this build has actually taken over.
	version := desktopVersion(report.ImageVersion)
	if version == update.BuildVersion {
		return ""
	}
	return version
}

// A desktop can keep executing a renamed image for an entire service update.
// Only offer the canonical replacement of this installation to its normal user.
func newerDesktop() (string, string) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return "", ""
	}
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	target := serviceBinaryPath()
	cache, err := os.UserCacheDir()
	if !strings.EqualFold(filepath.Dir(exe), filepath.Dir(target)) {
		if err != nil {
			return "", ""
		}
		target = filepath.Join(cache, "Programs", "Linzhuo", "Linzhuo.exe")
		if !strings.EqualFold(filepath.Dir(exe), filepath.Dir(target)) {
			return "", ""
		}
	}
	ver := desktopVersion(diag.DesktopBinaryVersion(target))
	if !update.IsNewerVersion(ver, update.BuildVersion) {
		return "", ""
	}
	return target, ver
}

func launchReplacement(want string) error {
	path, ver := newerDesktop()
	if ver == "" || ver != want {
		return errors.New("已安装版本有变化，请刷新后重试")
	}
	cmd := exec.Command(path, "--after-desktop-upgrade")
	cmd.Dir = filepath.Dir(path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动已安装版本：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

// Only a live invocation from the bound webview can complete this handshake.
// Never assume that dispatching JavaScript or sleeping implies it ran.
func (u *desktopUpdater) acknowledgeRestart(id string, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if id != "" && id == u.prepareID && u.prepared != nil {
		u.prepared <- ok
		u.prepareID = ""
	}
}

func (u *desktopUpdater) prepareRestart() bool {
	id := rand.Text()
	done := make(chan bool, 1)
	u.mu.Lock()
	if u.ctx.Err() != nil || u.prepared != nil {
		u.mu.Unlock()
		return false
	}
	u.prepareID, u.prepared = id, done
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		if u.prepared == done {
			u.prepareID = ""
			u.prepared = nil
		}
		u.mu.Unlock()
	}()
	// An expired dispatch must not tear down sessions when a busy UI recovers.
	expires := time.Now().Add(5 * time.Second).UnixMilli()
	u.window.Dispatch(func() {
		u.window.Eval(fmt.Sprintf(`if(Date.now()<%d){Promise.resolve().then(()=>window.linzhuoSaveSessionsForUpdate()).then(v=>window.linzhuoPrepared(%q,v!==false),()=>window.linzhuoPrepared(%q,false))}`, expires, id, id))
	})
	select {
	case ok := <-done:
		return ok
	case <-u.ctx.Done():
		return false
	case <-time.After(7 * time.Second):
		return false
	}
}
