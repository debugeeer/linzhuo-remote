//go:build windows

package host

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"lanremote/internal/capture"
)

var querySessionInfo = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

// Prefix of WTSINFOEXW. Its Level1 union contains LARGE_INTEGER fields and
// starts at byte 8 on both 32-bit and 64-bit Windows.
type sessionInfoPrefix struct {
	level     uint32
	_         uint32
	sessionID uint32
	state     uint32
	flags     uint32
}

func readSessionInfo(session uint32) (sessionInfoPrefix, bool) {
	const wtsSessionInfoEx = 25
	var info *sessionInfoPrefix
	var size uint32
	ok, _, _ := querySessionInfo.Call(0, uintptr(session), wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || info == nil {
		return sessionInfoPrefix{}, false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	if uintptr(size) < unsafe.Sizeof(*info) || info.level != 1 || info.sessionID != session {
		return sessionInfoPrefix{}, false
	}
	return *info, true
}

func (s sessionInfoPrefix) allowsApproval(console uint32, owner, user, desktop string) bool {
	const wtsSessionUnlocked = 1
	return console != 0 && console != ^uint32(0) && s.sessionID == console &&
		s.state == windows.WTSActive && s.flags == wtsSessionUnlocked &&
		owner != "" && user == owner && strings.EqualFold(desktop, "Default")
}

// interactiveOwnerDesktop is only for the LocalSystem console agent. Check
// both the session lock and input desktop since UAC can switch to Winlogon
// while the session remains unlocked. Never cache these results across calls.
func interactiveOwnerDesktop() bool {
	// Windows 7 reverses the WTS lock flags. Only the Windows 10+ desktop
	// builds support service approvals.
	if !capture.IsRunningAsSystem() || windows.RtlGetVersion().MajorVersion < 10 {
		return false
	}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
		session == 0 || session == ^uint32(0) || session != windows.WTSGetActiveConsoleSessionId() {
		return false
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	owner, err := pairingOwnerSID(key)
	key.Close()
	if err != nil || owner == "" {
		return false
	}
	var token windows.Token
	if windows.WTSQueryUserToken(session, &token) != nil {
		return false
	}
	defer token.Close()
	if token.IsElevated() {
		return false
	}
	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return false
	}
	info, ok := readSessionInfo(session)
	return ok && info.allowsApproval(windows.WTSGetActiveConsoleSessionId(), owner, user.User.Sid.String(), capture.ActiveInputDesktop())
}
