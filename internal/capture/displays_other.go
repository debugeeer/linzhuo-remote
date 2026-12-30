//go:build !windows && !darwin && !linux

package capture

import "errors"

func SupportsResolutionSwitch() bool { return false }
func ListDisplays() []DisplayInfo    { return nil }
func DisplayBoundsByID(string) (DisplayBounds, bool) {
	return DisplayBounds{}, false
}
func SetDisplayMode(string, DisplayModeSpec) (DisplayModeSpec, error) {
	return DisplayModeSpec{}, errors.New("当前平台不支持远程切换物理分辨率")
}
