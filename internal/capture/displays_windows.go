//go:build windows

package capture

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var captureChangeDisplayEx = captureUser32.NewProc("ChangeDisplaySettingsExW")

// devModeW matches the Win32 DEVMODEW structure with explicit fields needed for
// reading and switching display resolution and refresh frequency.
type devModeW struct {
	deviceName       [32]uint16
	specVersion      uint16
	driverVersion    uint16
	size             uint16
	driverExtra      uint16
	fields           uint32
	posX             int32
	posY             int32
	orientation      uint32
	fixedOutput      uint32
	color            int16
	duplex           int16
	yResolution      int16
	ttOption         int16
	collate          int16
	formName         [32]uint16
	logPixels        uint16
	bitsPerPixel     uint32
	pelsWidth        uint32
	pelsHeight       uint32
	displayFlags     uint32
	displayFrequency uint32
	icmMethod        uint32
	icmIntent        uint32
	mediaType        uint32
	ditherType       uint32
	reserved1        uint32
	reserved2        uint32
	panningWidth     uint32
	panningHeight    uint32
}

const (
	dmPelsWidth        = 0x00080000
	dmPelsHeight       = 0x00100000
	dmDisplayFrequency = 0x00400000
	cdsTest            = 0x00000002
	dispChangeSuccess  = 0

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

// SupportsResolutionSwitch reports that Windows supports temporary physical
// display resolution switching with automatic rollback on disconnect.
func SupportsResolutionSwitch() bool {
	return captureChangeDisplayEx.Find() == nil
}

// ListDisplays enumerates active Windows displays in the exact order used by
// capture.Config.Display ("0" = primary hardware display).
func ListDisplays() []DisplayInfo {
	adapters := EnumerateDXGIAdapters()
	var outputs []DXGIOutputInfo
	for _, a := range adapters {
		outputs = append(outputs, a.Outputs...)
	}
	ordered := OrderDXGIOutputs(outputs)

	if len(ordered) == 0 {
		// Fallback to Win32 EnumDisplayDevicesW when DXGI returns no outputs.
		return listDisplaysWin32Fallback()
	}

	displays := make([]DisplayInfo, 0, len(ordered))
	for i, o := range ordered {
		cur, ok := queryCurrentDevMode(o.DeviceName)
		w, h, hz := o.Width, o.Height, 60
		if ok && cur.pelsWidth >= 2 && cur.pelsHeight >= 2 {
			w = int(cur.pelsWidth)
			h = int(cur.pelsHeight)
			if cur.displayFrequency >= 24 {
				hz = int(cur.displayFrequency)
			}
		}
		if w <= 0 || h <= 0 {
			w = o.Right - o.Left
			h = o.Bottom - o.Top
		}
		primary := o.Left == 0 && o.Top == 0
		label := fmt.Sprintf("显示器 %d", i+1)
		if primary {
			label += "（主屏）"
		}
		scale := 1.0
		logicalW := o.Right - o.Left
		if logicalW > 0 && w > 0 {
			ratio := float64(w) / float64(logicalW)
			if ratio >= 0.95 && ratio <= 4.0 {
				scale = ratio
			}
		}
		displays = append(displays, DisplayInfo{
			ID:         strconv.Itoa(i),
			Name:       label,
			DeviceName: o.DeviceName,
			Primary:    primary,
			Left:       o.Left,
			Top:        o.Top,
			Width:      w,
			Height:     h,
			Hz:         hz,
			Scale:      scale,
			Modes:      enumerateDeviceModes(o.DeviceName),
		})
	}
	return displays
}

func listDisplaysWin32Fallback() []DisplayInfo {
	const displayDeviceActive = 0x00000001
	const displayDevicePrimary = 0x00000004
	var displays []DisplayInfo
	withActiveInputDesktop(func() {
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if dev.stateFlags&displayDeviceActive == 0 {
				continue
			}
			name := strings.TrimSpace(windows.UTF16ToString(dev.deviceName[:]))
			cur, okMode := queryCurrentDevMode(name)
			if !okMode || cur.pelsWidth < 2 || cur.pelsHeight < 2 {
				continue
			}
			primary := dev.stateFlags&displayDevicePrimary != 0
			idx := len(displays)
			label := fmt.Sprintf("显示器 %d", idx+1)
			if primary {
				label += "（主屏）"
			}
			hz := int(cur.displayFrequency)
			if hz < 24 {
				hz = 60
			}
			displays = append(displays, DisplayInfo{
				ID:         strconv.Itoa(idx),
				Name:       label,
				DeviceName: name,
				Primary:    primary,
				Left:       int(cur.posX),
				Top:        int(cur.posY),
				Width:      int(cur.pelsWidth),
				Height:     int(cur.pelsHeight),
				Hz:         hz,
				Scale:      1.0,
				Modes:      enumerateDeviceModes(name),
			})
		}
	})
	return displays
}

