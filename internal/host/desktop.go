package host

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/update"
)

// ServiceBridge connects the Windows desktop shell's LinzhuoService SCM
// lifecycle and elevated setup helper into host.Desktop.
type ServiceBridge interface {
	ServiceStatus() (installed, running bool)
	SetupHeadless(ctx context.Context, installVDD, installService bool, ffmpegPath string) error
	UninstallService(ctx context.Context) error
}

// ServiceStatusSnapshot is persisted to ProgramData\Linzhuo\service-status.json
// by the LocalSystem LinzhuoService agent so a normal user GUI on the same PC
// can inspect host state and nearby LAN peers without colliding on UDP 48732.
type ServiceStatusSnapshot struct {
	PairingInstance  string                  `json:"pairingInstance,omitempty"`
	PairingAddress   string                  `json:"pairingAddress,omitempty"`
	OwnerPID         int                     `json:"ownerPid"`
	Version          string                  `json:"version,omitempty"`
	UpdatedAt        time.Time               `json:"updatedAt"`
	State            string                  `json:"state"`
	ActivePeer       string                  `json:"activePeer,omitempty"`
	Detail           string                  `json:"detail,omitempty"`
	Interactive      bool                    `json:"interactive,omitempty"`
	Address          string                  `json:"address,omitempty"`
	PairingAddresses []string                `json:"pairingAddresses,omitempty"`
	Network          *DesktopNetworkSettings `json:"network,omitempty"`
	Invite           string                  `json:"-"` // Read separately using the service owner ACL.
	Name             string                  `json:"name"`
	Devices          []discovery.Device      `json:"devices"`
}

type DesktopStatus struct {
	RelayAvailable                 bool                     `json:"relayAvailable,omitempty"`
	RelayNotice                    string                   `json:"relayNotice,omitempty"`
	PairedPeerCount                int                      `json:"pairedPeerCount,omitempty"`
	SyncUpdatePeerCount            int                      `json:"syncUpdatePeerCount,omitempty"`
	Available                      bool                     `json:"available"`
	State                          string                   `json:"state"`
	AppVersion                     string                   `json:"appVersion,omitempty"`
	Invite                         string                   `json:"invite,omitempty"`
	Error                          string                   `json:"error,omitempty"`
	Detail                         string                   `json:"detail,omitempty"`
	RuntimeProgress                *capture.RuntimeProgress `json:"runtimeProgress,omitempty"`
	Address                        string                   `json:"address,omitempty"`
	PairingAddresses               []string                 `json:"pairingAddresses,omitempty"`
	Network                        *DesktopNetworkSettings  `json:"network,omitempty"`
	ListenPort                     uint16                   `json:"listenPort,omitempty"`
	ShareOnLaunch                  bool                     `json:"shareOnLaunch,omitempty"`
	RememberedControllers          int                      `json:"rememberedControllers,omitempty"`
	FileShareSession               string                   `json:"fileShareSession,omitempty"`
	Name                           string                   `json:"name"`
	DefaultName                    string                   `json:"defaultName,omitempty"`
	CustomName                     string                   `json:"customName,omitempty"`
	Devices                        []discovery.Device       `json:"devices"`
	Request                        *ApprovalRequest         `json:"request,omitempty"`
	DiscoveryError                 string                   `json:"discoveryError,omitempty"`
	OverlayNotice                  string                   `json:"overlayNotice,omitempty"`
	MicDevice                      string                   `json:"micDevice,omitempty"`
	MicProblem                     string                   `json:"micProblem,omitempty"`
	VDDInstalled                   bool                     `json:"vddInstalled"`
	VDDDetail                      string                   `json:"vddDetail,omitempty"`
	ServiceInstalled               bool                     `json:"serviceInstalled"`
	ServiceRunning                 bool                     `json:"serviceRunning"`
	ServiceManaged                 bool                     `json:"serviceManaged"`
	Interactive                    bool                     `json:"interactive,omitempty"`
	ServiceOwnerMissing            bool                     `json:"serviceOwnerMissing,omitempty"`
	ServiceVersion                 string                   `json:"serviceVersion,omitempty"`
	Platform                       string                   `json:"platform,omitempty"`
	ScreenPermission               bool                     `json:"screenPermission"`
	ScreenPermissionPendingRestart bool                     `json:"screenPermissionPendingRestart,omitempty"`
	AccessibilityPermission        bool                     `json:"accessibilityPermission"`
}

// Desktop manages the discoverable host listener and its current session.
type Desktop struct {
	policy           *policyStore
	toolsPolicy      *toolsPolicyStore
	relay            relayRuntime
	ctx              context.Context
	cancel           context.CancelFunc
	defaultName      string
	customName       string
	name             string
	mu               sync.Mutex
	run              *desktopRun
	passive          *discovery.Service
	serviceOverlay   serviceOverlay
	lastListen       time.Time
	status           DesktopStatus
	updater          UpdateController
	serviceBridge    ServiceBridge
	serviceMode      bool
	listenPort       uint16
	network          DesktopNetworkSettings
	remembered       rememberedDevices
	overlayPeers     []netip.Addr
	ownerInvites     map[[32]byte]pairing.Invite
	ownerInvitesPath string
	micInstalling    bool
	micRefreshing    bool
	micChecked       time.Time
	micDevice        string
	micProblem       string
	vddRefreshing    bool
	vddChecked       time.Time
	vddInstalled     bool
	vddDetail        string
	permInit         bool
	lastScreenOK     bool
	lastScreenPend   bool
	lastAccessOK     bool
	lastSvcState     string
	lastSvcPeer      string
	headlessBusy     bool
	webShare         *webShareManager
	auditMu          sync.Mutex
	securityAudit    *securityAuditRing
	peerHints        *peerHintStore
	lockScreenFn     func(serviceMode bool) error
}

type desktopRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	host   *host
	search *discovery.Service
}

func NewDesktop(ctx context.Context) *Desktop {
	ctx, cancel := context.WithCancel(ctx)
	defName := computerName()
	custom := loadCustomDeviceName(false)
	d := &Desktop{
		policy:        newPolicyStore(false),
		toolsPolicy:   newToolsPolicyStore(),
		securityAudit: newSecurityAuditRing(securityAuditCapacity),
		peerHints:     newPeerHintStore(),
		ctx:           ctx,
		cancel:        cancel,
		defaultName:   defName,
		customName:    custom,
		name:          effectiveDeviceName(custom, defName),
		network:       loadDesktopNetwork(false),
		overlayPeers:  loadOverlayPeers(),
	}
	if path, err := desktopPreferencePath("remembered-controllers"); err == nil {
		d.remembered = rememberedDevices(path)
	}
	if path, err := desktopPreferencePath("owner-invites.json"); err == nil {
		d.ownerInvitesPath = path
		d.ownerInvites = loadOwnerInvites(path)
	}
	if runtime.GOOS == "linux" {
		d.listenPort = loadDesktopPort()
	}
	d.status = d.statusFor("idle")
	if runtime.GOOS == "linux" {
		d.status.ShareOnLaunch = loadShareOnLaunch()
	} else if runtime.GOOS == "windows" {
		d.status.ShareOnLaunch = !loadWindowsHostPaused()
	}
	// Load persisted host audio-mute preference before any session connects,
	// undo speaker/default-device changes left by a session that was killed,
	// and warm audio/display probes asynchronously so desktop startup never stalls.
	InitAudioMutePref()
	go capture.RestorePendingAudioRouting()
	d.triggerProbeRefresh()
	return d
}

func (d *Desktop) triggerProbeRefresh() {
	d.mu.Lock()
	doMic := !d.micRefreshing && (d.micChecked.IsZero() || time.Since(d.micChecked) >= 5*time.Second)
	if doMic {
		d.micRefreshing = true
	}
	doVDD := !d.vddRefreshing && (d.vddChecked.IsZero() || time.Since(d.vddChecked) >= 5*time.Second)
	if doVDD {
		d.vddRefreshing = true
	}
	d.mu.Unlock()
	if doMic {
		go func() {
			dev, prob := capture.MicStatus()
			d.mu.Lock()
			d.micDevice, d.micProblem = dev, prob
			d.micChecked = time.Now()
			d.micRefreshing = false
			d.mu.Unlock()
		}()
	}
	if doVDD {
		go func() {
			inst, detail := capture.VDDStatus()
			d.mu.Lock()
			d.vddInstalled, d.vddDetail = inst, detail
			d.vddChecked = time.Now()
			d.vddRefreshing = false
			d.mu.Unlock()
		}()
	}
}

// SetServiceBridge attaches the Windows SCM / headless setup bridge.
func (d *Desktop) SetServiceBridge(b ServiceBridge) {
	d.mu.Lock()
	d.serviceBridge = b
	d.mu.Unlock()
}

// SetServiceMode marks this Desktop instance as the LocalSystem service agent
// itself so it persists shared status and peers snapshots to ProgramData.
func (d *Desktop) SetServiceMode(enabled bool) {
	d.mu.Lock()
	d.serviceMode = enabled
	d.policy = newPolicyStore(enabled)
	d.toolsPolicy = newToolsPolicyStore()
	if enabled {
		d.ownerInvitesPath = ""
		d.ownerInvites = nil
		d.customName = loadCustomDeviceName(true)
		d.name = effectiveDeviceName(d.customName, d.defaultName)
		d.network = loadDesktopNetwork(true)
		network := d.network
		d.status.Name = d.name
		d.status.CustomName = d.customName
		d.status.DefaultName = d.defaultName
		d.status.Network = &network
		InitAudioMutePref()
	}
	d.mu.Unlock()
}

func (d *Desktop) serviceState() (installed, running bool) {
	d.mu.Lock()
	bridge := d.serviceBridge
	svcMode := d.serviceMode
	d.mu.Unlock()
	if svcMode {
		return true, true
	}
	if bridge == nil {
		return false, false
	}
	return bridge.ServiceStatus()
}

