// Package netrelay manages the desktop user's system proxy. It never opens
// an inbound port or forwards application traffic.
package netrelay

import (
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"runtime"
	"time"

	"lanremote/internal/discovery"
)

type Config struct {
	Mode           string `json:"mode"`
	Host           string `json:"host"`
	Port           uint16 `json:"port"`
	DeviceID       string `json:"deviceId,omitempty"`
	Network        string `json:"network,omitempty"`
	System         bool   `json:"system"`
	Environment    bool   `json:"environment"`
	WinHTTP        bool   `json:"winHTTP"`
	Wait           bool   `json:"wait"`
	Confirmation   string `json:"-"`
	Reclaim        bool   `json:"-"`
	Adopt          bool   `json:"-"`
	AutoReconnect  bool   `json:"autoReconnect"`
	ReconnectGrant string `json:"-"`
	FavoriteID     string `json:"-"`
	Replace        string `json:"-"`
}

type Status struct {
	Config            Config             `json:"config"`
	Favorites         []FavoriteView     `json:"favorites,omitempty"`
	FavoriteError     string             `json:"favoriteError,omitempty"`
	DesktopScope      string             `json:"desktopScope,omitempty"`
	UnsupportedReason string             `json:"unsupportedReason,omitempty"`
	NetworkReason     string             `json:"networkReason,omitempty"`
	PortCheckedAt     int64              `json:"portCheckedAt,omitempty"`
	PortFailures      int                `json:"portFailures,omitempty"`
	Suspended         bool               `json:"suspended,omitempty"`
	Networks          []Network          `json:"networks"`
	Devices           []discovery.Device `json:"devices"`
	Platform          string             `json:"platform"`
	DetectedHost      string             `json:"detectedHost,omitempty"`
	DetectedPort      uint16             `json:"detectedPort,omitempty"`
	PortHints         map[string]uint16  `json:"portHints,omitempty"`
	Endpoint          string             `json:"endpoint"`
	Online            bool               `json:"online"`
	Paused            bool               `json:"paused,omitempty"`
	LatencyMS         int64              `json:"latencyMs"`
	Error             string             `json:"error"`
	ProxyApps         []string           `json:"proxyApps,omitempty"`
	ProxySource       string             `json:"proxySource,omitempty"`
	ProxyChange       string             `json:"proxyChange,omitempty"`
	Verification      string             `json:"verification,omitempty"`
	VerifiedAt        int64              `json:"verifiedAt,omitempty"`
	VerificationError string             `json:"verificationError,omitempty"`
	CanReclaim        bool               `json:"canReclaim,omitempty"`
	HasProxyBackup    bool               `json:"hasProxyBackup,omitempty"`
	ReconnectPending  bool               `json:"reconnectPending,omitempty"`
	WinHTTPAvailable  bool               `json:"winHTTPAvailable,omitempty"`
	WinHTTPReason     string             `json:"winHTTPReason,omitempty"`
	MachineProxy      string             `json:"machineProxy,omitempty"`
	MachineFollow     string             `json:"machineFollow,omitempty"`
	MachineEndpoint   string             `json:"machineEndpoint,omitempty"`
}

func validLANProxy(ep netip.AddrPort) bool {
	p := ep.Port()
	return ep.Addr().Is4() && ep.Addr().IsPrivate() && p > 0 && (p < 48731 || p > 48735)
}

func (c Config) endpoint() netip.AddrPort {
	ip, _ := netip.ParseAddr(c.Host)
	return netip.AddrPortFrom(ip, c.Port)
}

func (c Config) Validate() error {
	if c.Mode == "off" {
		return nil
	}
	if c.Mode != "client" || !c.System {
		return errors.New("请选择局域网主机并启用系统代理")
	}
	if !validLANProxy(c.endpoint()) {
		return errors.New("请填写局域网 IPv4 地址和代理端口，避开邻桌端口 48731–48735")
	}
	if c.DeviceID != "" {
		if len(c.DeviceID) != 64 {
			return errors.New("请重新选择局域网设备")
		}
		if _, err := hex.DecodeString(c.DeviceID); err != nil {
			return errors.New("请重新选择局域网设备")
		}
	}
	if c.WinHTTP && runtime.GOOS != "windows" {
		return errors.New("WinHTTP 仅适用于 Windows")
	}
	if c.Adopt && runtime.GOOS != "windows" {
		return errors.New("同址备份接管仅适用于 Windows 桌面")
	}
	if c.Environment && runtime.GOOS == "darwin" {
		return errors.New("请在终端中手动设置代理")
	}
	return nil
}

