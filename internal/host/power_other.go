//go:build !windows && !darwin && !linux

package host

import "errors"

func systemActionsPlatformSupported() bool { return false }

func platformLockWorkstation(bool) error {
	return errors.New("当前系统不支持远程锁屏")
}

func platformReboot() error {
	return errors.New("当前系统不支持远程重启")
}

func platformShutdown() error {
	return errors.New("当前系统不支持远程关机")
}
