package main

import (
	"errors"
	"log"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"lanremote/internal/diag"
	"lanremote/internal/update"
)

// Single-instance coordination.
//
// A second launch (desktop shortcut, Start menu, autostart after an update)
// must never fail silently. When Linzhuo already runs on the same Windows
// desktop, the new process asks it to restore its window from the tray and
// exits. When the running instance lives on a desktop the user cannot see
// (for example it was started by an installer from a background service or
// automation shell), a launch from the user's own desktop asks it to quit and
// takes over, instead of colliding with its WebView2 profile and LAN ports.

const (
	instanceMutexName = `Local\Linzhuo-Desktop-Instance`
	handoverEventName = `Local\Linzhuo-Desktop-Handover`
	userDesktopName   = "Default"
	waitObject0       = 0
	waitAbandoned     = 0x80
	waitTimeout       = 0x102
	asfwAny           = ^uint32(0)
)

var (
	getThreadDesktop         = user32.NewProc("GetThreadDesktop")
	getUserObjectInformation = user32.NewProc("GetUserObjectInformationW")
	allowSetForeground       = user32.NewProc("AllowSetForegroundWindow")
)

type instanceGuard struct {
	mutex     windows.Handle
	activate  windows.Handle
	activated windows.Handle
	handover  windows.Handle
	upgrade   windows.Handle
	desktop   string
}

func currentDesktopName() string {
	desk, _, _ := getThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if desk == 0 {
		return ""
	}
	var buffer [256]uint16
	var needed uint32
	const uoiName = 2
	ok, _, _ := getUserObjectInformation.Call(desk, uoiName, uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer[:])
}

func eventName(prefix, desktop string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\\' || r == '/' || r < 32 {
			return '_'
		}
		return r
	}, desktop)
	return `Local\Linzhuo-Desktop-` + prefix + "-" + clean
}

func createEvent(name string) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateEvent(nil, 0, 0, ptr)
	if handle == 0 {
		return 0, err
	}
	return handle, nil
}

func openEvent(name string) windows.Handle {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	handle, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE|windows.SYNCHRONIZE, false, ptr)
	if err != nil {
		return 0
	}
	return handle
}

// errAlreadyRunning means another instance took over the request; exit quietly.
var errAlreadyRunning = errors.New("already running")

// acquireInstance returns a guard when this process should run as the primary
// instance, or errAlreadyRunning after the existing instance was activated.
func acquireInstance() (*instanceGuard, error) {
	desktop := currentDesktopName()
	namePtr, _ := windows.UTF16PtrFromString(instanceMutexName)
	mutex, err := windows.CreateMutex(nil, false, namePtr)
	if mutex == 0 {
		// Cannot coordinate; run anyway rather than refusing to start.
		log.Printf("单实例锁创建失败: %v", err)
		return &instanceGuard{desktop: desktop}, nil
	}
	guard := &instanceGuard{mutex: mutex, desktop: desktop}
	var wait uint32
	if len(os.Args) == 2 && os.Args[1] == "--after-desktop-upgrade" {
		wait = 30000
	}
	event, _ := windows.WaitForSingleObject(mutex, wait)
	if event == waitObject0 || event == waitAbandoned {
		guard.createEvents()
		return guard, nil
	}

	// Another instance owns the lock.
	_, _, _ = allowSetForeground.Call(uintptr(asfwAny))
	if activate := openEvent(eventName("Activate", desktop)); activate != 0 {
		activated := openEvent(eventName("Activated", desktop))
		_ = windows.SetEvent(activate)
		_ = windows.CloseHandle(activate)
		if activated != 0 {
			result, _ := windows.WaitForSingleObject(activated, 8000)
			_ = windows.CloseHandle(activated)
			if result == waitObject0 {
				// A service upgrade can rename the running image. Opening the
				// replacement should not silently send the user back to it.
				if !hasMinimizedArg(os.Args[1:]) && guard.waitForUpdatedDesktop() {
					return guard, nil
				}
				_ = windows.CloseHandle(mutex)
				return nil, errAlreadyRunning
			}
		}
		_ = windows.CloseHandle(mutex)
		return nil, errors.New("邻桌已在运行但窗口没有响应。请稍后重试，或从托盘退出旧版。请保留正在使用的远控服务。")
	}

	// The running instance is on a different desktop the user cannot see.
	if desktop != userDesktopName {
		_ = windows.CloseHandle(mutex)
		return nil, errAlreadyRunning
	}
	log.Printf("检测到在不可见桌面运行的旧实例，请求其退出后接管")
	if handover := openEvent(handoverEventName); handover != 0 {
		_ = windows.SetEvent(handover)
		_ = windows.CloseHandle(handover)
	}
	result, _ := windows.WaitForSingleObject(mutex, 12000)
	if result == waitObject0 || result == waitAbandoned {
		guard.createEvents()
		return guard, nil
	}
	_ = windows.CloseHandle(mutex)
	return nil, errors.New("邻桌已在后台运行但无法切换到当前桌面。请稍后重试，或从托盘退出旧版。请保留正在使用的远控服务。")
}

