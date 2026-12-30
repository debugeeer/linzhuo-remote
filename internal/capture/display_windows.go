package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var captureUser32 = syscall.NewLazyDLL("user32.dll")
var captureKernel32 = syscall.NewLazyDLL("kernel32.dll")
var captureWtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")
var captureMonitorCount = captureUser32.NewProc("GetSystemMetrics")
var captureDisplayMode = captureUser32.NewProc("EnumDisplaySettingsW")
var captureDisplayDevice = captureUser32.NewProc("EnumDisplayDevicesW")
var captureOpenInputDesktop = captureUser32.NewProc("OpenInputDesktop")
var captureGetUserObjectInfo = captureUser32.NewProc("GetUserObjectInformationW")
var captureCloseDesktop = captureUser32.NewProc("CloseDesktop")
var captureRedrawWindow = captureUser32.NewProc("RedrawWindow")
var captureSetExecState = captureKernel32.NewProc("SetThreadExecutionState")
var captureProcToSession = captureKernel32.NewProc("ProcessIdToSessionId")
var captureConsoleSession = captureKernel32.NewProc("WTSGetActiveConsoleSessionId")
var captureWTSQueryInfo = captureWtsapi32.NewProc("WTSQuerySessionInformationW")
var captureWTSEnumSessions = captureWtsapi32.NewProc("WTSEnumerateSessionsW")
var captureWTSConnectSess = captureWtsapi32.NewProc("WTSConnectSessionW")
var captureWTSFreeMemory = captureWtsapi32.NewProc("WTSFreeMemory")

const maxDisplayDeviceEnum = 128

// Reset the display idle timer without generating any pointer activity.
// Synthetic movement at capture startup could interrupt a local privacy
// preview or an independent controller during an automatic reconnect.
func WakeDisplay() {
	const (
		esSystemRequired  = 0x00000001
		esDisplayRequired = 0x00000002
	)
	_, _, _ = captureSetExecState.Call(esSystemRequired | esDisplayRequired)
}

// NudgeDesktopFrame invalidates a tiny 2x2 corner of the active desktop so DWM
// composites at least one fresh frame for DXGI Desktop Duplication (ddagrab)
// even when the desktop is completely static (where cursor moves alone do not
// update LastPresentTime).
func NudgeDesktopFrame() {
	if captureRedrawWindow.Find() != nil {
		return
	}
	withActiveInputDesktop(func() {
		type winRect struct{ left, top, right, bottom int32 }
		const (
			rdwInvalidate  = 0x0001
			rdwAllChildren = 0x0080
		)
		rc := winRect{left: 0, top: 0, right: 2, bottom: 2}
		_, _, _ = captureRedrawWindow.Call(0, uintptr(unsafe.Pointer(&rc)), 0, rdwInvalidate|rdwAllChildren)
	})
}

// setThreadExecutionState wraps kernel32!SetThreadExecutionState so tests can
// verify thread-affinity and nested acquire/release behavior deterministically.
var setThreadExecutionState = func(flags uintptr) uintptr {
	prev, _, _ := captureSetExecState.Call(flags)
	return prev
}

// acquireDisplayAwake prevents Windows from turning off the display or entering
// Modern Standby while held. Because SetThreadExecutionState is bound to the
// calling OS thread, the assertion lives on a dedicated locked OS thread so
// callers can safely release it from any goroutine after background pauses.
func acquireDisplayAwake() func() {
	const (
		esContinuous      = 0x80000000
		esSystemRequired  = 0x00000001
		esDisplayRequired = 0x00000002
	)
	ready := make(chan bool, 1)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		previous := setThreadExecutionState(esContinuous | esSystemRequired | esDisplayRequired)
		if previous == 0 {
			ready <- false
			return
		}
		ready <- true
		<-stop
		_ = setThreadExecutionState(esContinuous | previous)
	}()
	if !<-ready {
		return func() {}
	}
	return func() {
		close(stop)
		<-done
	}
}