func (d *Desktop) Status() DesktopStatus {
	svcInstalled, svcRunning := d.serviceState()
	d.mu.Lock()
	// The service may have come back since the GUI started. An existing
	// session can finish, but an idle desktop must release discovery.
	if svcRunning && !d.serviceMode && d.run != nil && d.status.State != "connected" {
		d.run.cancel()
	}
	status := d.status
	status.PairedPeerCount = len(d.ownerInvites)
	var listener *host
	var search *discovery.Service
	if d.run != nil && d.run.ctx.Err() == nil {
		listener, search = d.run.host, d.run.search
	}
	micDevice, micProblem := d.micDevice, d.micProblem
	vddInstalled, vddDetail := d.vddInstalled, d.vddDetail
	svcMode := d.serviceMode
	d.mu.Unlock()
	d.triggerProbeRefresh()
	screenOK, accessOK := capture.PlatformPermissions()
	screenPending := !screenOK && capture.ScreenPermissionPendingRestart()
	if runtime.GOOS == "darwin" {
		d.mu.Lock()
		changed := d.permInit && (d.lastScreenOK != screenOK || d.lastScreenPend != screenPending || d.lastAccessOK != accessOK)
		d.permInit = true
		d.lastScreenOK = screenOK
		d.lastScreenPend = screenPending
		d.lastAccessOK = accessOK
		d.mu.Unlock()
		if changed {
			log.Printf("[perm] macOS 权限状态更新: screen=%v pendingRestart=%v access=%v (%s)", screenOK, screenPending, accessOK, capture.PlatformPermissionsDetail())
		}
	}
	status.AppVersion = update.BuildVersion
	status.RelayAvailable = d.relay.enabled.Load()
	if notice := d.relay.notice.Load(); notice != nil {
		status.RelayNotice = *notice
	}
	status.RememberedControllers = d.remembered.count()
	status.Platform = runtime.GOOS
	status.ScreenPermission = screenOK
	status.ScreenPermissionPendingRestart = screenPending
	status.AccessibilityPermission = accessOK
	status.MicDevice, status.MicProblem = micDevice, micProblem
	status.VDDInstalled, status.VDDDetail = vddInstalled, vddDetail
	status.ServiceInstalled, status.ServiceRunning = svcInstalled, svcRunning
	status.ServiceManaged = !svcMode && svcRunning && listener == nil && search == nil

	var serviceNetwork *DesktopNetworkSettings
	if search != nil {
		status.Devices = search.Devices()
	} else if status.ServiceManaged {
		d.mu.Lock()
		d.stopPassive()
		d.mu.Unlock()
		status.Error, status.Detail, status.Invite, status.Address = "", "", "", ""
		status.PairingAddresses, status.Devices = nil, []discovery.Device{}
		if snap, ok := readServiceStatusSnapshot(); ok {
			status.Detail = snap.Detail
			if snap.State != "" {
				status.State = snap.State
			} else {
				status.State = "waiting"
			}
			if snap.Name != "" {
				status.Name = snap.Name
				if snap.Name != status.DefaultName {
					status.CustomName = snap.Name
				} else {
					status.CustomName = ""
				}
			}
			status.Address = snap.Address
			status.PairingAddresses = snap.PairingAddresses
			status.Invite = snap.Invite
			if snap.Network != nil {
				network := *snap.Network
				status.Network = &network
				serviceNetwork = &network
			}
			status.ServiceVersion = snap.Version
			status.Interactive = snap.Interactive
			if snap.Invite == "" && snap.Address != "" {
				status.ServiceOwnerMissing = serviceOwnerMissing()
			}
			if snap.Devices != nil {
				status.Devices = snap.Devices
			}
			d.observeServiceState(status.State, snap.ActivePeer)
		} else {
			status.State = "starting"
			d.observeServiceState(status.State, "")
		}
	} else if !svcMode && !svcRunning {
		d.readPassiveDevices(&status)
	}
	if !svcMode {
		overlay := d.serviceOverlayDevices(serviceNetwork)
		status.Devices = mergeServiceDevices(status.Devices, overlay)
		if !status.ServiceManaged || serviceNetwork != nil {
			status.OverlayNotice = overlayNotice(status.Network, status.Devices)
		}
	}
	if listener != nil {
		status.Request = listener.pendingRequest()
		if status.State == "connected" && listener.options.approvals && !listener.options.restrictedHost && listener.allowFiles() {
			listener.mu.Lock()
			if active := listener.active; active != nil && active.ctx.Err() == nil {
				status.FileShareSession = active.id
			}
			listener.mu.Unlock()
		}
		invites := listener.pairingInvites()
		status.PairingAddresses = pairingAddresses(invites)
		if len(invites) > 0 {
			status.Invite, status.Address = invites[0].String(), invites[0].Address.String()
		} else {
			status.Invite, status.Address = "", ""
		}
	}
	if len(status.Devices) > 0 {
		status.Devices = append([]discovery.Device(nil), status.Devices...)
		d.mu.Lock()
		for i := range status.Devices {
			p := &status.Devices[i]
			p.Paired = false
			if fp, err := hex.DecodeString(p.ID); err == nil && len(fp) == 32 {
				_, p.Paired = d.ownerInvites[[32]byte(fp)]
			}
		}
		d.mu.Unlock()
	}
	status.SyncUpdatePeerCount = d.countSyncUpdatePeers(status.Devices)
	return status
}

func (d *Desktop) observeServiceState(state, peer string) {
	d.mu.Lock()
	prevState, prevPeer := d.lastSvcState, d.lastSvcPeer
	if prevState == state && prevPeer == peer {
		d.mu.Unlock()
		return
	}
	d.lastSvcState, d.lastSvcPeer = state, peer
	d.mu.Unlock()
	if prevState == "" && state != "connected" {
		return
	}
	if prevState == "" {
		log.Printf("[service-status] 无人值守服务当前处于被控状态 (state=%s peer=%s)", state, peer)
		return
	}
	log.Printf("[service-status] 无人值守服务状态变更: %s -> %s (peer=%s)", prevState, state, peer)
}

func (d *Desktop) discoveredDevices() []discovery.Device {
	d.mu.Lock()
	var search *discovery.Service
	if d.run != nil && d.run.ctx.Err() == nil {
		search = d.run.search
	} else {
		search = d.passive
	}
	svcMode := d.serviceMode
	d.mu.Unlock()
	if search != nil {
		return search.Devices()
	}
	if !svcMode {
		if _, running := d.serviceState(); running {
			if snap, ok := readServiceStatusSnapshot(); ok {
				for i := range snap.Devices {
					if snap.Devices[i].Fingerprint == "" {
						snap.Devices[i].Fingerprint = snap.Devices[i].ID
					}
				}
				return mergeServiceDevices(snap.Devices, d.serviceOverlayDevices(snap.Network))
			}
		}
	}
	return nil
}