// DisplayBoundsByID returns the desktop coordinate rectangle and virtual screen
// bounds for display id ("0", "1", ...).
func DisplayBoundsByID(id string) (DisplayBounds, bool) {
	displays := ListDisplays()
	if len(displays) == 0 {
		return DisplayBounds{}, false
	}
	target := displays[0]
	found := false
	for _, d := range displays {
		if d.ID == id {
			target = d
			found = true
			break
		}
	}
	if !found && id != "" && id != "0" {
		return DisplayBounds{}, false
	}
	// Resolve logical desktop coordinates from DXGI output rect if available.
	w, h := target.Width, target.Height
	left, top := target.Left, target.Top
	adapters := EnumerateDXGIAdapters()
	var outputs []DXGIOutputInfo
	for _, a := range adapters {
		outputs = append(outputs, a.Outputs...)
	}
	if out, ok := selectDXGIOutput(outputs, target.ID); ok {
		if out.Right > out.Left && out.Bottom > out.Top {
			left, top = out.Left, out.Top
			w, h = out.Right-out.Left, out.Bottom-out.Top
		}
	}
	var vLeft, vTop, vWidth, vHeight int
	withActiveInputDesktop(func() {
		vl, _, _ := captureMonitorCount.Call(smXVirtualScreen)
		vt, _, _ := captureMonitorCount.Call(smYVirtualScreen)
		vw, _, _ := captureMonitorCount.Call(smCXVirtualScreen)
		vh, _, _ := captureMonitorCount.Call(smCYVirtualScreen)
		vLeft = int(int32(vl))
		vTop = int(int32(vt))
		vWidth = int(int32(vw))
		vHeight = int(int32(vh))
	})
	if vWidth <= 0 || vHeight <= 0 {
		vLeft, vTop, vWidth, vHeight = left, top, w, h
	}
	return DisplayBounds{
		Left:          left,
		Top:           top,
		Width:         w,
		Height:        h,
		VirtualLeft:   vLeft,
		VirtualTop:    vTop,
		VirtualWidth:  vWidth,
		VirtualHeight: vHeight,
	}, true
}

func queryCurrentDevMode(deviceName string) (devModeW, bool) {
	const enumCurrentSettings = 0xffffffff
	var mode devModeW
	var ok bool
	withActiveInputDesktop(func() {
		var namePtr uintptr
		if deviceName != "" {
			if p, err := windows.UTF16PtrFromString(deviceName); err == nil {
				namePtr = uintptr(unsafe.Pointer(p))
			}
		}
		mode.size = uint16(unsafe.Sizeof(mode))
		r, _, _ := captureDisplayMode.Call(namePtr, enumCurrentSettings, uintptr(unsafe.Pointer(&mode)))
		ok = r != 0
	})
	return mode, ok
}

func enumerateDeviceModes(deviceName string) []DisplayModeSpec {
	var raw []DisplayModeSpec
	withActiveInputDesktop(func() {
		var namePtr uintptr
		if deviceName != "" {
			if p, err := windows.UTF16PtrFromString(deviceName); err == nil {
				namePtr = uintptr(unsafe.Pointer(p))
			}
		}
		for i := uintptr(0); i < 1024; i++ {
			var dm devModeW
			dm.size = uint16(unsafe.Sizeof(dm))
			r, _, _ := captureDisplayMode.Call(namePtr, i, uintptr(unsafe.Pointer(&dm)))
			if r == 0 {
				break
			}
			if dm.bitsPerPixel > 0 && dm.bitsPerPixel < 24 {
				continue
			}
			raw = append(raw, DisplayModeSpec{
				Width:  int(dm.pelsWidth),
				Height: int(dm.pelsHeight),
				Hz:     int(dm.displayFrequency),
			})
		}
	})
	return FilterDisplayModes(raw)
}

