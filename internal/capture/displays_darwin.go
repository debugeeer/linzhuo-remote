//go:build darwin

package capture

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type cgPoint struct{ X, Y float64 }
type cgSize struct{ Width, Height float64 }
type cgRect struct {
	Origin cgPoint
	Size   cgSize
}

type macMultiDisplayAPI struct {
	activeList       func(uint32, *uint32, *uint32) int32
	mainDisplay      func() uint32
	bounds           func(uint32) cgRect
	copyMode         func(uint32) uintptr
	copyAllModes     func(uint32, uintptr) uintptr
	modePixelW       func(uintptr) uint64
	modePixelH       func(uintptr) uint64
	modePointW       func(uintptr) uint64
	modePointH       func(uintptr) uint64
	modeRefresh      func(uintptr) float64
	modeRelease      func(uintptr)
	beginConfig      func(*uintptr) int32
	configMode       func(uintptr, uint32, uintptr, uintptr) int32
	completeConfig   func(uintptr, uint32) int32
	cancelConfig     func(uintptr) int32
	cfArrayCount     func(uintptr) int64
	cfArrayValueAt   func(uintptr, int64) uintptr
	cfRelease        func(uintptr)
}

var loadMacMultiDisplayAPI = sync.OnceValues(func() (*macMultiDisplayAPI, error) {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	api := &macMultiDisplayAPI{}
	cgSyms := map[string]any{
		"CGGetActiveDisplayList":          &api.activeList,
		"CGMainDisplayID":                 &api.mainDisplay,
		"CGDisplayBounds":                 &api.bounds,
		"CGDisplayCopyDisplayMode":        &api.copyMode,
		"CGDisplayCopyAllDisplayModes":    &api.copyAllModes,
		"CGDisplayModeGetPixelWidth":      &api.modePixelW,
		"CGDisplayModeGetPixelHeight":     &api.modePixelH,
		"CGDisplayModeGetWidth":           &api.modePointW,
		"CGDisplayModeGetHeight":          &api.modePointH,
		"CGDisplayModeGetRefreshRate":     &api.modeRefresh,
		"CGDisplayModeRelease":            &api.modeRelease,
		"CGBeginDisplayConfiguration":     &api.beginConfig,
		"CGConfigureDisplayWithDisplayMode": &api.configMode,
		"CGCompleteDisplayConfiguration":  &api.completeConfig,
		"CGCancelDisplayConfiguration":    &api.cancelConfig,
	}
	for name, dst := range cgSyms {
		if sym, err := purego.Dlsym(cg, name); err == nil {
			purego.RegisterFunc(dst, sym)
		}
	}
	cfSyms := map[string]any{
		"CFArrayGetCount":         &api.cfArrayCount,
		"CFArrayGetValueAtIndex":  &api.cfArrayValueAt,
		"CFRelease":               &api.cfRelease,
	}
	for name, dst := range cfSyms {
		if sym, err := purego.Dlsym(cf, name); err == nil {
			purego.RegisterFunc(dst, sym)
		}
	}
	return api, nil
})

// SupportsResolutionSwitch reports that macOS supports session-scoped display
// mode changes via CoreGraphics.
func SupportsResolutionSwitch() bool {
	api, err := loadMacMultiDisplayAPI()
	return err == nil && api != nil && api.beginConfig != nil && api.configMode != nil && api.completeConfig != nil
}

func macOrderedDisplayIDs(api *macMultiDisplayAPI) []uint32 {
	if api == nil || api.activeList == nil {
		return nil
	}
	var ids [16]uint32
	var count uint32
	if api.activeList(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
		if api.mainDisplay != nil {
			if mainID := api.mainDisplay(); mainID != 0 {
				return []uint32{mainID}
			}
		}
		return nil
	}
	list := make([]uint32, 0, count)
	mainID := uint32(0)
	if api.mainDisplay != nil {
		mainID = api.mainDisplay()
	}
	if mainID != 0 {
		list = append(list, mainID)
	}
	for i := uint32(0); i < count; i++ {
		if ids[i] != 0 && ids[i] != mainID {
			list = append(list, ids[i])
		}
	}
	return list
}

// ListDisplays enumerates active macOS displays with CGMainDisplayID at index "0".
func ListDisplays() []DisplayInfo {
	api, err := loadMacMultiDisplayAPI()
	if err != nil || api == nil {
		return nil
	}
	ids := macOrderedDisplayIDs(api)
	if len(ids) == 0 {
		return nil
	}
	mainID := uint32(0)
	if api.mainDisplay != nil {
		mainID = api.mainDisplay()
	}
	out := make([]DisplayInfo, 0, len(ids))
	for idx, did := range ids {
		var rect cgRect
		if api.bounds != nil {
			rect = api.bounds(did)
		}
		w, h, hz := int(math.Round(rect.Size.Width)), int(math.Round(rect.Size.Height)), 60
		scale := 1.0
		if api.copyMode != nil {
			if mode := api.copyMode(did); mode != 0 {
				if api.modePixelW != nil && api.modePixelH != nil {
					pw := int(api.modePixelW(mode))
					ph := int(api.modePixelH(mode))
					if pw > 0 && ph > 0 {
						w, h = pw, ph
					}
				}
				if api.modePointW != nil {
					if ptW := api.modePointW(mode); ptW > 0 && w > 0 {
						scale = float64(w) / float64(ptW)
					}
				}
				if api.modeRefresh != nil {
					if r := int(math.Round(api.modeRefresh(mode))); r >= 24 {
						hz = r
					}
				}
				if api.modeRelease != nil {
					api.modeRelease(mode)
				}
			}
		}
		primary := did == mainID || idx == 0
		label := fmt.Sprintf("显示器 %d", idx+1)
		if primary {
			label += "（主屏）"
		}
		out = append(out, DisplayInfo{
			ID:         strconv.Itoa(idx),
			Name:       label,
			DeviceName: fmt.Sprintf("CGDisplay:%d", did),
			Primary:    primary,
			Left:       int(math.Round(rect.Origin.X)),
			Top:        int(math.Round(rect.Origin.Y)),
			Width:      w,
			Height:     h,
			Hz:         hz,
			Scale:      scale,
			DisplayID:  did,
			Modes:      enumerateMacModes(api, did),
		})
	}
	return out
}

