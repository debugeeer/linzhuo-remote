//go:build windows

package input

import (
	"errors"
	"os"
	"runtime"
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
	procGetAncestor              = cursorU32.NewProc("GetAncestor")
	procGetWindowThreadProcessId = cursorU32.NewProc("GetWindowThreadProcessId")

	selfIntegrityOnce sync.Once
	selfIntegrityRID  uint32
	selfHasUIAccess   bool
)

// uipiAcceptedError indicates SendInput succeeded at the OS mouse-state level,
// so Controller must track the button transition for future release, while
// win32k silently dropped delivery to the elevated window under the cursor.
type uipiAcceptedError struct{}

func (uipiAcceptedError) Error() string           { return ErrUIPIBlocked.Error() }
func (uipiAcceptedError) Unwrap() error           { return ErrUIPIBlocked }
func (uipiAcceptedError) uipiInputAccepted() bool { return true }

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

func isCursorOverHigherIntegrityWindow() bool {
	if !canHitUIPIWall() {
		return false
	}
	if procGetCursorPos.Find() != nil || procWindowFromPoint.Find() != nil || procGetWindowThreadProcessId.Find() != nil {
		return false
	}
	var pt winCursorPoint
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return false
	}
	hwnd := windowFromScreenPoint(pt)
	if hwnd == 0 {
		return false
	}
	if procGetAncestor.Find() == nil {
		if root, _, _ := procGetAncestor.Call(hwnd, gaRootWindow); root != 0 {
			hwnd = root
		}
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid == uint32(os.Getpid()) {
		return false
	}
	selfRID, _ := currentProcessIntegrity()
	return processHasHigherIntegrity(pid, selfRID)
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

func processHasHigherIntegrity(pid uint32, selfRID uint32) bool {
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		// Protected / System processes reject even PROCESS_QUERY_LIMITED_INFORMATION from Medium integrity.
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
