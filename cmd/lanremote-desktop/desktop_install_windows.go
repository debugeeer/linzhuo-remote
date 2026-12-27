//go:build windows

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/netrelay"
	"lanremote/internal/update"
)

// Set only for an explicitly requested, signed desktop installation. Ordinary
// service updates, subsequent service starts and logins do not install icons
// or open any windows.
var desktopInstall string

func claimDesktopInstall(dir, version string) (bool, error) {
	if version == "" || strings.ContainsAny(version, `\/:`) {
		return false, errors.New("invalid version")
	}
	path := filepath.Join(dir, "desktop-install-"+version+".receipt")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = fmt.Fprintln(f, version)
	return true, errors.Join(err, f.Close())
}

func installedDesktopImage() bool {
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(exe, serviceBinaryPath()) {
		return false
	}
	clean, err := filepath.EvalSymlinks(exe)
	return err == nil && strings.EqualFold(clean, exe)
}

func finishDesktopInstall() {
	if (desktopInstall != "once" && desktopInstall != "resume") || !capture.IsRunningAsSystem() || !installedDesktopImage() {
		return
	}
	// Only the freshly copied payload can finish this installation.
	info, err := os.Stat(serviceBinaryPath())
	if err != nil || time.Since(info.ModTime()) < 0 || time.Since(info.ModTime()) > 3*time.Minute {
		return
	}
	claimed, err := claimDesktopInstall(serviceInstallDir(), update.BuildVersion)
	if err != nil {
		log.Printf("[install] 无法登记本次安装")
		return
	}
	if !claimed {
		return
	}
	if desktopInstall == "resume" {
		// Never start a new UI on a service-only machine, or on login.
		old, _ := diag.ReadConsole(update.BuildVersion, update.BuildID)
		if old == nil || old.State != "replaced" || !needsDesktopRestart(old, update.BuildVersion) {
			return
		}
	} else {
		go cleanupMachineInstall()
		log.Printf("[install] legacy machine WinHTTP recognized=%t", netrelay.LegacyMachineRecognized())
		if err := installDesktopShortcuts(); err != nil {
			log.Printf("[install] %v", err)
		}
	}
	pid, err := host.LaunchInstalledDesktop()
	if err != nil {
		log.Printf("[install] 机主桌面未启动: %v", err)
		return
	}
	log.Printf("[install] 已在机主普通会话启动桌面程序，等待界面回执 pid=%d", pid)
}