// SetDisplayMode switches display id to a supported resolution/Hz mode dynamically
// (without writing CDS_UPDATEREGISTRY) and returns the previous mode.
func SetDisplayMode(id string, want DisplayModeSpec) (DisplayModeSpec, error) {
	if !SupportsResolutionSwitch() {
		return DisplayModeSpec{}, errors.New("当前系统不支持远程切换显示器分辨率")
	}
	if want.Width < 800 || want.Height < 600 || want.Width%2 != 0 || want.Height%2 != 0 {
		return DisplayModeSpec{}, errors.New("请求的分辨率不受支持")
	}
	displays := ListDisplays()
	var target *DisplayInfo
	for i := range displays {
		if displays[i].ID == id {
			target = &displays[i]
			break
		}
	}
	if target == nil {
		return DisplayModeSpec{}, fmt.Errorf("未找到显示器 %q", id)
	}
	cur, ok := queryCurrentDevMode(target.DeviceName)
	if !ok || cur.pelsWidth < 2 || cur.pelsHeight < 2 {
		return DisplayModeSpec{}, errors.New("无法读取当前显示器的显示模式")
	}
	prev := DisplayModeSpec{
		Width:  int(cur.pelsWidth),
		Height: int(cur.pelsHeight),
		Hz:     int(cur.displayFrequency),
	}
	if prev.Hz < 24 {
		prev.Hz = 60
	}

	// Match against an actually enumerated mode on this display so we never apply
	// an unsupported timing.
	matched := findSupportedMode(target.DeviceName, want)
	if matched == nil {
		return prev, fmt.Errorf("显示器 %s 不支持 %d×%d 分辨率", target.Name, want.Width, want.Height)
	}
	if int(cur.pelsWidth) == int(matched.pelsWidth) &&
		int(cur.pelsHeight) == int(matched.pelsHeight) &&
		(want.Hz <= 0 || int(cur.displayFrequency) == int(matched.displayFrequency)) {
		return prev, nil
	}

	var applyErr error
	withActiveInputDesktop(func() {
		namePtr, err := windows.UTF16PtrFromString(target.DeviceName)
		if err != nil {
			applyErr = err
			return
		}
		dm := *matched
		dm.size = uint16(unsafe.Sizeof(dm))
		dm.fields = dmPelsWidth | dmPelsHeight | dmDisplayFrequency

		// Dry-run validate with CDS_TEST first.
		testRes, _, _ := captureChangeDisplayEx.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&dm)),
			0,
			cdsTest,
			0,
		)
		if int32(testRes) != dispChangeSuccess {
			applyErr = fmt.Errorf("Windows 拒绝了 %d×%d@%dHz 显示模式（错误码 %d）", dm.pelsWidth, dm.pelsHeight, dm.displayFrequency, int32(testRes))
			return
		}
		// Apply dynamically (flags = 0, no CDS_UPDATEREGISTRY) so a sudden reboot
		// never leaves a temporary resolution stuck permanently.
		res, _, _ := captureChangeDisplayEx.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&dm)),
			0,
			0,
			0,
		)
		if int32(res) != dispChangeSuccess {
			applyErr = fmt.Errorf("切换显示器分辨率失败（错误码 %d）", int32(res))
		}
	})
	return prev, applyErr
}

func findSupportedMode(deviceName string, want DisplayModeSpec) *devModeW {
	var best *devModeW
	withActiveInputDesktop(func() {
		var namePtr uintptr
		if deviceName != "" {
			if p, err := windows.UTF16PtrFromString(deviceName); err == nil {
				namePtr = uintptr(unsafe.Pointer(p))
			}
		}
		for i := uintptr(0); i < 1024; i++ {
			var dm devModeW
			dm.size = uint16(unsafe.Sizeof(dm))
			r, _, _ := captureDisplayMode.Call(namePtr, i, uintptr(unsafe.Pointer(&dm)))
			if r == 0 {
				break
			}
			if dm.bitsPerPixel > 0 && dm.bitsPerPixel < 24 {
				continue
			}
			if int(dm.pelsWidth) != want.Width || int(dm.pelsHeight) != want.Height {
				continue
			}
			if want.Hz > 0 && int(dm.displayFrequency) == want.Hz {
				copyDM := dm
				best = &copyDM
				return
			}
			if best == nil ||
				(dm.displayFrequency == 60 && best.displayFrequency != 60) ||
				(best.displayFrequency != 60 && dm.displayFrequency > best.displayFrequency && dm.displayFrequency <= 144) {
				copyDM := dm
				best = &copyDM
			}
		}
	})
	return best
}
