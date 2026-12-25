package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
)

type DesktopNetworkSettings struct {
	Scope pairing.NetworkScope `json:"scope"`
	CIDRs []netip.Prefix       `json:"cidrs,omitempty"`
}

func validateDesktopNetwork(settings DesktopNetworkSettings) (DesktopNetworkSettings, error) {
	switch settings.Scope {
	case pairing.ScopePrivate, pairing.ScopeLAN:
		settings.CIDRs = nil
	case pairing.ScopeCustom:
		if len(settings.CIDRs) == 0 || len(settings.CIDRs) > pairing.MaxAllowedCIDRs {
			return settings, fmt.Errorf("请填写 1 到 %d 个允许接入的 CIDR 网段", pairing.MaxAllowedCIDRs)
		}
		seen := make(map[netip.Prefix]bool, len(settings.CIDRs))
		cidrs := make([]netip.Prefix, 0, len(settings.CIDRs))
		for _, prefix := range settings.CIDRs {
			if !prefix.IsValid() || prefix.Bits() == 0 || prefix.Addr().Is4In6() || prefix.Masked().Addr().IsMulticast() {
				return settings, fmt.Errorf("无效的允许网段：%s", prefix)
			}
			prefix = prefix.Masked()
			if !pairing.IsLocalPrefix(prefix) {
				return settings, fmt.Errorf("自定义网段必须属于私有或组网地址范围（RFC1918 / 100.64.0.0/10 / fc00::/7），不支持公网网段：%s", prefix)
			}
			if !seen[prefix] {
				seen[prefix] = true
				cidrs = append(cidrs, prefix)
			}
		}
		settings.CIDRs = cidrs
	default:
		return settings, errors.New("请选择有效的被控网络范围")
	}
	return settings, nil
}

func serviceNetworkSettingsPath() string {
	dir := diag.ServiceDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "network-scope.json")
}

func readNetworkSettingsFile(path string) (DesktopNetworkSettings, bool) {
	if path == "" {
		return DesktopNetworkSettings{}, false
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DesktopNetworkSettings{}, false
		}
		// Existing file could not be opened: fail closed to LAN-only.
		return DesktopNetworkSettings{Scope: pairing.ScopeLAN}, true
	}
	defer file.Close()
	var settings DesktopNetworkSettings
	if err := json.NewDecoder(file).Decode(&settings); err == nil {
		if valid, err := validateDesktopNetwork(settings); err == nil {
			return valid, true
		}
	}
	return DesktopNetworkSettings{Scope: pairing.ScopeLAN}, true
}

func writeNetworkSettingsFile(path string, settings DesktopNetworkSettings, mode os.FileMode) error {
	if path == "" {
		return errors.New("无法定位网络范围配置文件路径")
	}
	dirMode := os.FileMode(0o700)
	if mode&0o044 != 0 {
		dirMode = 0o755
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, data, mode)
	}
	return nil
}

func loadDesktopNetwork(serviceMode bool) DesktopNetworkSettings {
	defaults := DesktopNetworkSettings{Scope: pairing.ScopePrivate}
	if serviceMode {
		if settings, ok := readNetworkSettingsFile(serviceNetworkSettingsPath()); ok {
			return settings
		}
		return defaults
	}
	if path, err := desktopPreferencePath("network-scope.json"); err == nil {
		if settings, ok := readNetworkSettingsFile(path); ok {
			return settings
		}
	}
	if settings, ok := readNetworkSettingsFile(serviceNetworkSettingsPath()); ok {
		return settings
	}
	return defaults
}

// LoadUserNetworkSettings returns the user's saved network scope preference
// (used when migrating settings into LinzhuoService during elevated setup).
func LoadUserNetworkSettings() DesktopNetworkSettings {
	return loadDesktopNetwork(false)
}

// SaveServiceNetworkSettings validates and persists the shared ProgramData
// network scope configuration for LinzhuoService.
func SaveServiceNetworkSettings(settings DesktopNetworkSettings) error {
	valid, err := validateDesktopNetwork(settings)
	if err != nil {
		return err
	}
	return writeNetworkSettingsFile(serviceNetworkSettingsPath(), valid, 0o644)
}

func (d *Desktop) networkSettings() (pairing.NetworkScope, []netip.Prefix) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.network.Scope == "" {
		return pairing.ScopePrivate, nil
	}
	return d.network.Scope, slices.Clone(d.network.CIDRs)
}

func (d *Desktop) SetNetworkSettings(settings DesktopNetworkSettings) (DesktopStatus, error) {
	settings, err := validateDesktopNetwork(settings)
	if err != nil {
		return DesktopStatus{}, err
	}
	_, running := d.serviceState()
	d.mu.Lock()
	if d.serviceMode || d.ctx.Err() != nil {
		d.mu.Unlock()
		return DesktopStatus{}, errors.New("当前无法修改网络范围")
	}
	if running {
		d.mu.Unlock()
		return DesktopStatus{}, errors.New("无人值守服务正在运行，请先关闭服务后再修改网络范围")
	}
	if d.run != nil && (d.status.State == "connected" || d.status.State == "starting" || d.status.State == "stopping") {
		d.mu.Unlock()
		return DesktopStatus{}, errors.New("当前正在被控制或状态切换中，请断开连接后再修改网络范围")
	}
	restartAfter := d.run != nil
	runToStop := d.run
	d.mu.Unlock()

	if restartAfter && runToStop != nil {
		d.mu.Lock()
		if d.run == runToStop {
			d.status = d.statusFor("stopping")
			runToStop.cancel()
		}
		d.mu.Unlock()
		d.waitRunStopped(4 * time.Second)
	}

	d.mu.Lock()
	if d.run != nil || d.ctx.Err() != nil {
		d.mu.Unlock()
		return DesktopStatus{}, errors.New("请暂停本机被控后再修改网络范围")
	}
	data, err := json.Marshal(settings)
	if err == nil {
		err = saveDesktopPreference("network-scope.json", string(data)+"\n")
	}
	if err == nil {
		d.network = settings
		d.stopPassive()
		copySettings := settings
		copySettings.CIDRs = slices.Clone(settings.CIDRs)
		d.status.Network = &copySettings
	}
	d.mu.Unlock()
	if err != nil {
		if restartAfter {
			_, _ = d.start(0)
		}
		return DesktopStatus{}, fmt.Errorf("无法保存被控网络范围：%w", err)
	}
	// Best-effort sync to ProgramData when writable so service mode inherits
	// the saved scope even without re-running elevated setup.
	if svcPath := serviceNetworkSettingsPath(); svcPath != "" {
		_ = writeNetworkSettingsFile(svcPath, settings, 0o644)
	}
	if restartAfter {
		return d.start(0)
	}
	return d.Status(), nil
}
