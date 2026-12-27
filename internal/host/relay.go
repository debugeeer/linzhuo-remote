package host

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/netrelay"
)

// Only the desktop user owns system proxy changes. Discovery is shared with the
// existing device list. Switching a proxy never starts or stops remote control.
type relayRuntime struct {
	mu            sync.Mutex
	enabled       atomic.Bool
	notice        atomic.Pointer[string]
	readback      atomic.Pointer[diag.RelayReadback]
	client        *netrelay.Manager
	prefs         netrelay.Config
	armed         bool
	pending       *netrelay.Config
	nextRetry     time.Time
	retryMessage  string
	cancel        context.CancelFunc
	closed        bool
	maintenance   bool
	follow        netrelay.FollowSignal
	favorites     []netrelay.Favorite
	favoriteError string
}

func (r *relayRuntime) updateNotice() {
	r.follow.Publish(r.client)
	var s netrelay.Status
	r.client.Fill(&s)
	r.publish(&s)
}

// Store a single immutable snapshot alongside the desktop notice. Reading
// /logs must never initiate a proxy check, authorization or network request.
func (r *relayRuntime) publish(s *netrelay.Status) {
	r.stopIfEdited(s)
	s.ReconnectPending = r.pending != nil
	if s.Error == "" {
		s.Error = r.retryMessage
	}
	msg := s.Error
	r.notice.Store(&msg)
	if runtime.GOOS == "darwin" {
		receipt := relayReadback(s)
		r.readback.Store(&receipt)
	}
}

func relayReadback(s *netrelay.Status) diag.RelayReadback {
	state := "off"
	switch {
	case s.Paused:
		state = "paused"
	case s.Suspended:
		state = "suspended"
	case s.ReconnectPending:
		state = "pending"
	case s.Online:
		state = "active"
	case s.Error != "" || s.ProxyChange != "":
		state = "failed"
	}
	return diag.RelayReadback{State: state, Verification: s.Verification, Change: s.ProxyChange}.Safe()
}

func (r *relayRuntime) stopIfEdited(s *netrelay.Status) {
	if s.Paused && r.armed {
		if err := r.disarm(); err != nil {
			s.Error += "。" + err.Error()
		}
	}
}

type savedRelay struct {
	netrelay.Config
	OptionsVersion int    `json:"optionsVersion"`
	Grant          string `json:"reconnectGrant,omitempty"`
}

func relayPreferences(data []byte) netrelay.Config {
	var saved savedRelay
	windows := runtime.GOOS == "windows"
	if len(data) >= 8192 || json.Unmarshal(data, &saved) != nil || saved.Mode != "client" ||
		saved.Host == "" || saved.Port == 0 || saved.Validate() != nil {
		return netrelay.Config{Mode: "off", System: true, Environment: windows, WinHTTP: windows, AutoReconnect: windows}
	}
	c := saved.Config
	if windows && saved.OptionsVersion == 0 {
		c.Environment, c.WinHTTP, c.AutoReconnect = true, true, true
	}
	// Defaults are for the next manual connection. Preferences alone never
	// authorize a startup connection, including legacy mode=client files.
	c.Mode, c.Network, c.Confirmation = "off", "", ""
	return c
}

func (r *relayRuntime) readSelection(data []byte) {
	r.prefs = relayPreferences(data)
	var saved savedRelay
	if r.prefs.Host == "" || json.Unmarshal(data, &saved) != nil || saved.OptionsVersion != 1 ||
		!saved.AutoReconnect || saved.Grant == "" || len(saved.Grant) > 4096 || len(saved.Network) != 64 {
		return
	}
	saved.ReconnectGrant = saved.Grant
	r.pending = &saved.Config
	r.armed = true
}

func storeRelay(c netrelay.Config, grant string) error {
	c.Mode = "client"
	if grant == "" {
		c.Network = ""
	}
	data, err := json.Marshal(savedRelay{Config: c, OptionsVersion: 1, Grant: grant})
	if err != nil || len(data) >= 8192 {
		return errors.New("无法保存重连设置")
	}
	return saveDesktopPreference("netrelay.json", string(data))
}

