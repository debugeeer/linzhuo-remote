//go:build windows

package capture

import (
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Read only the machine-wide, administrator-writable view. Neither a user
// profile nor an existing driver or service implies consent to reset a GPU.
const (
	headlessConfigPath = "SOFTWARE\\Linzhuo"
	headlessConfigName = "HeadlessRecovery"
)

// SupportsHeadlessRecovery excludes x64 applications emulated on ARM.
func SupportsHeadlessRecovery() bool {
	const amd64 = 0x8664
	var process, native uint16
	return runtime.GOARCH == "amd64" &&
		windows.IsWow64Process2(windows.CurrentProcess(), &process, &native) == nil && native == amd64
}

func headlessOptedIn(value uint64, kind uint32, err error) bool {
	return err == nil && kind == registry.DWORD && value == 1
}

// HeadlessRecoveryEnabled reads the latest choice so disabling it also
// prevents future attempts by a service that has not restarted.
func HeadlessRecoveryEnabled() bool {
	if !SupportsHeadlessRecovery() {
		return false
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, headlessConfigPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer key.Close()
	return headlessOptedIn(key.GetIntegerValue(headlessConfigName))
}

// SetHeadlessRecoveryEnabled is called only by a confirmed local admin action.
func SetHeadlessRecoveryEnabled(enabled bool) error {
	if !SupportsHeadlessRecovery() || !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("更改无屏自动恢复设置需要本机 Windows x64 管理员授权")
	}
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, headlessConfigPath, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	var value uint32
	if enabled {
		value = 1
	}
	return key.SetDWordValue(headlessConfigName, value)
}
