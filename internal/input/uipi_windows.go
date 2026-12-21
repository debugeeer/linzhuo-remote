//go:build windows

package input

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	securityMandatoryHighRID = 0x00003000
	gaRootWindow             = 2
)

var (
	procGetCursorPos             = cursorU32.NewProc("GetCursorPos")
	procWindowFromPoint          = cursorU32.NewProc("WindowFromPoint")
	procGetForegroundWindow      = cursorU32.NewProc("GetForegroundWindow")
	procGetAncestor              = cursorU32.NewProc("GetAncestor")
	procGetWindowThreadProcessId = cursorU32.NewProc("GetWindowThreadProcessId")

	selfIntegrityOnce sync.Once
	selfIntegrityRID  uint32
	selfHasUIAccess   bool
)

// uipiBlockedError reports that Windows UIPI blocked input to a higher-integrity
// window. When accepted is true, SendInput still updated OS button/key state, so
// Controller must track the transition for a balanced release.
type uipiBlockedError struct {
	accepted bool
}

func (uipiBlockedError) Error() string             { return ErrUIPIBlocked.Error() }
func (uipiBlockedError) Unwrap() error             { return ErrUIPIBlocked }
func (e uipiBlockedError) uipiInputAccepted() bool { return e.accepted }

func currentProcessIntegrity() (rid uint32, uiAccess bool) {
	selfIntegrityOnce.Do(func() {
		selfIntegrityRID = 0x00002000 // default Medium if unreadable
		tok := windows.GetCurrentProcessToken()
		if r, ok := tokenIntegrityRID(tok); ok {
			selfIntegrityRID = r
		}
		var ui uint32
		var retLen uint32
		if windows.GetTokenInformation(tok, windows.TokenUIAccess, (*byte)(unsafe.Pointer(&ui)), 4, &retLen) == nil && ui != 0 {
			selfHasUIAccess = true
		}
	})
	return selfIntegrityRID, selfHasUIAccess
}

func canHitUIPIWall() bool {
	rid, uiAccess := currentProcessIntegrity()
	return !uiAccess && rid < securityMandatoryHighRID
}

func tokenIntegrityRID(tok windows.Token) (uint32, bool) {
	var needed uint32
	err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &needed)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || needed == 0 || needed > 1024 {
		return 0, false
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], needed, &needed); err != nil {
		return 0, false
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil || !tml.Label.Sid.IsValid() {
		return 0, false
	}
	count := int(tml.Label.Sid.SubAuthorityCount())
	if count <= 0 {
		return 0, false
	}
	return tml.Label.Sid.SubAuthority(uint32(count - 1)), true
}

func inspectCursorTargetInputBlock(accepted bool) error {
	if procGetCursorPos.Find() != nil || procWindowFromPoint.Find() != nil {
		return nil
	}
	var pt winCursorPoint
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return nil
	}
	return inspectBlockedWindow(windowFromScreenPoint(pt), accepted)
}

func inspectForegroundInputBlock(accepted bool) error {
	if procGetForegroundWindow.Find() != nil {
		return nil
	}
	hwnd, _, _ := procGetForegroundWindow.Call()
	return inspectBlockedWindow(hwnd, accepted)
}

func inspectBlockedWindow(hwnd uintptr, accepted bool) error {
	if hwnd == 0 || procGetWindowThreadProcessId.Find() != nil {
		return nil
	}
	if procGetAncestor.Find() == nil {
		if root, _, _ := procGetAncestor.Call(hwnd, gaRootWindow); root != 0 {
			hwnd = root
		}
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid == uint32(os.Getpid()) {
		return nil
	}
	return inspectBlockedProcess(pid, accepted)
}

func inspectBlockedProcess(pid uint32, accepted bool) error {
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) && canHitUIPIWall() {
			return uipiBlockedError{accepted: accepted}
		}
		return nil
	}
	defer windows.CloseHandle(hProc)

	// Security/antivirus suites with active kernel self-protection (ObRegisterCallbacks
	// + LLMHF_INJECTED filtering) discard simulated SendInput targeting their own popups
	// and tray exit menus even when running at Medium integrity or controlled by LocalSystem.
	if app := detectSelfProtectedSecurityApp(hProc, pid); app != "" {
		return SelfProtectedError{App: app, Accepted: accepted}
	}

	if !canHitUIPIWall() {
		return nil
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &tok); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return uipiBlockedError{accepted: accepted}
		}
		return nil
	}
	defer tok.Close()

	targetRID, ok := tokenIntegrityRID(tok)
	if !ok {
		return nil
	}
	selfRID, _ := currentProcessIntegrity()
	if targetRID > selfRID {
		return uipiBlockedError{accepted: accepted}
	}
	return nil
}

func processHasHigherIntegrity(pid uint32, selfRID uint32) bool {
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(hProc)

	var tok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &tok); err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer tok.Close()

	targetRID, ok := tokenIntegrityRID(tok)
	if !ok {
		return false
	}
	return targetRID > selfRID
}

func detectSelfProtectedSecurityApp(hProc windows.Handle, pid uint32) string {
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); err != nil || size == 0 {
		return ""
	}
	exeName := filepath.Base(windows.UTF16ToString(buf[:size]))
	app := securitySuiteDisplayName(exeName)
	if app == "" {
		return ""
	}
	// Only report self-protection when the suite's kernel ObRegisterCallbacks driver
	// actively strips PROCESS_VM_WRITE; if the user disabled self-protection in the
	// security suite's settings, OpenProcess succeeds and normal clicks go through.
	probe, err := windows.OpenProcess(windows.PROCESS_VM_WRITE, false, pid)
	if err == nil {
		_ = windows.CloseHandle(probe)
		return ""
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return app
	}
	return ""
}

func securitySuiteDisplayName(exeName string) string {
	low := strings.ToLower(strings.TrimSpace(exeName))
	switch low {
	case "qqpctray.exe", "qqpcmgr.exe", "qqpcnetflow.exe", "qqpcrealtimespeedup.exe", "qqpcsoftmgr.exe":
		return "腾讯电脑管家"
	case "360tray.exe", "360safe.exe", "zhudongfangyu.exe", "360leakfixer.exe", "360toaster.exe":
		return "360安全卫士"
	case "360sd.exe", "360rp.exe":
		return "360杀毒"
	case "hipstray.exe", "hipsmain.exe", "wsctrl.exe":
		return "火绒安全"
	case "kxetray.exe", "kxescore.exe", "kismain.exe":
		return "金山毒霸"
	}
	if strings.HasPrefix(low, "qmdesktop") && strings.HasSuffix(low, ".exe") {
		return "腾讯电脑管家"
	}
	return ""
}

func windowFromScreenPoint(pt winCursorPoint) uintptr {
	if runtime.GOARCH == "386" {
		// 32-bit stdcall passes an 8-byte POINT struct as two 32-bit stack arguments.
		hwnd, _, _ := procWindowFromPoint.Call(uintptr(uint32(pt.x)), uintptr(uint32(pt.y)))
		return hwnd
	}
	// 64-bit Windows ABI (amd64 / arm64) packs an 8-byte POINT struct into one 64-bit register.
	packed := uintptr(uint32(pt.x)) | (uintptr(uint32(pt.y)) << 32)
	hwnd, _, _ := procWindowFromPoint.Call(packed)
	return hwnd
}
