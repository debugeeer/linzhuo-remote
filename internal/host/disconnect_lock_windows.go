package host

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"lanremote/internal/capture"
)

var requestWorkstationLock = windows.NewLazySystemDLL("user32.dll").NewProc("LockWorkStation")

func canLockOnDisconnect() bool {
	return windows.RtlGetVersion().MajorVersion >= 10 && requestWorkstationLock.Find() == nil
}

// The session number can be reused. Bind the logon SID as well as the user.
type lockConsole struct {
	id          uint32
	user, logon string
}

func lockSessionName(id, class uint32) string {
	var ptr *uint16
	var size uint32
	ok, _, _ := querySessionInfo.Call(0, uintptr(id), uintptr(class),
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || ptr == nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(ptr)))
	if size < 2 || size > 8192 || size%2 != 0 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice(ptr, size/2))
}

func matchesLockUser(account, domain, user string) bool {
	return domain != "" && user != "" && strings.EqualFold(account, domain+`\`+user)
}

// RunAs can place another user's process in the same console session.
func processOwnsLockConsole(id uint32) bool {
	const wtsUserName, wtsDomainName = 5, 7
	var name [512]uint16
	n := uint32(len(name))
	return windows.GetUserNameEx(windows.NameSamCompatible, &name[0], &n) == nil &&
		matchesLockUser(windows.UTF16ToString(name[:]), lockSessionName(id, wtsDomainName), lockSessionName(id, wtsUserName))
}

func currentLockConsole(service bool) (lockConsole, error) {
	var id uint32
	if !canLockOnDisconnect() || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &id) != nil ||
		id == 0 || id == ^uint32(0) || id != windows.WTSGetActiveConsoleSessionId() {
		return lockConsole{}, errors.New("不在当前物理控制台会话")
	}
	token := windows.GetCurrentProcessToken()
	var owner string
	if service {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE)
		if err != nil {
			return lockConsole{}, err
		}
		owner, err = pairingOwnerSID(key)
		key.Close()
		if err != nil || owner == "" {
			return lockConsole{}, errors.New("无法确认登记机主")
		}
		if err := windows.WTSQueryUserToken(id, &token); err != nil {
			return lockConsole{}, err
		}
		defer token.Close()
	} else if !processOwnsLockConsole(id) {
		return lockConsole{}, errors.New("当前进程与控制台登录用户不一致")
	}
	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return lockConsole{}, errors.New("无法确认登录用户")
	}
	sid := user.User.Sid.String()
	if sid == "" || (service && sid != owner) {
		return lockConsole{}, errors.New("当前用户与机主不一致")
	}
	groups, err := token.GetTokenGroups()
	if err == nil && groups != nil {
		const logonID = 0xc0000000 // SE_GROUP_LOGON_ID
		for _, group := range groups.AllGroups() {
			if group.Attributes&logonID == logonID && group.Sid != nil && group.Sid.String() != "" {
				return lockConsole{id: id, user: sid, logon: group.Sid.String()}, nil
			}
		}
	}
	return lockConsole{}, errors.New("无法确认本次登录身份")
}

func bindDisconnectLock(service bool) (func() error, error) {
	target, err := currentLockConsole(service)
	if err != nil {
		return nil, err
	}
	return target.locker(service), nil
}

func (target lockConsole) locker(service bool) func() error {
	return func() error {
		now, err := currentLockConsole(service)
		if err != nil {
			return err
		}
		info, ok := readSessionInfo(target.id)
		if target != now || !ok || info.state != windows.WTSActive {
			return errors.New("原登录会话已失效")
		}
		if info.flags == 0 {
			return nil // already locked
		}
		if !info.allowsApproval(windows.WTSGetActiveConsoleSessionId(), target.user, now.user, capture.ActiveInputDesktop()) {
			return errors.New("当前桌面已切换或不可用")
		}
		if ok, _, err := requestWorkstationLock.Call(); ok == 0 {
			return fmt.Errorf("Windows 未接受锁屏请求: %w", err)
		}
		// LockWorkStation is asynchronous. Keep the controller slot reserved
		// briefly for confirmation, without retrying against a different login.
		for i := 0; i < 20; i++ {
			time.Sleep(50 * time.Millisecond)
			if info, ok := readSessionInfo(target.id); ok && info.flags == 0 {
				return nil
			}
		}
		return errors.New("Windows 尚未确认锁定")
	}
}
