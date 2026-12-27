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
	return fmt.Sprintf("Local\\Linzhuo-Desktop-Upgrade-%d", pid)
}

// A session-local event is only a wakeup. Accept no paths, arguments or
// version numbers from another process. Check both canonical files and
// the live local service before handing over an ordinary user's desktop.
func (u *desktopUpdater) resumeAfterServiceUpdate() {
	if u.host == nil || u.ctx.Err() != nil {
		return
	}
	u.mu.Lock()
	if u.resuming || u.status.State == "installing" {
		u.mu.Unlock()
		return
	}
	u.resuming = true
	u.mu.Unlock()
	go func() {
		defer func() { u.mu.Lock(); u.resuming = false; u.mu.Unlock() }()
		_, version := newerDesktop()
		if version == "" || version != desktopVersion(diag.DesktopBinaryVersion(serviceBinaryPath())) {
			return
		}
		for i := 0; i < 20; i++ {
			select {
			case <-u.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if _, live := u.host.LocalServiceVersion(); live != version {
				continue
			}
			if !canFinishUserInstall(false) {
				return
			}
			u.mu.Lock()
			switch u.status.State {
			case "idle", "current", "error", "available", "ready":
				u.status.State = "installing"
				u.status.Message = ""
				u.mu.Unlock()
				u.handoff(0, version)
				return
			case "installing":
				u.mu.Unlock()
				return
			}
			u.mu.Unlock()
		}
	}()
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