func (r *relayRuntime) disarm() error {
	if r.armed {
		if err := storeRelay(r.prefs, ""); err != nil {
			return errors.New("无法取消自动重连，请检查配置目录权限")
		}
	}
	r.pending, r.armed, r.retryMessage = nil, false, ""
	return nil
}

func (d *Desktop) InitRelay() {
	r := &d.relay
	r.mu.Lock()
	defer r.mu.Unlock()
	d.mu.Lock()
	serviceMode := d.serviceMode
	d.mu.Unlock()
	if r.closed || r.client != nil || serviceMode {
		return
	}
	dir, err := desktopPreferencePath("")
	if err != nil {
		msg := "无法定位用户配置目录"
		r.notice.Store(&msg)
		return
	}
	var data []byte
	if path, err := desktopPreferencePath("netrelay.json"); err == nil {
		data, _ = os.ReadFile(path)
	}
	r.readSelection(data)
	r.loadFavorites()
	r.client = netrelay.NewManager(dir)
	r.updateNotice()
	ctx, cancel := context.WithCancel(d.ctx)
	r.cancel = cancel
	r.enabled.Store(true)
	go d.watchRelay(ctx)
}

func (d *Desktop) closeRelay() {
	r := &d.relay
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	r.follow.Publish(nil)
	wasEnabled := r.enabled.Swap(false)
	r.readback.Store(nil)
	if r.cancel != nil {
		r.cancel()
	}
	if wasEnabled && r.client != nil {
		if err := r.client.Close(); err != nil {
			log.Printf("[relay] 代理恢复未完成，请重开邻桌修复: %v", err)
		}
	}
}

func (d *Desktop) watchRelay(ctx context.Context) {
	checks := newTrialChecks()
	defer checks.close()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	r := &d.relay
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.mu.Lock()
			// A prepared update has restored the system proxy. A pending
			// startup grant must not reapply it before this process exits.
			if !r.enabled.Load() {
				r.mu.Unlock()
				continue
			}
			if !r.closed && r.client.Active() {
				r.client.Tick(ctx, d.discoveredDevices(), netrelay.Networks())
				r.updateNotice()
			} else if !r.closed && r.pending != nil && !time.Now().Before(r.nextRetry) {
				err := r.client.Start(ctx, *r.pending, d.relayDevices(), netrelay.Networks())
				switch {
				case err == nil:
					r.pending, r.retryMessage = nil, ""
				case ctx.Err() != nil:
					// Exiting the desktop does not revoke the saved authorization.
				case netrelay.RetryStartup(err) && !r.client.Active():
					r.nextRetry = time.Now().Add(15 * time.Second)
					r.retryMessage = "正在等待上次使用的局域网和代理主机。"
				default:
					r.pending = nil
					if e := r.disarm(); e != nil {
						r.retryMessage = e.Error()
					} else {
						r.retryMessage = "自动重连已暂停，请手动检查。" + err.Error()
					}
				}
				r.updateNotice()
			}
			if !r.closed {
				checks.sample(r)
			}
			r.mu.Unlock()
		}
	}
}

func (d *Desktop) relayDevices() []discovery.Device {
	// The settings page can open before the first desktop status poll. Reuse
	// the normal passive receiver if neither host nor service owns discovery.
	if _, running := d.serviceState(); !running {
		var status DesktopStatus
		d.readPassiveDevices(&status)
		if status.Devices != nil {
			return status.Devices
		}
	}
	return d.discoveredDevices()
}

func (d *Desktop) Relay(ctx context.Context, c *netrelay.Config) (netrelay.Status, error) {
	return d.relayStatus(ctx, c, false)
}

func (d *Desktop) VerifyRelay(ctx context.Context) (netrelay.Status, error) {
	return d.relayStatus(ctx, nil, true)
}