func (d *Desktop) readPassiveDevices(status *DesktopStatus) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil || d.ctx.Err() != nil || d.headlessBusy {
		return
	}
	if d.passive == nil && time.Since(d.lastListen) >= 5*time.Second {
		d.lastListen = time.Now()
		scope := d.network.Scope
		if scope == "" {
			scope = pairing.ScopePrivate
		}
		allowed := d.network.CIDRs
		d.passive, _ = discovery.ListenWithOptions(d.ctx, discovery.Options{
			AllowPeer:    func(ip netip.Addr) bool { return pairing.IsAllowedPeer(ip, allowed) },
			ProbeTargets: d.discoveryProbeTargets(d.ctx, scope),
		})
	}
	if d.passive != nil {
		status.Devices = d.passive.Devices()
	} else {
		status.DiscoveryError = fmt.Sprintf("无法监听本机 UDP %d。请检查是否已打开另一份邻桌，也可使用配对链接。", discovery.Port)
	}
}

// Caller holds d.mu when handing UDP discovery to the active host or service.
func (d *Desktop) stopPassive() {
	if d.passive != nil {
		d.passive.Close()
		d.passive = nil
	}
	d.lastListen = time.Time{}
}

func (d *Desktop) isServiceMode() bool {
	d.mu.Lock()
	svcMode := d.serviceMode
	d.mu.Unlock()
	return svcMode
}

func (d *Desktop) Start() DesktopStatus {
	if runtime.GOOS == "darwin" {
		saveDarwinHostPaused(false)
	} else if runtime.GOOS == "windows" {
		d.mu.Lock()
		if !d.serviceMode {
			if err := d.setWindowsShareOnLaunchLocked(true); err != nil {
				log.Printf("[host] 无法保存启动被控设置: %v", err)
			}
		}
		d.mu.Unlock()
	}
	status, _ := d.start(0)
	return status
}

// StartDarwinHostIfReady automatically enables macOS host mode on startup when
// Screen Recording and Accessibility permissions are already granted and the
// user did not explicitly pause host sharing.
func (d *Desktop) StartDarwinHostIfReady() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	screenOK, accessOK := capture.PlatformPermissions()
	if !screenOK || !accessOK || loadDarwinHostPaused() {
		return false
	}
	d.Start()
	return true
}

// StartWindowsHostIfReady automatically enables Windows desktop host mode on
// startup only when no unattended service is installed. During updates the
// service can be stopped briefly. Do not advertise a different identity or
// switch to the ordinary desktop's more permissive LAN policy in that window.
func (d *Desktop) StartWindowsHostIfReady() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	if installed, running := d.serviceState(); installed || running {
		return false
	}
	if loadWindowsHostPaused() {
		log.Printf("[host] 启动被控设置已关闭，可在设置 → 被控中开启")
		return false
	}
	_, _ = d.start(0)
	return true
}

// StartSharingIfConfigured is called once by the Linux executable after its
// local UI is ready. Refreshing the page or pausing sharing cannot trigger it.
func (d *Desktop) StartSharingIfConfigured() {
	d.mu.Lock()
	enabled := d.status.ShareOnLaunch
	d.mu.Unlock()
	if enabled {
		d.Start()
	}
}

func (d *Desktop) setWindowsShareOnLaunchLocked(enabled bool) error {
	if err := saveWindowsHostPaused(!enabled); err != nil {
		return err
	}
	d.status.ShareOnLaunch = enabled
	return nil
}

func (d *Desktop) SetShareOnLaunch(enabled bool) (DesktopStatus, error) {
	if runtime.GOOS == "windows" {
		if installed, running := d.serviceState(); installed || running {
			return DesktopStatus{}, errors.New("已安装无人值守服务，系统服务负责启动被控")
		}
	}
	d.mu.Lock()
	var err error
	switch runtime.GOOS {
	case "windows":
		err = d.setWindowsShareOnLaunchLocked(enabled)
	case "linux":
		err = saveDesktopPreference("share-on-launch", strconv.FormatBool(enabled)+"\n")
		if err == nil {
			d.status.ShareOnLaunch = enabled
		}
	default:
		err = errors.New("当前系统不支持此设置")
	}
	d.mu.Unlock()
	if err != nil {
		return DesktopStatus{}, fmt.Errorf("无法保存启动共享设置：%w", err)
	}
	return d.Status(), nil
}

// StartOnPort remembers the user's Linux sharing port before starting the listener.
func (d *Desktop) StartOnPort(port uint16) (DesktopStatus, error) {
	if runtime.GOOS != "linux" || port == 0 {
		return DesktopStatus{}, errors.New("请为 Linux 被控端选择 1 到 65535 之间的端口")
	}
	return d.start(port)
}

func (d *Desktop) start(port uint16) (DesktopStatus, error) {
	_, svcRunning := d.serviceState()
	d.mu.Lock()
	svcMode := d.serviceMode
	if !svcMode && svcRunning {
		d.mu.Unlock()
		return d.Status(), nil
	}
	if port != 0 && port != d.listenPort {
		if d.run != nil {
			d.mu.Unlock()
			return DesktopStatus{}, errors.New("请暂停本机被控后再更改端口")
		}
		if err := saveDesktopPort(port); err != nil {
			d.mu.Unlock()
			return DesktopStatus{}, fmt.Errorf("无法保存被控端口：%w", err)
		}
		d.listenPort = port
	}
	if d.run == nil && d.ctx.Err() == nil {
		d.stopPassive()
		ctx, cancel := context.WithCancel(d.ctx)
		run := &desktopRun{ctx: ctx, cancel: cancel, done: make(chan struct{})}
		d.run = run
		d.status = d.statusFor("starting")
		go d.serve(run)
	}
	d.mu.Unlock()
	return d.Status(), nil
}

