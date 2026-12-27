package netrelay

import (
	"crypto/sha256"
	"errors"
	"runtime"

	"lanremote/internal/discovery"
)

var (
	ErrReconnectWaiting = errors.New("等待上次接入的局域网和代理主机")
	ErrReconnectChanged = errors.New("原有代理设置或连接授权已变化，请手动确认后接入")
)

// Missing networks and an offline upstream may recover unattended. A denied
// OS authorization, invalid saved grant or new baseline needs human review.
func RetryStartup(err error) bool {
	return errors.Is(err, ErrReconnectWaiting) || errors.Is(err, errProxyUnavailable) ||
		errors.Is(err, errProxyProtocol)
}

func canResumeSelection(c Config, devices []discovery.Device, nets []Network) bool {
	if !c.AutoReconnect || c.Mode != "client" || c.Adopt || c.Reclaim || c.Confirmation != "" || c.Network == "" || c.Validate() != nil {
		return false
	}
	n, ok := directNetwork(c.endpoint().Addr(), nets)
	return ok && n.ID == c.Network && matchesDevice(c, LANDevices(devices, nets), true)
}

// Reconnect only the exact previously approved scope, host, LAN and baseline.
// Exclude runtime fields and credentials from netrelay.json. The platform
// protects this digest independently of the editable desktop preferences.
func grantDigest(c Config, entries []proxyEntry) [32]byte {
	baseline := make([][3]string, len(entries))
	for i, e := range entries {
		baseline[i] = [3]string{e.Key, e.Before, e.After}
	}
	return sha256.Sum256([]byte(proxyJSON([]any{"linzhuo-reconnect-v1", c, baseline})))
}

// Reuse a matching adopted endpoint's user-defined exceptions only if
// the resulting plan also passes the complete approval check in authorize.
func (p *SystemProxy) useApprovedPlan(c Config, entries []proxyEntry) bool {
	if runtime.GOOS != "windows" || c.ReconnectGrant == "" || p.checkGrant(c, entries) == nil {
		return false
	}
	reader := &SystemProxy{dir: p.dir}
	if reader.loadJournal(p.backupPath()) != nil {
		return false
	}
	j := reader.journal
	if j == nil || !j.Adopted || j.Request.Address != c.endpoint().String() {
		return false
	}
	for i, e := range entries {
		if e.Key != "wininet" {
			continue
		}
		for _, saved := range j.Entries {
			if saved.Key == e.Key && saved.Before == e.Before && adoptedSetting(j, saved) {
				entries[i].After = saved.After
				return true
			}
		}
	}
	return false
}

func (p *SystemProxy) checkGrant(c Config, entries []proxyEntry) error {
	if !c.AutoReconnect || c.Adopt || c.Confirmation != "" || c.Network == "" || c.ReconnectGrant == "" || len(c.ReconnectGrant) > 4096 {
		return ErrReconnectChanged
	}
	return p.verifyGrant(c, entries)
}

// Selection is called only after a successful, explicit connection. Its
// return value is for local persistence, never for the HTTP status payload.
func (m *Manager) Selection() (Config, string, error) {
	if !m.Active() || m.frozen || m.suspended {
		return Config{}, "", errProxyChanged
	}
	c := m.config
	if !c.AutoReconnect {
		c.Network = ""
		return c, "", nil
	}
	p, ok := m.proxy.(*SystemProxy)
	if !ok {
		return Config{}, "", errProxyUnsupported
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.journal == nil || p.suspended || c.Network == "" {
		return Config{}, "", errProxyChanged
	}
	sealed, err := p.sealGrant(c, p.journal.Entries)
	if err != nil || len(sealed) > 4096 {
		return Config{}, "", errProxySnapshot
	}
	return c, sealed, nil
}

func (m *Manager) HasBackup() bool {
	p, ok := m.proxy.(*SystemProxy)
	return ok && p.hasBackup()
}

// A desktop action requests explicit administrator consent before the
// service may follow a new endpoint.
func (m *Manager) CheckMachineAction(action, expected string, prefs Config, nets []Network) error {
	c := prefs
	if m.Active() {
		c = m.config
	}
	target := c.endpoint()
	if runtime.GOOS != "windows" || !validLANProxy(target) || expected != target.String() {
		return errors.New("出口地址已变化，请刷新后确认")
	}
	switch action {
	case "sync", "follow":
		n, ok := directNetwork(target.Addr(), nets)
		if !m.Active() || m.frozen || m.suspended || !m.online || !ok || n.ID != c.Network || m.verification != "ok" || m.proxy.Check() != nil {
			return errors.New("请先接入并验证当前出口")
		}
	case "clear", "unfollow":
	default:
		return errors.New("无效的 WinHTTP 操作")
	}
	return nil
}

func ConfirmDesktopMachineAction(action, expected string) error { return setMachine(action, expected) }

func FillWindowsStatus(s *Status) {
	if s.Platform != "windows" {
		return
	}
	s.ProxyApps = RunningProxyApps()
	s.WinHTTPAvailable = userHTTPAvailable()
	if !s.WinHTTPAvailable {
		s.WinHTTPReason = "当前系统不支持用户级 WinHTTP，或由计算机策略管理。"
		if s.Config.Mode == "off" {
			s.Config.WinHTTP = false
		}
	}
	selected := ""
	if ep := s.Config.endpoint(); validLANProxy(ep) {
		selected = ep.String()
	}
	s.MachineProxy, s.MachineEndpoint = machineStatus(selected)
	fillFollow(s, selected)
}
