//go:build windows

package host

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TOKEN_ELEVATION_TYPE in winnt.h.
const (
	elevationDefault = 1
	elevationFull    = 2
	elevationLimited = 3
)

var errNeedLimitedToken = errors.New("不能使用机主的提升令牌")

type desktopTokenInfo struct {
	sid           string
	session       uint32
	kind          uint32
	elevationType uint32
	elevated      uint32
	uiAccess      uint32
	admin         bool
}

func validateDesktopToken(token windows.Token, owner string, session uint32, linked bool) (desktopTokenInfo, error) {
	t, err := inspectDesktopToken(token)
	if err != nil {
		return desktopTokenInfo{}, err
	}
	return t, t.validate(owner, session, linked)
}

func (t desktopTokenInfo) validate(owner string, session uint32, linked bool) error {
	if owner == "" || t.sid != owner {
		return errors.New("控制台用户与登记的机主不一致")
	}
	if session == 0 || session == ^uint32(0) || t.session != session || t.kind != windows.TokenPrimary {
		return errors.New("控制台用户令牌类型或会话不匹配")
	}
	if !linked && t.elevated != 0 && t.elevationType == elevationFull {
		return errNeedLimitedToken
	}
	ordinary := t.elevationType == elevationLimited || (!linked && t.elevationType == elevationDefault)
	if !ordinary || t.elevated != 0 || t.admin || t.uiAccess != 0 {
		return errors.New("无法验证机主的普通桌面权限")
	}
	return nil
}

func inspectDesktopToken(token windows.Token) (desktopTokenInfo, error) {
	var t desktopTokenInfo
	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return t, errors.New("无法验证控制台令牌所属用户")
	}
	t.sid = user.User.Sid.String()
	// Token.IsElevated reports false on query failure. Require an explicit
	// answer for every field before treating this as an ordinary desktop.
	for _, field := range []struct {
		class uint32
		value *uint32
	}{
		{windows.TokenSessionId, &t.session},
		{windows.TokenType, &t.kind},
		{windows.TokenElevationType, &t.elevationType},
		{windows.TokenElevation, &t.elevated},
		{windows.TokenUIAccess, &t.uiAccess},
	} {
		var n uint32
		if err := windows.GetTokenInformation(token, field.class, (*byte)(unsafe.Pointer(field.value)), 4, &n); err != nil {
			return t, fmt.Errorf("读取令牌信息 %d 失败: %w", field.class, err)
		}
		if n != 4 {
			return t, errors.New("令牌信息长度异常")
		}
	}
	// CheckTokenMembership expects an impersonation token. Inspect groups
	// on the primary token directly. A filtered Administrators SID must be
	// deny-only, never enabled or capable of being re-enabled.
	groups, err := token.GetTokenGroups()
	if err != nil || groups == nil {
		return t, errors.New("无法确认控制台用户的管理员组权限")
	}
	for _, group := range groups.AllGroups() {
		if group.Sid == nil {
			return t, errors.New("控制台用户组信息无效")
		}
		if group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) && !denyOnlyAdminGroup(group.Attributes) {
			t.admin = true
		}
	}
	return t, nil
}

func denyOnlyAdminGroup(attributes uint32) bool {
	return attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 && attributes&windows.SE_GROUP_ENABLED == 0
}