func (d *Desktop) Stop() DesktopStatus {
	return d.stop(true)
}

func (d *Desktop) stop(persistPaused bool) DesktopStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil {
		// Idle stop requests, shutdown and service handoff are not user
		// decisions to disable sharing on the next launch.
		if persistPaused && !d.serviceMode && d.run.ctx.Err() == nil {
			switch runtime.GOOS {
			case "darwin":
				saveDarwinHostPaused(true)
			case "windows":
				if err := d.setWindowsShareOnLaunchLocked(false); err != nil {
					log.Printf("[host] 无法保存暂停被控设置: %v", err)
				}
			}
		}
		d.status = d.statusFor("stopping")
		d.run.cancel()
	} else {
		d.status.Error = ""
	}
	return d.status
}

func (d *Desktop) ForgetControllers() error {
	d.mu.Lock()
	p := d.policy
	remembered := d.remembered
	d.mu.Unlock()
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if id := p.report.CurtainFor; id != "" && id != "owner" {
			next := p.report
			next.CurtainFor = ""
			if err := p.save(next); err != nil {
				return err
			}
		}
	}
	if err := remembered.clear(); err != nil {
		return err
	}
	d.hintStore().clear()
	d.RecordSecurityAudit(SecurityAuditEntry{
		Kind:    "trust",
		Peer:    "local",
		Action:  "peers_cleared",
		Outcome: "ok",
		Detail:  "已清除全部已记住免确认设备",
	})
	return nil
}

func (d *Desktop) Approve(id string, allow, remember bool) error {
	d.mu.Lock()
	var listener *host
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
	}
	d.mu.Unlock()
	if listener == nil {
		return errors.New("本机已停止接受连接")
	}
	return listener.approve(id, allow, remember)
}

// InstallVirtualMic downloads and installs the official VB-Audio Virtual Cable
// driver on this Windows host, then refreshes cached microphone status.
func (d *Desktop) InstallVirtualMic(ctx context.Context) (DesktopStatus, error) {
	d.mu.Lock()
	if d.micInstalling {
		d.mu.Unlock()
		return d.Status(), errors.New("虚拟麦克风驱动正在安装中，请稍候")
	}
	d.micInstalling = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.micInstalling = false
		d.micChecked = time.Time{} // Force fresh WASAPI probe on next Status().
		d.mu.Unlock()
	}()
	err := capture.InstallVBCable(ctx)
	dev, prob := capture.MicStatus()
	d.mu.Lock()
	d.micDevice, d.micProblem = dev, prob
	d.micChecked = time.Now()
	d.mu.Unlock()
	return d.Status(), err
}

// InstallVirtualDisplay downloads and installs the Microsoft WHQL-signed Parsec
// Virtual Display Driver for headless Windows hosts.
func (d *Desktop) InstallVirtualDisplay(ctx context.Context) (DesktopStatus, error) {
	d.mu.Lock()
	if d.headlessBusy {
		d.mu.Unlock()
		return d.Status(), errors.New("正在配置无显示器或虚拟屏组件，请稍候")
	}
	d.headlessBusy = true
	bridge := d.serviceBridge
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.headlessBusy = false
		d.vddChecked = time.Time{}
		d.mu.Unlock()
	}()
	var err error
	if bridge != nil {
		err = bridge.SetupHeadless(ctx, true, false, "")
	} else {
		err = capture.InstallVDD(ctx)
	}
	inst, detail := capture.VDDStatus()
	d.mu.Lock()
	d.vddInstalled, d.vddDetail = inst, detail
	d.vddChecked = time.Now()
	d.mu.Unlock()
	return d.Status(), err
}

// SetupHeadless installs the Parsec Virtual Display Driver and/or registers the
// LocalSystem LinzhuoService in a single elevated step. When the service starts,
// the user-session host listener yields cleanly so there is no port collision.
func (d *Desktop) SetupHeadless(ctx context.Context, installVDD, installService bool) (DesktopStatus, error) {
	d.mu.Lock()
	if d.headlessBusy {
		d.mu.Unlock()
		return d.Status(), errors.New("正在配置无人值守与虚拟显示器，请稍候")
	}
	bridge := d.serviceBridge
	wasSharing := d.run != nil && d.run.ctx.Err() == nil
	d.headlessBusy = true
	if installService {
		d.stopPassive()
	}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.headlessBusy = false
		d.vddChecked = time.Time{}
		d.mu.Unlock()
	}()
	if bridge == nil {
		return d.Status(), errors.New("当前平台或运行方式不支持无人值守系统服务")
	}
	ffmpegPath := locateExistingFFmpeg()
	if installService {
		// Stop the user-session host first so LinzhuoService can bind UDP 48732
		// cleanly on startup without any race (do not mark user as paused).
		d.stop(false)
		d.waitRunStopped(4 * time.Second)
	}
	err := bridge.SetupHeadless(ctx, installVDD, installService, ffmpegPath)
	if err != nil && installService && wasSharing {
		// If setup failed or user canceled UAC, restore the user-session host.
		if _, running := d.serviceState(); !running {
			_, _ = d.start(0)
		}
	}
	return d.Status(), err
}

// UninstallService stops and removes the LocalSystem LinzhuoService and
// leaves normal desktop sharing under the user's start/stop control.
func (d *Desktop) UninstallService(ctx context.Context) (DesktopStatus, error) {
	d.mu.Lock()
	if d.headlessBusy {
		d.mu.Unlock()
		return d.Status(), errors.New("正在处理无人值守服务变更，请稍候")
	}
	bridge := d.serviceBridge
	d.headlessBusy = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.headlessBusy = false
		d.mu.Unlock()
	}()
	if bridge == nil {
		return d.Status(), errors.New("当前不支持卸载系统服务")
	}
	if err := bridge.UninstallService(ctx); err != nil {
		return d.Status(), err
	}
	return d.Status(), nil
}