func enumerateMacModes(api *macMultiDisplayAPI, did uint32) []DisplayModeSpec {
	if api == nil || api.copyAllModes == nil || api.cfArrayCount == nil || api.cfArrayValueAt == nil {
		return nil
	}
	arr := api.copyAllModes(did, 0)
	if arr == 0 {
		return nil
	}
	if api.cfRelease != nil {
		defer api.cfRelease(arr)
	}
	n := api.cfArrayCount(arr)
	raw := make([]DisplayModeSpec, 0, n)
	for i := int64(0); i < n; i++ {
		mode := api.cfArrayValueAt(arr, i)
		if mode == 0 {
			continue
		}
		var pw, ph int
		if api.modePixelW != nil && api.modePixelH != nil {
			pw = int(api.modePixelW(mode))
			ph = int(api.modePixelH(mode))
		}
		hz := 60
		if api.modeRefresh != nil {
			if r := int(math.Round(api.modeRefresh(mode))); r >= 24 {
				hz = r
			}
		}
		raw = append(raw, DisplayModeSpec{Width: pw, Height: ph, Hz: hz})
	}
	return FilterDisplayModes(raw)
}

// DisplayBoundsByID returns the CoreGraphics display ID and point bounds for display id.
func DisplayBoundsByID(id string) (DisplayBounds, bool) {
	displays := ListDisplays()
	if len(displays) == 0 {
		return DisplayBounds{}, false
	}
	for _, d := range displays {
		if d.ID == id || (id == "" && d.ID == "0") {
			return DisplayBounds{
				Left:      d.Left,
				Top:       d.Top,
				Width:     d.Width,
				Height:    d.Height,
				DisplayID: d.DisplayID,
			}, true
		}
	}
	return DisplayBounds{}, false
}

// SetDisplayMode applies a session-scoped CoreGraphics display mode (kCGConfigureForSession)
// so logout or restart automatically reverts to system preferences.
func SetDisplayMode(id string, want DisplayModeSpec) (DisplayModeSpec, error) {
	api, err := loadMacMultiDisplayAPI()
	if err != nil || api == nil || api.beginConfig == nil || api.configMode == nil || api.completeConfig == nil {
		return DisplayModeSpec{}, errors.New("当前 macOS 无法调用显示器分辨率配置接口")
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
	prev := DisplayModeSpec{Width: target.Width, Height: target.Height, Hz: target.Hz}
	if target.Width == want.Width && target.Height == want.Height && (want.Hz <= 0 || target.Hz == want.Hz) {
		return prev, nil
	}

	arr := api.copyAllModes(target.DisplayID, 0)
	if arr == 0 {
		return prev, errors.New("无法读取 macOS 显示器支持的模式列表")
	}
	if api.cfRelease != nil {
		defer api.cfRelease(arr)
	}
	var chosen uintptr
	var chosenHz int
	n := api.cfArrayCount(arr)
	for i := int64(0); i < n; i++ {
		mode := api.cfArrayValueAt(arr, i)
		if mode == 0 {
			continue
		}
		pw := int(api.modePixelW(mode))
		ph := int(api.modePixelH(mode))
		if pw != want.Width || ph != want.Height {
			continue
		}
		hz := 60
		if api.modeRefresh != nil {
			if r := int(math.Round(api.modeRefresh(mode))); r >= 24 {
				hz = r
			}
		}
		if want.Hz > 0 && hz == want.Hz {
			chosen = mode
			break
		}
		if chosen == 0 || (hz == 60 && chosenHz != 60) || (chosenHz != 60 && hz > chosenHz && hz <= 144) {
			chosen = mode
			chosenHz = hz
		}
	}
	if chosen == 0 {
		return prev, fmt.Errorf("显示器 %s 不支持 %d×%d 分辨率", target.Name, want.Width, want.Height)
	}

	const kCGConfigureForSession = 1
	var cfg uintptr
	if rc := api.beginConfig(&cfg); rc != 0 || cfg == 0 {
		return prev, fmt.Errorf("无法启动 macOS 显示配置（错误码 %d）", rc)
	}
	if rc := api.configMode(cfg, target.DisplayID, chosen, 0); rc != 0 {
		if api.cancelConfig != nil {
			api.cancelConfig(cfg)
		}
		return prev, fmt.Errorf("配置 macOS 分辨率失败（错误码 %d）", rc)
	}
	if rc := api.completeConfig(cfg, kCGConfigureForSession); rc != 0 {
		if api.cancelConfig != nil {
			api.cancelConfig(cfg)
		}
		return prev, fmt.Errorf("应用 macOS 分辨率失败（错误码 %d）", rc)
	}
	_ = unsafe.Sizeof(cfg)
	return prev, nil
}