type proxyController interface {
	applyForExit(string, Config, func()) error
	Suspend() error
	Resume() error
	Restore() error
	Check() error
	Recover() error
}

// Only use discovery for the IP. The advertised port belongs to remote
// control, and a device announcement is never proof of a working proxy.
func directNetwork(ip netip.Addr, nets []Network) (Network, bool) {
	var selected Network
	for _, n := range nets {
		if n.Address == ip.String() {
			return Network{}, false
		}
		if n.Allows(ip) && (!selected.Prefix.IsValid() || n.Prefix.Bits() > selected.Prefix.Bits()) {
			selected = n
		}
	}
	return selected, selected.ID != ""
}

func LANDevices(devices []discovery.Device, nets []Network) []discovery.Device {
	out := make([]discovery.Device, 0, len(devices))
	for _, d := range devices {
		ep, err := netip.ParseAddrPort(d.Address)
		if err != nil || !ep.Addr().Is4() {
			continue
		}
		if _, ok := directNetwork(ep.Addr(), nets); ok {
			out = append(out, d)
		}
	}
	return out
}

// A missing announcement after activation is harmless. A conflicting
// announcement must never silently retarget the system proxy.
func matchesDevice(c Config, devices []discovery.Device, starting bool) bool {
	if c.DeviceID == "" {
		return true
	}
	found := false
	for _, d := range devices {
		ep, err := netip.ParseAddrPort(d.Address)
		if err != nil {
			continue
		}
		sameIP := ep.Addr().String() == c.Host
		if d.ID == c.DeviceID {
			if !sameIP {
				return false
			}
			found = true
		} else if sameIP {
			return false
		}
	}
	return found || !starting
}

// Updates are serialized by the desktop's relay mutex.
type Manager struct {
	proxy                           proxyController
	config                          Config
	problem                         string
	online, frozen, suspended       bool
	failures                        int
	latency                         int64
	changed                         bool
	proxyChange                     string
	verification, verificationError string
	verifiedAt                      int64
	portCheckedAt                   int64
	supportCheckedAt                time.Time
	scope, unsupported              string
	nextCheck                       time.Time
	probe                           func(context.Context, netip.AddrPort, string, bool) error
	networks                        func() []Network
}

func NewManager(dir string) *Manager {
	m := &Manager{proxy: NewSystemProxy(dir), probe: checkProxy, networks: Networks}
	if err := m.proxy.Recover(); err != nil {
		m.problem = err.Error()
	}
	return m
}

func (m *Manager) Active() bool { return m.config.Mode == "client" }

// Only requested by the local settings page. Do not spawn desktop tools for
// each health tick or each status refresh. The actual apply path rechecks.
func (m *Manager) FillSupport(s *Status) {
	if time.Since(m.supportCheckedAt) > 30*time.Second {
		m.scope, m.unsupported = desktopSupport()
		m.supportCheckedAt = time.Now()
	}
	s.DesktopScope, s.UnsupportedReason = m.scope, m.unsupported
}

func (m *Manager) Fill(s *Status) {
	s.Error = m.problem
	s.ProxyChange = m.proxyChange
	if !m.Active() {
		if len(s.Networks) > 0 {
			s.PortHints = connectedProxyHints(s.Devices, s.Networks)
			ep := CurrentLANProxy()
			if _, ok := directNetwork(ep.Addr(), s.Networks); ok && validLANProxy(ep) {
				s.DetectedHost = ep.Addr().String()
				s.DetectedPort = ep.Port()
			}
		}
		return
	}
	s.Config = m.config
	s.Endpoint = m.config.endpoint().String()
	s.Online = m.online
	s.Paused = m.frozen
	s.LatencyMS = m.latency
	s.PortCheckedAt, s.PortFailures, s.Suspended = m.portCheckedAt, m.failures, m.suspended
	s.CanReclaim = m.changed && m.frozen
	s.Verification, s.VerifiedAt, s.VerificationError = m.verification, m.verifiedAt, m.verificationError
	if p, ok := m.proxy.(*SystemProxy); ok && !m.suspended && !m.frozen {
		s.ProxySource = p.systemSource()
	}
}