func (d *Desktop) waitRunStopped(timeout time.Duration) {
	d.mu.Lock()
	run := d.run
	d.mu.Unlock()
	if run == nil {
		return
	}
	select {
	case <-run.done:
	case <-time.After(timeout):
	}
}

// LocalServiceVersion reads only a live agent's report, never the file on disk.
func (d *Desktop) LocalServiceVersion() (bool, string) {
	installed, running := d.serviceState()
	if running {
		if s, ok := readServiceStatusSnapshot(); ok {
			return true, s.Version
		}
	}
	return installed || running, ""
}

func readServiceStatusSnapshot() (ServiceStatusSnapshot, bool) {
	path := diag.ServiceStatusPath()
	if path == "" {
		return ServiceStatusSnapshot{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ServiceStatusSnapshot{}, false
	}
	var snap ServiceStatusSnapshot
	if json.Unmarshal(data, &snap) != nil {
		return ServiceStatusSnapshot{}, false
	}
	if age := time.Since(snap.UpdatedAt); age > 20*time.Second || age < -5*time.Second {
		return ServiceStatusSnapshot{}, false
	}
	pairingAddress := snap.PairingAddress
	if pairingAddress == "" {
		pairingAddress = snap.Address
	}
	snap.Invite = readServiceInvite(snap.PairingInstance, pairingAddress)
	if snap.Address != pairingAddress {
		snap.Invite = retargetServiceInvite(snap.Invite, snap.Address)
	}
	return snap, true
}

func retargetServiceInvite(raw, address string) string {
	invite, err := pairing.Parse(raw)
	if err != nil {
		return ""
	}
	invite, err = invite.WithEndpoint(address)
	if err != nil {
		return ""
	}
	return invite.String()
}

func writeServiceStatusSnapshot(path string, snap ServiceStatusSnapshot) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		_ = os.WriteFile(path, data, 0o644)
	}
}

func (d *Desktop) statusFor(state string) DesktopStatus {
	network := d.network
	return DesktopStatus{
		Available:     true,
		ListenPort:    d.listenPort,
		Network:       &network,
		ShareOnLaunch: d.status.ShareOnLaunch,
		State:         state,
		Name:          d.name,
		DefaultName:   d.defaultName,
		CustomName:    d.customName,
		Devices:       []discovery.Device{},
	}
}

func (d *Desktop) Close() {
	d.closeWebShare()
	d.closeRelay()
	d.cancel()
	d.mu.Lock()
	run := d.run
	d.stopPassive()
	d.serviceOverlay.stop()
	d.mu.Unlock()
	if run != nil {
		<-run.done
	}
}

func (d *Desktop) serve(run *desktopRun) {
	defer run.cancel()
	problem := d.serveUntilStopped(run, d.runHost)
	d.mu.Lock()
	defer d.mu.Unlock()
	if run.ctx.Err() != nil {
		problem = ""
	}
	d.status = d.statusFor("idle")
	d.status.Error = problem
	d.run = nil
	close(run.done)
}

// The SCM supervises the agent process, not the LAN listener inside it. Keep
// the same cancellation handle across attempts so Stop, Close and handoff to
// the service also cancel a pending retry. A desktop outside Windows retains
// its existing manual retry / permission flow.
func (d *Desktop) serveUntilStopped(run *desktopRun, attempt func(*desktopRun) string) string {
	retry := d.isServiceMode() || runtime.GOOS == "windows"
	delay := time.Second
	for run.ctx.Err() == nil {
		problem := attempt(run)
		if !retry || problem == "" || run.ctx.Err() != nil {
			return problem
		}
		d.mu.Lock()
		if run.ctx.Err() != nil || d.run != run {
			d.mu.Unlock()
			return ""
		}
		if run.host != nil {
			delay = time.Second
		}
		run.host, run.search = nil, nil
		d.status = d.statusFor("starting")
		detail := fmt.Sprintf("%s %d 秒后自动重试。", problem, int(delay/time.Second))
		d.status.Detail = detail
		service := d.serviceMode
		d.mu.Unlock()
		log.Printf("[host] %s", detail)
		if service {
			writeServiceStatusSnapshot(diag.ServiceStatusPath(), ServiceStatusSnapshot{
				OwnerPID: os.Getpid(), Version: update.BuildVersion, UpdatedAt: time.Now(),
				State: "starting", Detail: detail, Name: d.DeviceName(),
			})
		}
		select {
		case <-run.ctx.Done():
			return ""
		case <-time.After(delay):
			delay = min(2*delay, 15*time.Second)
		}
	}
	return ""
}

// At boot an IPv6 link-local address may appear before DHCP assigns IPv4.
// Keep the announcement identity ready even then. The wildcard is only a
// discovery placeholder for the shared port, never a listener or an invite.
// Both announcements and probe replies follow the live listener set.
func (n *networkListeners) desktopDiscovery(name string, invite pairing.Invite) (discovery.Device, discovery.Options) {
	address := invite.Address
	if !address.Addr().Is4() {
		address = netip.AddrPortFrom(netip.IPv4Unspecified(), address.Port())
	}
	device := discovery.Device{
		Name: name, Address: address.String(), Fingerprint: hex.EncodeToString(invite.Fingerprint[:]),
	}
	return device, discovery.Options{
		AllowLocal: n.hasLocal,
		AllowPeer: func(peer netip.Addr) bool {
			// An IPv6 listener alone cannot authorize IPv4 probe replies.
			n.mu.RLock()
			defer n.mu.RUnlock()
			for _, binding := range n.bindings {
				if binding.ready.Load() && binding.local.Addr().Is4() && binding.allows(peer) {
					return true
				}
			}
			return false
		},
	}
}