// displayMode is the Win32 DEVMODEW layout. The current mode reports
// physical pixels regardless of the desktop application's DPI awareness.
type displayMode struct {
	deviceName                 [32]uint16
	specVersion, driverVersion uint16
	size, driverExtra          uint16
	fields                     uint32
	displayFields              [16]byte
	color, duplex, yResolution int16
	ttOption, collate          int16
	formName                   [32]uint16
	logPixels                  uint16
	bitsPerPixel               uint32
	width, height              uint32
	remainingFields            [10]uint32
}

func canCaptureAtNativeSize(config Config) bool {
	target, ok := resolveDXGITarget(config.Display)
	return canCaptureAtNativeSizeForOutput(config, target, ok)
}

func canCaptureAtNativeSizeForOutput(config Config, target DXGIOutputInfo, hasTarget bool) bool {
	if hasTarget && target.Width >= 2 && target.Height >= 2 && target.Width%2 == 0 && target.Height%2 == 0 {
		return target.Width <= config.Width && target.Height <= config.Height
	}
	var result bool
	withActiveInputDesktop(func() {
		const smCMonitors = 80
		const enumCurrentSettings = 0xffffffff
		// Only bypass the scaler when the sole real monitor is this capture's
		// default monitor. Display selection can otherwise differ across adapters.
		count, _, _ := captureMonitorCount.Call(smCMonitors)
		if config.Display != "0" || count != 1 {
			return
		}
		mode := displayMode{}
		mode.size = uint16(unsafe.Sizeof(mode))
		ok, _, _ := captureDisplayMode.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&mode)))
		result = ok != 0 && mode.width >= 2 && mode.height >= 2 && mode.width%2 == 0 && mode.height%2 == 0 &&
			mode.width <= uint32(config.Width) && mode.height <= uint32(config.Height)
	})
	return result
}

type displayDeviceW struct {
	cb           uint32
	deviceName   [32]uint16
	deviceString [128]uint16
	stateFlags   uint32
	deviceID     [128]uint16
	deviceKey    [128]uint16
}

// PrimaryDisplayInfo returns the primary monitor's physical pixel dimensions
// and the detected GPU vendor ("nvidia", "amd", "intel", "software", or "").
func PrimaryDisplayInfo() (width, height int, gpuVendor string) {
	withActiveInputDesktop(func() {
		const enumCurrentSettings = 0xffffffff
		mode := displayMode{}
		mode.size = uint16(unsafe.Sizeof(mode))
		if ok, _, _ := captureDisplayMode.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&mode))); ok != 0 {
			if mode.width >= 2 && mode.height >= 2 {
				width = int(mode.width) &^ 1
				height = int(mode.height) &^ 1
			}
		}
		const displayDeviceActive = 0x00000001
		const displayDevicePrimary = 0x00000004
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if dev.stateFlags&displayDeviceActive == 0 {
				continue
			}
			vendor := classifyGPUVendor(windows.UTF16ToString(dev.deviceString[:]))
			if dev.stateFlags&displayDevicePrimary != 0 && vendor != "" {
				gpuVendor = vendor
				return
			}
			if gpuVendor == "" && vendor != "" {
				gpuVendor = vendor
			}
		}
	})
	if width == 0 || height == 0 || gpuVendor == "" {
		adapters := EnumerateDXGIAdapters()
		var outputs []DXGIOutputInfo
		for _, a := range adapters {
			outputs = append(outputs, a.Outputs...)
		}
		if target, ok := selectDXGIOutput(outputs, "0"); ok {
			if (width == 0 || height == 0) && target.Width >= 2 && target.Height >= 2 {
				width = target.Width &^ 1
				height = target.Height &^ 1
			}
			if gpuVendor == "" {
				gpuVendor = dxgiVendorFromID(target.VendorID, target.AdapterName, target.Software)
			}
		}
		if gpuVendor == "" {
			for _, want := range []string{"nvidia", "amd", "intel"} {
				for _, a := range adapters {
					if dxgiVendorFromID(a.VendorID, a.Name, a.Software) == want {
						gpuVendor = want
						break
					}
				}
				if gpuVendor != "" {
					break
				}
			}
		}
	}
	return width, height, gpuVendor
}

