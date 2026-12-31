//go:build !windows && !darwin && !linux

package host

import "errors"

func enumerateDesktopWindows() ([]rawDesktopWindow, error) {
	return nil, errors.New("当前平台暂不支持窗口枚举")
}

func focusDesktopWindow(string) error {
	return errors.New("当前平台暂不支持窗口聚焦")
}
