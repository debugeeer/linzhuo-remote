//go:build !windows && !linux

package host

import "errors"

func canLockOnDisconnect() bool { return false }

func bindDisconnectLock(bool) (func() error, error) {
	return nil, errors.New("当前平台不支持断开锁屏")
}
