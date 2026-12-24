package capture

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A read-only preflight avoids another download or a risky ADD after
// the fallback was consumed. A read failure must not authorize a probe.
func headlessActionAvailable(action string) bool {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, headlessConfigPath+"\\Boot-"+action, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		key.Close()
	}
	return errors.Is(err, registry.ErrNotExist)
}

// RegCreateKeyEx returns REG_CREATED_NEW_KEY atomically. Volatile keys
// survive agent/service restarts, and disappear when the hive is unloaded.
func claimHeadlessBootAction(action string) (bool, error) {
	if action != "install-vdd" && action != "reset-nvidia" && action != "recover-vdd" {
		return false, errors.New("unknown headless action")
	}
	parent, err := registry.OpenKey(registry.LOCAL_MACHINE, headlessConfigPath, registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
	if err != nil {
		return false, err
	}
	defer parent.Close()
	name, err := windows.UTF16PtrFromString("Boot-" + action)
	if err != nil {
		return false, err
	}
	var key windows.Handle
	var disposition uint32
	const volatile = 1
	const created = 1
	r, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW").Call(uintptr(parent),
		uintptr(unsafe.Pointer(name)), 0, 0, volatile, uintptr(registry.QUERY_VALUE|registry.WOW64_64KEY), 0,
		uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disposition)))
	if r != 0 {
		return false, syscall.Errno(r)
	}
	registry.Key(key).Close()
	return disposition == created, nil
}

func headlessConsole(d DesktopDiag) bool {
	if !d.HasSessionIDs || d.SessionID == 0 || d.SessionID != d.ConsoleSessionID || d.RemoteSession || d.Disconnected ||
		!strings.EqualFold(d.WinStation, "Console") || len(d.WTSSessions) != 1 {
		return false
	}
	if d.ConnectState != "active" && d.ConnectState != "connected" {
		return false
	}
	return strings.EqualFold(d.DesktopName, "Default") || strings.EqualFold(d.DesktopName, "Winlogon")
}

// A simulated NVIDIA output can be marked attached at 60 Hz and still
// have no child device. Any attached monitor, including another IDD, wins.
func noAttachedMonitors() bool {
	if !headlessConsole(DesktopDiagnostics()) {
		return false
	}
	empty := false
	withActiveInputDesktop(func() {
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			var dev, child displayDeviceW
			dev.cb = uint32(unsafe.Sizeof(dev))
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				empty = i > 0
				return
			}
			child.cb = uint32(unsafe.Sizeof(child))
			if ok, _, _ := captureDisplayDevice.Call(uintptr(unsafe.Pointer(&dev.deviceName[0])), 0, uintptr(unsafe.Pointer(&child)), 1); ok != 0 {
				return
			}
		}
	})
	return empty
}

type headlessHardware struct {
	gpu      string
	vdd      string
	affected bool
}

// Read the driver version and the instance from the same present device.
// Never restart a device selected by a name alone, an externally supplied
// instance ID, or a list of matches. Multiple NVIDIA GPUs are unsupported.
func headlessAdapters() (headlessHardware, error) {
	var hw headlessHardware
	g, err := windows.GUIDFromString("{4d36e968-e325-11ce-bfc1-08002be10318}")
	if err != nil {
		return hw, err
	}
	list, err := windows.SetupDiGetClassDevsEx(&g, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return hw, err
	}
	defer list.Close()
	for i := 0; i < 64; i++ {
		dev, e := list.EnumDeviceInfo(i)
		if errors.Is(e, windows.ERROR_NO_MORE_ITEMS) {
			return hw, nil
		}
		if e != nil {
			return hw, e
		}
		id, e := list.DeviceInstanceID(dev)
		if e != nil || id == "" || dev.ClassGUID != g {
			return hw, errors.New("invalid display device")
		}
		desc, e := list.DeviceRegistryProperty(dev, windows.SPDRP_DEVICEDESC)
		if e != nil {
			return hw, e
		}
		upper := strings.ToUpper(id)
		switch {
		case strings.HasPrefix(upper, "PCI\\VEN_10DE&"):
			if hw.gpu != "" {
				return hw, errors.New("multiple NVIDIA adapters")
			}
			driver, e := list.DeviceRegistryProperty(dev, windows.SPDRP_DRIVER)
			if e != nil {
				return hw, e
			}
			version := displayDriverVersion(g, driver)
			if version == "" {
				return hw, errors.New("NVIDIA driver version unavailable")
			}
			hw.gpu = id
			hw.affected = AffectedVirtualDisplayDriver(fmt.Sprintf("%v=%s", desc, version))
		case desc == vddAdapterName && !strings.HasPrefix(upper, "PCI\\"):
			if hw.vdd != "" {
				return hw, errors.New("multiple virtual adapters")
			}
			hw.vdd = id
		}
	}
	return hw, errors.New("incomplete display enumeration")
}

func restartHeadlessDevice(ctx context.Context, expected headlessHardware, kind string) error {
	if !HeadlessRecoveryEnabled() || !IsRunningAsSystem() || !noAttachedMonitors() {
		return errors.New("display or session changed")
	}
	current, err := headlessAdapters()
	if err != nil || current != expected || !current.affected || current.vdd == "" || current.gpu == "" {
		return errors.New("display adapter selection changed")
	}
	if _, active := resolveDXGITarget("0"); active {
		return errors.New("an output already exists")
	}
	id := current.gpu
	switch kind {
	case "reset-nvidia":
	case "recover-vdd":
		id = current.vdd
	default:
		return errors.New("unsupported recovery action")
	}
	path, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	claimed, err := claimHeadlessBootAction(kind)
	if err != nil {
		return err
	}
	if !claimed {
		return errors.New("already attempted this boot")
	}
	log.Printf("[headless] %s 开始，当前启动周期限一次", kind)
	// Once Windows has accepted the local PnP operation, a viewer closing
	// must not interrupt re-enumeration. No /force, /reboot or disable step.
	action, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(action, filepath.Join(path, "pnputil.exe"), "/restart-device", id)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	err = cmd.Run()
	log.Printf("[headless] %s 完成 result=%v", kind, err)
	return err
}