func (d *Desktop) runHost(run *desktopRun) string {
	ctx, cancel := context.WithCancel(run.ctx)
	defer cancel()
	if ctx.Err() != nil {
		return ""
	}
	scope, allowedCIDRs := d.networkSettings()
	ip, err := desktopAddress(ctx, scope)
	if err != nil {
		log.Printf("选择局域网地址失败: %v", err)
		return "没有找到符合当前网络范围的私有地址。请检查网线、Wi-Fi 或组网连接。"
	}
	ffmpeg, err := desktopFFmpeg(ctx, func(progress capture.RuntimeProgress) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if ctx.Err() == nil {
			p := progress
			d.status.RuntimeProgress = &p
			if progress.Phase == "extracting" {
				d.status.Detail = "下载完成，正在校验并解压 FFmpeg 视频组件…"
			} else if runtime.GOOS == "darwin" {
				d.status.Detail = "首次运行正在下载 macOS FFmpeg 视频组件（约 30 MiB），完成后自动开启远控。"
			} else {
				d.status.Detail = "首次运行正在下载 FFmpeg 精简视频组件（约 39 MiB），完成后自动开启远控。"
			}
		}
	})
	if err != nil {
		log.Printf("查找 FFmpeg 失败: %v", err)
		if (runtime.GOOS == "windows" && runtime.GOARCH == "amd64") || runtime.GOOS == "darwin" {
			return "无法准备 FFmpeg。请检查网络连接并重试，也可以先在本机安装 FFmpeg。"
		}
		return "没有找到 FFmpeg。请在本机安装 FFmpeg 后重试。"
	}
	if usesPortal() {
		d.mu.Lock()
		d.status.Detail = "请在系统共享窗口中确认共享范围，并允许键鼠控制。"
		d.mu.Unlock()
	}
	device, stream, err := openHostDesktop(ctx, run.cancel, ffmpeg)
	if err != nil {
		log.Printf("初始化桌面共享失败: %v", err)
		if runtime.GOOS == "linux" {
			return err.Error()
		}
		return "无法初始化键鼠控制。请在已登录的桌面中启动应用，并检查系统权限。"
	}
	defer device.Close()
	if ctx.Err() != nil {
		return ""
	}
	currentName := d.DeviceName()
	d.mu.Lock()
	serviceMode := d.serviceMode
	port := d.listenPort
	d.mu.Unlock()
	if serviceMode {
		port = DefaultPort
	}
	identityPath, err := desktopPreferencePath("host-identity.pem")
	if err != nil && !serviceMode {
		return "无法定位本机配对证书的保存位置。"
	}
	options := Options{
		Listen:          netip.AddrPortFrom(ip, port),
		MultiInterface:  true,
		NetworkScope:    scope,
		AllowedCIDRs:    allowedCIDRs,
		identityPath:    identityPath,
		FFmpeg:          ffmpeg,
		Encoder:         "auto",
		approvals:       runtime.GOOS != "linux",
		confirmRequests: runtime.GOOS == "linux",
		remembered:      d.remembered,
		policy:          d.policy,
		toolsPolicy:     d.toolsPolicy,
		securityAudit:   d.auditRing(),
		peerHints:       d.hintStore(),
		serviceMode:     serviceMode,
		requireInvite:   elevatedDesktop(),
		restrictedHost:  runtime.GOOS == "linux",
		deviceName:      currentName,
		onRename:        d.applyLocalRename,
		relayReadback:   d.relay.readback.Load,
		peers: func() []diag.PeerInfo {
			d.mu.Lock()
			var search *discovery.Service
			if d.run != nil && d.run.ctx.Err() == nil {
				search = d.run.search
			}
			d.mu.Unlock()
			return discoveryPeers(search)
		},
		updater: func() UpdateController {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.updater
		},
		onSession: func(connected bool, problem string) {
			d.mu.Lock()
			defer d.mu.Unlock()
			if ctx.Err() == nil {
				d.status.State = "waiting"
				if connected {
					d.status.State = "connected"
				}
				d.status.Error = problem
			}
		},
	}
	var background sync.WaitGroup
	var search *discovery.Service
	err = serve(ctx, options, device, stream, log.Default(), func(invite pairing.Invite, listener *host) {
		curName := d.DeviceName()
		self := selfPeerInfo(curName, invite.Address.String(), invite.Fingerprint)
		startDiscovery := func() (*discovery.Service, error) {
			localDev, discOpts := listener.listeners.desktopDiscovery(curName, invite)
			discOpts.ProbeTargets = d.discoveryProbeTargets(ctx, scope)
			localDev.OS, localDev.Version = runtime.GOOS, update.BuildVersion
			discOpts.ProxyPort = listener.options.policy.proxyPort
			return discovery.StartWithOptions(ctx, localDev, discOpts)
		}
		started, searchErr := startDiscovery()
		if searchErr == nil {
			search = started
		}
		d.mu.Lock()
		if ctx.Err() == nil {
			run.host, run.search = listener, started
			d.status = d.statusFor("waiting")
			d.status.Invite, d.status.Address = invite.String(), invite.Address.String()
			if searchErr != nil {
				log.Printf("局域网自动发现启动失败（将在后台自动重试）: %v", searchErr)
				d.status.DiscoveryError = "正在重试开启局域网自动发现，也可先用配对链接连接。"
			}
			background.Go(func() { d.syncPeersSnapshot(ctx, run, self) })
			if curtainTrialEnabled {
				background.Go(func() { d.runCurtainTrial(ctx, serviceMode) })
			}
		}
		d.mu.Unlock()
		if searchErr != nil {
			background.Go(func() {
				delay := 1500 * time.Millisecond
				for attempt := 1; attempt <= 5 || serviceMode; attempt++ {
					select {
					case <-ctx.Done():
						return
					case <-time.After(delay):
					}
					retry, retryErr := startDiscovery()
					if retryErr != nil {
						if attempt >= 5 {
							delay = min(2*delay, 15*time.Second)
						}
						continue
					}
					search = retry
					d.mu.Lock()
					if ctx.Err() == nil && d.run == run {
						run.search = retry
						d.status.DiscoveryError = ""
					}
					d.mu.Unlock()
					log.Printf("局域网自动发现已自动恢复（第 %d 次重试）", attempt)
					return
				}
				d.mu.Lock()
				if ctx.Err() == nil && d.run == run {
					d.status.DiscoveryError = "无法开启自动发现，可通过配对链接手动连接。"
				}
				d.mu.Unlock()
			})
		}
	})
	// Stop stale discovery and snapshot writers before publishing a retry or
	// handing the listener back to the service.
	cancel()
	background.Wait()
	if search != nil {
		search.Close()
	}
	if err != nil {
		log.Printf("局域网被控端退出: %v", err)
		var op *net.OpError
		if runtime.GOOS == "linux" && errors.As(err, &op) && op.Op == "listen" {
			return fmt.Sprintf("无法监听 %s 的被控端口 %d（%s）。请检查端口占用或权限，也可更换端口后重新开启。", ip, port, strings.ToUpper(op.Net))
		}
		return "无法开启局域网被控端。请检查网络连接和专用网络防火墙，再重试。"
	}
	return ""
}