// DesktopDiagnostics queries the active Windows desktop, session IDs, RDP
// status, monitor count, primary resolution, and active display adapters.
func DesktopDiagnostics() DesktopDiag {
	const (
		smCMonitors         = 80
		smRemoteSession     = 0x1000
		desktopReadObjects  = 0x0001
		uoiName             = 2
		displayDeviceActive = 0x00000001
	)
	w, h, _ := PrimaryDisplayInfo()
	monitors, _, _ := captureMonitorCount.Call(smCMonitors)
	remoteSession, _, _ := captureMonitorCount.Call(smRemoteSession)

	d := DesktopDiag{
		RemoteSession: remoteSession != 0,
		Monitors:      int(monitors),
		Width:         w,
		Height:        h,
	}

	var sid uint32
	if ok, _, _ := captureProcToSession.Call(uintptr(windows.GetCurrentProcessId()), uintptr(unsafe.Pointer(&sid))); ok != 0 {
		console, _, _ := captureConsoleSession.Call()
		d.SessionID = sid
		d.ConsoleSessionID = uint32(console)
		d.HasSessionIDs = true
	}

	d.WinStation, d.ConnectState, d.Disconnected = queryWTSSessionState()

	hDesk, _, openErr := captureOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk != 0 {
		defer captureCloseDesktop.Call(hDesk)
		var buf [128]uint16
		var needed uint32
		if ok, _, _ := captureGetUserObjectInfo.Call(
			hDesk,
			uoiName,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)*2),
			uintptr(unsafe.Pointer(&needed)),
		); ok != 0 {
			d.DesktopName = windows.UTF16ToString(buf[:])
			if d.DesktopName != "" && !strings.EqualFold(d.DesktopName, "Default") {
				d.Locked = true
			}
		}
	} else if openErr != nil {
		d.DesktopError = openErr.Error()
		// OpenInputDesktop returns ERROR_ACCESS_DENIED (5) when the active
		// desktop is the Windows lock screen (Winlogon) or a UAC secure prompt.
		if !d.DisconnectedSession() && openErr == syscall.ERROR_ACCESS_DENIED {
			d.Locked = true
		}
	}

	withActiveInputDesktop(func() {
		seen := map[string]bool{}
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if dev.stateFlags&displayDeviceActive == 0 {
				continue
			}
			name := strings.TrimSpace(windows.UTF16ToString(dev.deviceString[:]))
			if name != "" && !seen[name] {
				seen[name] = true
				d.Adapters = append(d.Adapters, name)
			}
		}
	})
	d.DXGI = formatDXGISummary(EnumerateDXGIAdapters())
	d.WTSSessions = enumerateWTSSessions()
	return d
}

type wtsSessionInfoW struct {
	SessionID      uint32
	WinStationName *uint16
	State          uint32
}

func wtsStateName(st uint32) string {
	switch st {
	case 0:
		return "active"
	case 1:
		return "connected"
	case 2:
		return "connect-query"
	case 3:
		return "shadow"
	case 4:
		return "disconnected"
	case 5:
		return "idle"
	case 6:
		return "listen"
	case 7:
		return "reset"
	case 8:
		return "down"
	case 9:
		return "init"
	default:
		return ""
	}
}

func enumerateWTSSessions() []string {
	if captureWTSEnumSessions.Find() != nil || captureWTSFreeMemory.Find() != nil {
		return nil
	}
	var ptr *wtsSessionInfoW
	var count uint32
	ok, _, _ := captureWTSEnumSessions.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 || ptr == nil || count == 0 {
		return nil
	}
	defer captureWTSFreeMemory.Call(uintptr(unsafe.Pointer(ptr)))

	sessions := unsafe.Slice(ptr, int(count))
	var out []string
	for _, s := range sessions {
		if s.SessionID == 0 {
			continue
		}
		st := wtsStateName(s.State)
		if st == "listen" || st == "idle" || st == "down" || st == "init" {
			continue
		}
		station := ""
		if s.WinStationName != nil {
			station = strings.TrimSpace(windows.UTF16PtrToString(s.WinStationName))
		}
		if station == "" {
			station = "-"
		}
		out = append(out, strconvItoaU32(s.SessionID)+":"+station+":"+st)
	}
	return out
}