func (d *Desktop) relayStatus(ctx context.Context, c *netrelay.Config, verify bool) (netrelay.Status, error) {
	r := &d.relay
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled.Load() || r.closed || r.client == nil {
		return netrelay.Status{}, errors.New("当前环境无法管理网络出口")
	}
	if c != nil {
		if r.maintenance {
			return netrelay.Status{}, errors.New("请先完成当前代理操作")
		}
		if err := c.Validate(); err != nil {
			return netrelay.Status{}, err
		}
		if c.Mode == "off" {
			if err := r.disarm(); err != nil {
				return netrelay.Status{}, err
			}
			if err := r.client.Stop(); err != nil {
				r.updateNotice()
				return netrelay.Status{}, err
			}
		} else if c.Mode != "client" {
			return netrelay.Status{}, errors.New("仅支持切换本机系统代理")
		}
	}
	nets, networkReason := netrelay.DesktopNetworks()
	devices := d.relayDevices()
	if verify {
		if err := r.client.Verify(ctx, devices, nets); err != nil {
			r.updateNotice()
			return netrelay.Status{}, err
		}
	}
	if c != nil && c.Mode == "client" {
		if c.FavoriteID != "" {
			if err := netrelay.BindFavorite(c, r.favorites, devices, nets); err != nil {
				return netrelay.Status{}, err
			}
		}
		if !r.client.Active() {
			if err := r.disarm(); err != nil {
				return netrelay.Status{}, err
			}
		}
		if err := r.client.Start(ctx, *c, devices, nets); err != nil {
			if !r.client.Active() && r.armed {
				err = errors.Join(err, r.disarm())
			}
			r.updateNotice()
			return netrelay.Status{}, err
		}
		saved, grant, err := r.client.Selection()
		if err == nil {
			err = storeRelay(saved, grant)
		}
		if err != nil {
			restoreErr := r.client.AbortStart()
			disarmErr := r.disarm()
			r.updateNotice()
			return netrelay.Status{}, errors.Join(errors.New("保存出口选择失败，请检查当前账户的配置目录权限"), restoreErr, disarmErr)
		}
		r.armed = grant != ""
		saved.Mode, saved.Network = "off", ""
		r.prefs = saved
	}
	s := netrelay.Status{Config: r.prefs, Platform: runtime.GOOS, Networks: nets, Devices: netrelay.LANDevices(devices, nets)}
	s.NetworkReason = networkReason
	s.Favorites = netrelay.FavoriteViews(r.favorites, s.Devices, nets)
	s.FavoriteError = r.favoriteError
	r.client.FillSupport(&s)
	r.client.Fill(&s)
	r.publish(&s)
	r.follow.Publish(r.client)
	s.HasProxyBackup = r.client.HasBackup()
	netrelay.FillWindowsStatus(&s)
	return s, nil
}

// Changes outside the live lease require an explicit authenticated desktop
// request. Never block the health loop while waiting for the UAC decision.
func (d *Desktop) RelayMaintenance(ctx context.Context, action, endpoint string) (netrelay.Status, error) {
	r := &d.relay
	r.mu.Lock()
	if runtime.GOOS != "windows" || !r.enabled.Load() || r.closed || r.client == nil || r.maintenance || r.pending != nil || ctx.Err() != nil {
		r.mu.Unlock()
		return netrelay.Status{}, errors.New("当前无法处理代理设置，请稍后重试")
	}
	var err error
	if action == "restore" {
		if r.client.Active() || !r.client.HasBackup() {
			err = errors.New("请先断开并确认已保存接管备份")
		} else if err = r.disarm(); err == nil {
			err = r.client.RestoreBackup()
		}
	} else if err = r.client.CheckMachineAction(action, endpoint, r.prefs, netrelay.Networks()); err == nil {
		r.maintenance = true
		r.mu.Unlock()
		err = netrelay.ConfirmDesktopMachineAction(action, endpoint)
		r.mu.Lock()
		r.maintenance = false
	}
	r.mu.Unlock()
	if err != nil {
		return netrelay.Status{}, err
	}
	return d.Relay(ctx, nil)
}

func (d *Desktop) TestRelay(ctx context.Context, c netrelay.Config) (netrelay.Status, error) {
	r := &d.relay
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled.Load() || r.closed || r.client == nil {
		return netrelay.Status{}, errors.New("网络出口不可用")
	}
	if c.Mode != "client" || c.Confirmation != "" || c.Validate() != nil {
		return netrelay.Status{}, errors.New("请检查主机地址和代理端口")
	}
	return r.client.Test(ctx, c, d.relayDevices(), netrelay.Networks())
}