func needsDesktopRestart(c *diag.ConsoleReport, version string) bool {
	if c == nil {
		return false
	}
	if c.State == "replaced" && c.ImageVersion == "" {
		return !c.RelayAdvertised && !c.RelayStatusRead
	}
	return (c.State == "candidate" || c.State == "replaced") &&
		update.IsNewerVersion(version, desktopVersion(c.ImageVersion))
}

// Only a local, interactive launch may ask the user to exit their old copy.
// Never terminate another process or start a second profile concurrently.
func (g *instanceGuard) waitForUpdatedDesktop() bool {
	c, _ := diag.ReadConsole(update.BuildVersion, update.BuildID)
	if !needsDesktopRestart(c, update.BuildVersion) {
		return false
	}
	const mbRetryCancel, mbIconInformation, idRetry = 5, 0x40, 4
	title, _ := windows.UTF16PtrFromString("打开新版邻桌")
	msg, _ := windows.UTF16PtrFromString("旧版邻桌仍在运行。请在任务栏右下角右键邻桌图标，选择「退出邻桌」，再点「重试」打开 v" + update.BuildVersion + "。\n\n只关闭窗口会保留旧版。点「取消」可继续使用当前版本。")
	delay := uint32(250)
	for {
		result, err := windows.WaitForSingleObject(g.mutex, delay)
		if result == waitObject0 || result == waitAbandoned {
			g.createEvents()
			return true
		}
		if err != nil || result != waitTimeout {
			return false
		}
		if delay != 250 {
			c, _ = diag.ReadConsole(update.BuildVersion, update.BuildID)
			if !needsDesktopRestart(c, update.BuildVersion) {
				return false
			}
		}
		answer, _, _ := user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), mbRetryCancel|mbIconInformation)
		if answer != idRetry {
			return false
		}
		delay = 2500
	}
}

func (g *instanceGuard) createEvents() {
	g.activate, _ = createEvent(eventName("Activate", g.desktop))
	g.activated, _ = createEvent(eventName("Activated", g.desktop))
	g.handover, _ = createEvent(handoverEventName)
	g.upgrade, _ = createEvent(upgradeEventName(uint32(os.Getpid())))
}

// watch services activation and handover requests until stop is closed.
// restore and quit are invoked from this goroutine; they must be thread-safe.
func (g *instanceGuard) watch(stop <-chan struct{}, restore, quit, upgrade func()) {
	if g == nil || g.activate == 0 || g.handover == 0 {
		return
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	go func() {
		<-stop
		_ = windows.SetEvent(stopEvent)
	}()
	go func() {
		defer windows.CloseHandle(stopEvent)
		handles := []windows.Handle{stopEvent, g.activate, g.handover}
		if g.upgrade != 0 {
			handles = append(handles, g.upgrade)
		}
		for {
			index, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			if err != nil {
				return
			}
			switch index {
			case waitObject0:
				return
			case waitObject0 + 1:
				restore()
				if g.activated != 0 {
					_ = windows.SetEvent(g.activated)
				}
			case waitObject0 + 3:
				upgrade()
			case waitObject0 + 2:
				if g.desktop != userDesktopName {
					log.Printf("用户在可见桌面重新打开邻桌，本实例退出")
					quit()
					return
				}
			}
		}
	}()
}

func (g *instanceGuard) release() {
	if g == nil {
		return
	}
	for _, h := range []windows.Handle{g.activate, g.activated, g.handover, g.upgrade} {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}
	if g.mutex != 0 {
		_ = windows.ReleaseMutex(g.mutex)
		_ = windows.CloseHandle(g.mutex)
	}
}
