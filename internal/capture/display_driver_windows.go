//go:build windows

package capture

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// NVIDIA 616.56 can prevent Windows from activating an otherwise healthy
// virtual monitor after boot (NVIDIA issue 6674464).
func AffectedVirtualDisplayDriver(summary string) bool {
	for _, device := range strings.Split(summary, ", ") {
		label, version, _ := strings.Cut(device, "=")
		if strings.HasPrefix(strings.ToUpper(label), "NVIDIA ") && version == "32.0.16.1656" {
			return true
		}
	}
	return false
}

// DisplayDriverSummary identifies driver regressions separately from VDD
// versions. Never log hardware instance IDs or per-user information.
func DisplayDriverSummary() string {
	guid, err := windows.GUIDFromString("{4d36e968-e325-11ce-bfc1-08002be10318}")
	if err != nil {
		return "unavailable"
	}
	devices, err := windows.SetupDiGetClassDevsEx(&guid, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return "unavailable"
	}
	defer devices.Close()
	var data []string
	for i := 0; i < 32; i++ {
		dev, e := devices.EnumDeviceInfo(i)
		if e != nil {
			break
		}
		name, e := devices.DeviceRegistryProperty(dev, windows.SPDRP_DEVICEDESC)
		if e != nil {
			continue
		}
		driver, e := devices.DeviceRegistryProperty(dev, windows.SPDRP_DRIVER)
		if e != nil {
			continue
		}
		version := displayDriverVersion(guid, driver)
		if version != "" {
			data = append(data, fmt.Sprintf("%v=%s", name, version))
		}
	}
	return strings.Join(data, ", ")
}

func displayDriverVersion(guid windows.GUID, driver any) string {
	sub, ok := driver.(string)
	if !ok || !strings.HasPrefix(strings.ToLower(sub), strings.ToLower(guid.String())+"\\") {
		return ""
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, "SYSTEM\\CurrentControlSet\\Control\\Class\\"+sub, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	version, _, _ := key.GetStringValue("DriverVersion")
	return version
}