func strconvItoaU32(v uint32) string {
	if v == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func queryWTSUserName(sessionID uint32) string {
	if captureWTSQueryInfo.Find() != nil || captureWTSFreeMemory.Find() != nil {
		return ""
	}
	const wtsUserName = 5
	var buf *uint16
	var bytesReturned uint32
	if ok, _, _ := captureWTSQueryInfo.Call(
		0,
		uintptr(sessionID),
		wtsUserName,
		uintptr(unsafe.Pointer(&buf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	); ok != 0 && buf != nil {
		name := strings.TrimSpace(windows.UTF16PtrToString(buf))
		_, _, _ = captureWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
		return name
	}
	return ""
}

// FindRDPSessionToReclaim checks whether this LocalSystem service agent is
// currently sitting on an idle Console Winlogon session (state=connected) while
// a logged-in user session lives in another WTS session (an active RDP-Tcp
// window or a disconnected RDP session left behind after closing mstsc).
// On Windows desktop editions, an active/orphaned RDP session suppresses WDDM
// and DXGI display outputs on the idle Console session (even with Parsec VDD),
// causing black screens until that user session is reconnected to Console.
func FindRDPSessionToReclaim() (sessionID uint32, userName string, state string) {
	if !IsRunningAsSystem() {
		return 0, "", ""
	}
	if captureWTSEnumSessions.Find() != nil || captureWTSFreeMemory.Find() != nil {
		return 0, "", ""
	}
	diag := DesktopDiagnostics()
	if !diag.HasSessionIDs || diag.SessionID != diag.ConsoleSessionID {
		return 0, "", ""
	}
	// Only reclaim when Console itself has no active user desktop (state=connected
	// on Winlogon or inaccessible desktop). Never disturb a normal Console:active
	// lock screen where the user intentionally pressed Win+L.
	if diag.ConnectState != "connected" {
		return 0, "", ""
	}
	if diag.DesktopName != "" && !strings.EqualFold(diag.DesktopName, "Winlogon") {
		return 0, "", ""
	}

	var ptr *wtsSessionInfoW
	var count uint32
	ok, _, _ := captureWTSEnumSessions.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 || ptr == nil || count == 0 {
		return 0, "", ""
	}
	defer captureWTSFreeMemory.Call(uintptr(unsafe.Pointer(ptr)))

	sessions := unsafe.Slice(ptr, int(count))
	var bestID uint32
	var bestUser, bestState string
	bestRank := 99
	for _, s := range sessions {
		if s.SessionID == 0 || s.SessionID == diag.ConsoleSessionID {
			continue
		}
		st := wtsStateName(s.State)
		if st != "active" && st != "disconnected" {
			continue
		}
		user := queryWTSUserName(s.SessionID)
		if user == "" {
			continue
		}
		station := ""
		if s.WinStationName != nil {
			station = strings.ToUpper(strings.TrimSpace(windows.UTF16PtrToString(s.WinStationName)))
		}
		// Prefer active RDP sessions first, then disconnected user sessions.
		rank := 2
		if st == "active" && strings.HasPrefix(station, "RDP-") {
			rank = 0
		} else if st == "disconnected" {
			rank = 1
		}
		if rank < bestRank {
			bestRank = rank
			bestID = s.SessionID
			bestUser = user
			bestState = st
		}
	}
	return bestID, bestUser, bestState
}

// ReclaimSessionToConsole moves a logged-in RDP or disconnected user session
// back onto the physical Windows Console session (equivalent to `tscon <id> /dest:console`).
// Requires LocalSystem privileges (LinzhuoService).
func ReclaimSessionToConsole(sessionID uint32) error {
	if !IsRunningAsSystem() {
		return errors.New("仅无人值守系统服务 (LocalSystem) 支持切回本机控制台")
	}
	if sessionID == 0 {
		return errors.New("无效的会话 ID")
	}
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	tsconPath := filepath.Join(sysRoot, "System32", "tscon.exe")
	var tsconErr error
	if _, err := os.Stat(tsconPath); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, tsconPath, strconvItoaU32(sessionID), "/dest:console")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			tsconErr = fmt.Errorf("tscon %d /dest:console 失败: %w (%s)", sessionID, err, msg)
		} else {
			tsconErr = fmt.Errorf("tscon %d /dest:console 失败: %w", sessionID, err)
		}
	}
	// Fallback: call WTSConnectSessionW directly (works on Home editions or if tscon.exe failed).
	if captureWTSConnectSess.Find() != nil {
		if tsconErr != nil {
			return tsconErr
		}
		return errors.New("系统缺少 tscon.exe 且不支持 WTSConnectSessionW")
	}
	consoleID, _, _ := captureConsoleSession.Call()
	if uint32(consoleID) == 0xFFFFFFFF {
		if tsconErr != nil {
			return tsconErr
		}
		return errors.New("当前无可用的物理控制台会话")
	}
	emptyPwd, _ := windows.UTF16PtrFromString("")
	ok, _, callErr := captureWTSConnectSess.Call(
		uintptr(sessionID),
		consoleID,
		uintptr(unsafe.Pointer(emptyPwd)),
		1,
	)
	if ok == 0 {
		if tsconErr != nil {
			return fmt.Errorf("%v; WTSConnectSessionW(%d -> %d) 也失败: %w", tsconErr, sessionID, uint32(consoleID), callErr)
		}
		return fmt.Errorf("WTSConnectSessionW(%d -> %d) 失败: %w", sessionID, uint32(consoleID), callErr)
	}
	return nil
}

