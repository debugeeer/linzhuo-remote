//go:build !windows

package kvm

import "errors"

// ErrHookUnsupported indicates that global KVM controller hooks are not
// implemented on this operating system (receiving KVM input is still supported).
var ErrHookUnsupported = errors.New("borderless kvm controller hooks are only supported on Windows")

// ControllerHookSupported reports whether this platform can act as a KVM controller.
func ControllerHookSupported() bool { return false }

// StartInputHook always returns ErrHookUnsupported on non-Windows platforms.
func StartInputHook(_ HookCallbacks) (InputHook, error) {
	return nil, ErrHookUnsupported
}
