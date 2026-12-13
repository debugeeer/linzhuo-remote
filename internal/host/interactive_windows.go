//go:build windows

package host

import (
	"errors"
	"fmt"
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

func checkInteractiveOwnerDesktop() error {
	token, err := openInteractiveOwnerToken()
	if err == nil {
		token.Close()
	}
	return err
}

// Only the LocalSystem console agent can open the owner's ordinary desktop.
// Return the exact token checked for this launch. Never cache it or reuse a
// pre-consent result after the account, console or input desktop may change.
func openInteractiveOwnerToken() (windows.Token, error) {
	// Windows 7 reverses the WTS lock flags. Only the Windows 10+ desktop
	// builds support service approvals.
	if !capture.IsRunningAsSystem() || windows.RtlGetVersion().MajorVersion < 10 {
		return 0, errors.New("本机确认需要 Windows 10 或更高版本的系统代理")
	}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
		session == 0 || session == ^uint32(0) || session != windows.WTSGetActiveConsoleSessionId() {
		return 0, errors.New("系统代理不在当前物理控制台会话")
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return 0, fmt.Errorf("读取服务配置失败: %w", err)
	}
	owner, err := pairingOwnerSID(key)
	key.Close()
	if err != nil || owner == "" {
		return 0, errors.New("无法读取登记的机主身份，请机主修复无人值守服务")
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(session, &token); err != nil {
		return 0, fmt.Errorf("查询控制台用户令牌失败: %w", err)
	}
	// A split administrator account may have a linked, non-elevated
	// primary token. Never request the elevated half or launch it.
	user, err := validateDesktopToken(token, owner, session, false)
	if errors.Is(err, errNeedLimitedToken) {
		limited, linkErr := token.GetLinkedToken()
		token.Close()
		if linkErr != nil {
			return 0, fmt.Errorf("无法取得机主的受限令牌: %w", linkErr)
		}
		token = limited
		user, err = validateDesktopToken(token, owner, session, true)
	}
	if err != nil {
		token.Close()
		return 0, err
	}
	// UAC can switch to Winlogon while the session remains unlocked.
	info, ok := readSessionInfo(session)
	if !ok || !info.allowsApproval(windows.WTSGetActiveConsoleSessionId(), owner, user.sid, capture.ActiveInputDesktop()) {
		token.Close()
		if !ok {
			return 0, errors.New("无法读取 Windows 控制台状态")
		}
		return 0, errors.New("控制台未解锁、会话已切换或当前处于安全桌面")
	}
	return token, nil
}