func (m *Manager) Test(ctx context.Context, c Config, devices []discovery.Device, nets []Network) (Status, error) {
	if c.Mode != "client" {
		return Status{}, errors.New("请选择局域网代理")
	}
	if err := c.Validate(); err != nil {
		return Status{}, err
	}
	ep := c.endpoint()
	n, ok := directNetwork(ep.Addr(), nets)
	if !ok {
		return Status{}, errors.New("请填写与本机同一局域网的其他设备地址")
	}
	if !matchesDevice(c, LANDevices(devices, nets), true) {
		return Status{}, errors.New("所选设备或地址已变化，请重新选择或手动填写 IP")
	}
	start := time.Now()
	if err := m.probe(ctx, ep, n.Address, true); err != nil {
		return Status{}, err
	}
	elapsed := time.Since(start)
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if current, ok := directNetwork(ep.Addr(), m.networks()); !ok || current.ID != n.ID || current.Address != n.Address {
		return Status{}, errors.New("本机网络已变化，请重新测试")
	}
	c.Confirmation, c.Reclaim = "", false
	c.Adopt, c.ReconnectGrant, c.FavoriteID, c.Replace = false, "", "", ""
	c.Network = n.ID
	return Status{Config: c, Endpoint: ep.String(), Online: true, LatencyMS: max(int64(1), elapsed.Milliseconds())}, nil
}

// Keep only a fixed category for diagnostics, including when the first
// read-back fails and AbortStart has already released the lease.
func (m *Manager) rememberProxyChange(err error) {
	var change *proxyChangeError
	switch {
	case errors.As(err, &change):
		m.proxyChange = change.code
	case errors.Is(err, errProxyChanged):
		m.proxyChange = "unknown"
	default:
		return
	}
	m.problem = err.Error()
}

func (m *Manager) Start(ctx context.Context, c Config, devices []discovery.Device, nets []Network) (startErr error) {
	defer func() { m.rememberProxyChange(startErr) }()
	if c.Replace != "" {
		// Preflight the requested target while the old lease remains intact.
		// Never disconnect a different lease selected by another local page.
		if !m.Active() || m.frozen || c.Reclaim || c.Confirmation != "" || c.ReconnectGrant != "" ||
			c.Replace != m.config.endpoint().String() || c.Replace == c.endpoint().String() {
			return errors.New("当前出口已变化，请刷新后重新选择")
		}
		if n, ok := directNetwork(m.config.endpoint().Addr(), nets); !ok || n.ID != m.config.Network {
			return errors.New("当前网络已变化，请先断开并重新选择")
		}
	} else if c.Reclaim {
		// Only retry the exact selection whose settings were overwritten.
		// A fresh conflict must go through the usual snapshot-bound prompt.
		c.Reclaim = false
		c.Network = m.config.Network
		selection := c
		selection.Adopt = false
		if !m.Active() || !m.frozen || !m.changed || selection != m.config {
			return errors.New("接管状态已变化，请刷新后确认")
		}
		n, ok := directNetwork(c.endpoint().Addr(), nets)
		if !ok || n.ID != c.Network {
			return errors.New("本机网络已变化，请断开后重新选择")
		}
	} else if m.Active() {
		return errors.New("请先断开当前网络出口")
	} else if c.ReconnectGrant != "" && !m.validStartupTarget(c) {
		return ErrReconnectChanged
	} else if c.ReconnectGrant != "" && !canResumeSelection(c, devices, nets) {
		return ErrReconnectWaiting
	} else if err := m.proxy.Recover(); err != nil {
		m.problem = err.Error()
		return err
	}
	s, err := m.Test(ctx, c, devices, nets)
	if err != nil {
		return err
	}
	if c.FavoriteID != "" && c.Network != s.Config.Network {
		return errFavorites
	}
	if c.Replace != "" {
		if err := m.proxy.Check(); err != nil {
			return err
		}
	}
	if m.Active() {
		if err := m.Stop(); err != nil {
			return err
		}
	}
	if c.ReconnectGrant != "" && s.Config.Network != c.Network {
		return ErrReconnectWaiting
	}
	c.Network = s.Config.Network
	err = m.proxy.applyForExit(s.Endpoint, c, func() {
		m.config = s.Config
		m.changed = false
		m.proxyChange = ""
		m.online, m.suspended, m.frozen = true, false, false
		m.problem, m.failures, m.latency = "", 0, s.LatencyMS
		m.portCheckedAt = time.Now().UnixMilli()
		m.nextCheck = time.Now().Add(12 * time.Second)
	})
	if err == nil {
		err = m.proxy.Check()
		if err == nil {
			m.recordVerification(nil)
		}
	}
	if err != nil && m.Active() {
		if restore := m.AbortStart(); restore != nil {
			return errors.Join(err, restore)
		}
	}
	return err
}

