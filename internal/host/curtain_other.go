//go:build !windows && !linux && (!darwin || !cgo)

package host

import "errors"

func curtainSupported() bool { return false }
func prepareCurtain(bool, inputDevice) (curtainPlatform, error) {
	return curtainPlatform{}, errors.New("当前平台不支持现场遮挡")
}