func queryWTSSessionState() (station, stateName string, disconnected bool) {
	if captureWTSQueryInfo.Find() != nil || captureWTSFreeMemory.Find() != nil {
		return "", "", false
	}
	const (
		wtsCurrentServer  = 0
		wtsCurrentSession = uintptr(0xFFFFFFFF)
		wtsWinStationName = 6
		wtsConnectState   = 8
	)

	var strBuf *uint16
	var bytesReturned uint32
	if ok, _, _ := captureWTSQueryInfo.Call(
		wtsCurrentServer,
		wtsCurrentSession,
		wtsWinStationName,
		uintptr(unsafe.Pointer(&strBuf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	); ok != 0 && strBuf != nil {
		station = strings.TrimSpace(windows.UTF16PtrToString(strBuf))
		_, _, _ = captureWTSFreeMemory.Call(uintptr(unsafe.Pointer(strBuf)))
	}

	var stateBuf *uint32
	bytesReturned = 0
	if ok, _, _ := captureWTSQueryInfo.Call(
		wtsCurrentServer,
		wtsCurrentSession,
		wtsConnectState,
		uintptr(unsafe.Pointer(&stateBuf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	); ok != 0 && stateBuf != nil {
		if bytesReturned >= 4 {
			st := *stateBuf
			switch st {
			case 0:
				stateName = "active"
			case 1:
				stateName = "connected"
			case 2:
				stateName = "connect-query"
			case 3:
				stateName = "shadow"
			case 4:
				stateName = "disconnected"
				disconnected = true
			case 5:
				stateName = "idle"
			case 6:
				stateName = "listen"
			case 7:
				stateName = "reset"
			case 8:
				stateName = "down"
			case 9:
				stateName = "init"
			}
		}
		_, _, _ = captureWTSFreeMemory.Call(uintptr(unsafe.Pointer(stateBuf)))
	}
	return station, stateName, disconnected
}