func (m *Manager) Stop() error {
	m.clearVerification()
	m.changed = false
	var err error
	if m.Active() {
		err = m.proxy.Restore()
	} else {
		err = m.proxy.Recover()
	}
	if err != nil {
		m.problem = err.Error()
		m.frozen = true
		return err
	}
	m.config = Config{}
	m.proxyChange = ""
	m.online, m.frozen, m.suspended = false, false, false
	m.problem = ""
	return nil
}

func (m *Manager) Close() error { return m.Stop() }

func (m *Manager) pause(reason string, freeze bool) {
	m.clearVerification()
	m.online, m.latency, m.frozen, m.problem = false, 0, freeze, reason
	if !m.suspended && (freeze || !m.config.Wait) {
		if err := m.proxy.Suspend(); err != nil {
			// A preserved external edit may also differ from the original
			// baseline. Keep the reason that first paused the lease.
			if m.proxyChange == "" || !errors.Is(err, errProxyChanged) {
				m.problem = err.Error()
			}
			m.frozen = true
			return
		}
		m.suspended = true
	}
}

func (m *Manager) Tick(ctx context.Context, devices []discovery.Device, nets []Network) {
	if !m.Active() || m.frozen || ctx.Err() != nil {
		return
	}
	ep := m.config.endpoint()
	n, ok := directNetwork(ep.Addr(), nets)
	if !ok || n.ID != m.config.Network || !matchesDevice(m.config, LANDevices(devices, nets), false) {
		m.pause("网络或主机地址已变化，已停止接管。请断开后重新确认", true)
		return
	}
	if time.Now().Before(m.nextCheck) {
		return
	}
	m.nextCheck = time.Now().Add(12 * time.Second)
	if err := m.proxy.Check(); err != nil {
		m.changed = errors.Is(err, errProxyChanged)
		m.rememberProxyChange(err)
		m.pause(err.Error(), true)
		return
	}
	// Do not generate internet traffic for ordinary health checks. Only
	// revalidate CONNECT before reapplying a previously suspended proxy.
	start := time.Now()
	err := m.probe(ctx, ep, n.Address, m.suspended)
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		return
	}
	m.portCheckedAt = time.Now().UnixMilli()
	if err != nil {
		m.failures++
		if m.failures >= 2 {
			msg := "代理端口不可用，保留当前代理并等待恢复"
			if !m.config.Wait {
				msg = "代理不可用，已还原原设置，等待恢复"
			}
			m.pause(msg, false)
		}
		return
	}
	if m.suspended {
		current, ok := directNetwork(ep.Addr(), m.networks())
		if !ok || current.ID != n.ID || current.Address != n.Address {
			m.pause("本机网络已变化，请断开后重新选择", true)
			return
		}
		if err := m.proxy.Resume(); err != nil {
			m.rememberProxyChange(err)
			m.pause(err.Error(), true)
			return
		}
		m.suspended = false
		m.latency = max(int64(1), elapsed.Milliseconds())
		m.recordVerification(nil)
	}
	m.online, m.problem, m.failures = true, "", 0
}
