//go:build windows

package capture

import (
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dxgiDLL              = windows.NewLazySystemDLL("dxgi.dll")
	createDXGIFactory1Fn = dxgiDLL.NewProc("CreateDXGIFactory1")
)

// IID_IDXGIFactory1 = {770aae78-f26f-4dba-a829-253c83d1b387}
var iidIDXGIFactory1 = windows.GUID{
	Data1: 0x770aae78,
	Data2: 0xf26f,
	Data3: 0x4dba,
	Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87},
}

const (
	dxgiAdapterFlagSoftware = 2

	// COM vtable slots (verified against Windows SDK dxgi.h):
	// IUnknown: Release = 2
	// IDXGIFactory1: EnumAdapters1 = 12
	// IDXGIAdapter1: EnumOutputs = 7, GetDesc1 = 10
	// IDXGIOutput: GetDesc = 7
	comSlotRelease       = 2
	factorySlotEnumAdpt1 = 12
	adapterSlotEnumOut   = 7
	adapterSlotGetDesc1  = 10
	outputSlotGetDesc    = 7
)

type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuidLow        uint32
	AdapterLuidHigh       int32
	Flags                 uint32
}

type dxgiRect struct {
	Left, Top, Right, Bottom int32
}

type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates dxgiRect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            uintptr
}

type comVtbl [32]uintptr

type comObj struct {
	vtbl *comVtbl
}

func (o *comObj) ptr() uintptr {
	return uintptr(unsafe.Pointer(o))
}

func (o *comObj) release() {
	if o == nil || o.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtbl[comSlotRelease], o.ptr())
}

// EnumerateDXGIAdapters inspects every DXGI adapter and attached output visible
// on the active Windows input desktop. Adapter indices match FFmpeg's
// `-init_hw_device d3d11va=dda:<index>` enumeration 1:1, allowing ddagrab to
// capture Indirect Display Drivers (Parsec VDD, GameViewer/UU, hybrid GPUs)
// that Windows exposes on secondary DXGI adapters rather than Adapter 0.
func EnumerateDXGIAdapters() []DXGIAdapterInfo {
	if createDXGIFactory1Fn.Find() != nil {
		return nil
	}
	var result []DXGIAdapterInfo
	withActiveInputDesktop(func() {
		var factory *comObj
		hr, _, _ := createDXGIFactory1Fn.Call(
			uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
			uintptr(unsafe.Pointer(&factory)),
		)
		if int32(hr) < 0 || factory == nil || factory.vtbl == nil {
			return
		}
		defer factory.release()

		enumAdapters1 := factory.vtbl[factorySlotEnumAdpt1]
		for a := uintptr(0); a < 64; a++ {
			var adapter *comObj
			hrA, _, _ := syscall.SyscallN(enumAdapters1, factory.ptr(), a, uintptr(unsafe.Pointer(&adapter)))
			if int32(hrA) < 0 || adapter == nil || adapter.vtbl == nil {
				break
			}
			info := inspectDXGIAdapter(int(a), adapter)
			adapter.release()
			result = append(result, info)
		}
	})
	return result
}

func inspectDXGIAdapter(adapterIndex int, adapter *comObj) DXGIAdapterInfo {
	var desc dxgiAdapterDesc1
	_, _, _ = syscall.SyscallN(adapter.vtbl[adapterSlotGetDesc1], adapter.ptr(), uintptr(unsafe.Pointer(&desc)))

	name := strings.TrimSpace(windows.UTF16ToString(desc.Description[:]))
	software := desc.Flags&dxgiAdapterFlagSoftware != 0 || desc.VendorID == 0x1414
	info := DXGIAdapterInfo{
		Index:    adapterIndex,
		Name:     name,
		VendorID: desc.VendorID,
		Software: software,
	}

	enumOutputs := adapter.vtbl[adapterSlotEnumOut]
	for o := uintptr(0); o < 32; o++ {
		var output *comObj
		hrO, _, _ := syscall.SyscallN(enumOutputs, adapter.ptr(), o, uintptr(unsafe.Pointer(&output)))
		if int32(hrO) < 0 || output == nil || output.vtbl == nil {
			break
		}
		var odesc dxgiOutputDesc
		hrD, _, _ := syscall.SyscallN(output.vtbl[outputSlotGetDesc], output.ptr(), uintptr(unsafe.Pointer(&odesc)))
		output.release()
		if int32(hrD) < 0 {
			continue
		}
		devName := strings.TrimSpace(windows.UTF16ToString(odesc.DeviceName[:]))
		physW, physH := physicalModeForDevice(devName)
		if physW <= 0 || physH <= 0 {
			physW = int(odesc.DesktopCoordinates.Right - odesc.DesktopCoordinates.Left)
			physH = int(odesc.DesktopCoordinates.Bottom - odesc.DesktopCoordinates.Top)
		}
		info.Outputs = append(info.Outputs, DXGIOutputInfo{
			AdapterIndex: adapterIndex,
			OutputIndex:  int(o),
			AdapterName:  name,
			DeviceName:   devName,
			VendorID:     desc.VendorID,
			Software:     software,
			Attached:     odesc.AttachedToDesktop != 0,
			Left:         int(odesc.DesktopCoordinates.Left),
			Top:          int(odesc.DesktopCoordinates.Top),
			Right:        int(odesc.DesktopCoordinates.Right),
			Bottom:       int(odesc.DesktopCoordinates.Bottom),
			Width:        physW,
			Height:       physH,
		})
	}
	return info
}

func physicalModeForDevice(deviceName string) (int, int) {
	if deviceName == "" {
		return 0, 0
	}
	devPtr, err := windows.UTF16PtrFromString(deviceName)
	if err != nil {
		return 0, 0
	}
	const enumCurrentSettings = 0xffffffff
	var mode displayMode
	mode.size = uint16(unsafe.Sizeof(mode))
	if ok, _, _ := captureDisplayMode.Call(uintptr(unsafe.Pointer(devPtr)), enumCurrentSettings, uintptr(unsafe.Pointer(&mode))); ok != 0 {
		if mode.width >= 2 && mode.height >= 2 {
			return int(mode.width) &^ 1, int(mode.height) &^ 1
		}
	}
	return 0, 0
}

// EnumerateDXGIOutputs returns a flattened list of every DXGI output across all
// DXGI adapters on the active Windows input desktop.
func EnumerateDXGIOutputs() []DXGIOutputInfo {
	adapters := EnumerateDXGIAdapters()
	var outputs []DXGIOutputInfo
	for _, a := range adapters {
		outputs = append(outputs, a.Outputs...)
	}
	return outputs
}

// resolveDXGITarget finds the DXGI adapter index and output index for the
// requested logical display ("0" = primary).
func resolveDXGITarget(display string) (DXGIOutputInfo, bool) {
	return selectDXGIOutput(EnumerateDXGIOutputs(), display)
}

// A headless console can report a 60 Hz primary mode without a monitor.
// DDA can then wait indefinitely for a presentation that never arrives.
func noMonitorChild(name string) bool {
	if name == "" {
		return false
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	var child displayDeviceW
	child.cb = uint32(unsafe.Sizeof(child))
	ok, _, _ := captureDisplayDevice.Call(uintptr(unsafe.Pointer(ptr)), 0, uintptr(unsafe.Pointer(&child)), 1)
	return ok == 0
}