func computerName() string {
	name, _ := os.Hostname()
	name = strings.TrimSpace(strings.Map(func(character rune) rune {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return -1
		}
		return character
	}, name))
	if runes := []rune(name); len(runes) > 64 {
		name = strings.TrimSpace(string(runes[:64]))
	}
	for len(name) > 128 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	name = strings.TrimSpace(name)
	if !validComputerName(name) {
		return "Linzhuo"
	}
	return name
}

func desktopAddress(ctx context.Context, scope pairing.NetworkScope) (netip.Addr, error) {
	choice, _ := netinfo.Preferred(ctx)
	if scope == pairing.ScopeLAN && !choice.Physical() {
		choice = netinfo.Interface{}
		for _, nic := range netinfo.Ranked(netinfo.Interfaces()) {
			if nic.Physical() {
				choice = nic
				break
			}
		}
	}
	if !choice.Addr.IsValid() {
		return netip.Addr{}, errors.New("no active private network address")
	}
	log.Printf("局域网地址 %s（%s，%s）", choice.Addr, choice.Name, choice.Link)
	return choice.Addr, nil
}

// LocateExistingFFmpeg returns an already-installed or cached FFmpeg binary
// path if one is available on this machine, or "" otherwise.
func LocateExistingFFmpeg() string {
	return locateExistingFFmpeg()
}

func locateExistingFFmpeg() string {
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name = "ffmpeg.exe"
	}
	if executable, err := os.Executable(); err == nil {
		packaged := filepath.Join(filepath.Dir(executable), "runtime", name)
		if path, err := exec.LookPath(packaged); err == nil {
			return path
		}
	}
	if serviceDir := diag.ServiceDataDir(); serviceDir != "" {
		for _, sub := range []string{
			filepath.Join(serviceDir, "runtime", name),
			filepath.Join(serviceDir, "runtime", "ffmpeg-9.1", name),
			filepath.Join(serviceDir, "runtime", "ffmpeg-8.1.4-win32", name),
		} {
			if path, err := exec.LookPath(sub); err == nil {
				return path
			}
		}
		if data, err := os.ReadFile(filepath.Join(serviceDir, "config.json")); err == nil {
			var cfg struct {
				FFmpegPath string `json:"ffmpegPath"`
			}
			if json.Unmarshal(data, &cfg) == nil && cfg.FFmpegPath != "" {
				if path, err := exec.LookPath(cfg.FFmpegPath); err == nil {
					return path
				}
			}
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	if cache, err := os.UserCacheDir(); err == nil {
		var cachedCandidates []string
		if runtime.GOOS == "darwin" {
			cachedCandidates = append(cachedCandidates,
				filepath.Join(cache, "Linzhuo", "runtime", "ffmpeg-macos-"+runtime.GOARCH, name),
			)
		} else if runtime.GOOS == "windows" {
			cachedCandidates = append(cachedCandidates,
				filepath.Join(cache, "Linzhuo", "runtime", "ffmpeg-9.1", name),
			)
		}
		cachedCandidates = append(cachedCandidates, filepath.Join(cache, "Linzhuo", "runtime", name))
		for _, candidate := range cachedCandidates {
			if path, err := exec.LookPath(candidate); err == nil {
				return path
			}
		}
	}
	if runtime.GOOS == "darwin" {
		// macOS GUI apps launched from Finder have a minimal PATH that excludes Homebrew.
		for _, brewPath := range []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
			if path, err := exec.LookPath(brewPath); err == nil {
				return path
			}
		}
	}
	return ""
}

func desktopFFmpeg(ctx context.Context, onProgress func(capture.RuntimeProgress)) (string, error) {
	if usesPortal() {
		// Only the optional system-audio track uses FFmpeg on Wayland.
		return locateExistingFFmpeg(), nil
	}
	if existing := locateExistingFFmpeg(); existing != "" {
		return existing, nil
	}
	return capture.InstallFFmpeg(ctx, onProgress)
}
