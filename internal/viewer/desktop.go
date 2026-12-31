package viewer

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

// DesktopOptions configures optional platform integrations for StartDesktopWithOptions.
type DesktopOptions struct {
	ServiceBridge host.ServiceBridge
	// ReportRelay records that this instance advertised the feature, or
	// successfully handled a status request from the authenticated settings tab.
	ReportRelay func(statusRead bool)
	// ReportRelayState receives only diagnostic enums and presence, never proxy details.
	ReportRelayState func(state, verification string, proxyAppRunning bool)
	// OnBringToFront restores and activates the desktop window (e.g. when a
	// remote Hub pushes credentials and requests the local AI setup wizard).
	OnBringToFront func()
}

// StartDesktop starts the loopback server for the desktop shell and its host controls.
// The shell navigates to the complete launch URL. stop waits for an active host to exit.
func StartDesktop(ctx context.Context) (launchURL string, desktopHost *host.Desktop, stop func(), err error) {
	return StartDesktopWithOptions(ctx, DesktopOptions{})
}

// StartDesktopWithOptions starts the desktop loopback server with optional
// Windows unattended service integration.
func StartDesktopWithOptions(ctx context.Context, opts DesktopOptions) (launchURL string, desktopHost *host.Desktop, stop func(), err error) {
	ctx, cancel := context.WithCancel(ctx)
	dHost := host.NewDesktop(ctx)
	if opts.ServiceBridge != nil {
		dHost.SetServiceBridge(opts.ServiceBridge)
	}
	desktop := &desktopEndpoints{
		key:          rand.Text(),
		host:         dHost,
		hub:          newHubManagerWithOptions(ctx, dHost, hubManagerOptions{onBringToFront: opts.OnBringToFront}),
		kvm:          newKVMManager(ctx, dHost),
		files:        newFileManager(ctx, dHost),
		terminal:     newTerminalManager(ctx, dHost),
		tunnels:      newTunnelEndpoints(ctx, dHost),
		linuxDesktop: runtime.GOOS == "linux",
	}
	desktop.reportRelay = opts.ReportRelay
	desktop.reportRelayState = opts.ReportRelayState
	const preferredDesktopPort = 48733
	server, listener, origin, err := localServer(preferredDesktopPort, desktop)
	if err != nil {
		server, listener, origin, err = localServer(0, desktop)
	}
	if err != nil {
		cancel()
		desktop.tunnels.Close()
		desktop.terminal.Close()
		desktop.files.Close()
		desktop.kvm.Close()
		desktop.hub.Close()
		desktop.host.Close()
		return "", nil, nil, err
	}
	server.WriteTimeout = 30 * time.Second
	dHost.InitRelay()
	desktop.hub.StartIfEnabled()
	desktop.hub.StartLocalMCPAndWatch()
	desktop.kvm.StartIfEnabled()
	desktop.tunnels.StartEnabled()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer desktop.tunnels.Close()
		defer desktop.terminal.Close()
		defer desktop.files.Close()
		defer desktop.kvm.Close()
		defer desktop.hub.Close()
		defer desktop.host.Close()
		if err := serveLocal(ctx, server, listener); err != nil {
			log.Printf("本机界面服务退出: %v", err)
		}
	}()
	fragment := "#desktop="
	if desktop.linuxDesktop {
		fragment = "#share="
	}
	return origin + "/" + fragment + desktop.key, desktop.host, func() {
		cancel()
		<-done
	}, nil
}

type desktopEndpoints struct {
	reportRelay      func(bool)
	reportRelayState func(string, string, bool)
	relayReportMu    sync.Mutex
	relayReadID      uint64
	clipboardPace    transfer.ClipboardPacer
	key              string
	host             *host.Desktop
	hub              *hubManager
	kvm              *kvmManager
	files            *fileManager
	terminal         *terminalManager
	tunnels          *tunnelEndpoints
	linuxDesktop     bool
}

func (d *desktopEndpoints) register(routes *http.ServeMux, origin string) {
	routes.HandleFunc("GET /api/host/status", d.authorized(origin, func(w http.ResponseWriter, r *http.Request) {
		st := d.host.Status()
		writeDesktopStatus(w, st)
		if st.RelayAvailable && d.reportRelay != nil {
			d.reportRelay(false)
		}
	}))
	routes.HandleFunc("POST /api/host/stop", d.authorized(origin, desktopAction(d.host.Stop)))
	routes.HandleFunc("POST /api/host/request", d.authorized(origin, d.request))
	routes.HandleFunc("POST /api/host/approve", d.authorized(origin, d.approve))
	routes.HandleFunc("POST /api/host/forget-controllers", d.authorized(origin, d.forgetControllers))
	routes.HandleFunc("POST /api/host/network", d.authorized(origin, d.setNetwork))
	for _, method := range []string{"GET", "POST"} {
		routes.HandleFunc(method+" /api/host/access", d.authorized(origin, func(w http.ResponseWriter, r *http.Request) {
			var change *host.AccessChange
			if r.Method == http.MethodPost {
				r.Body = http.MaxBytesReader(w, r.Body, 2048)
				if signaling.ReadJSON(w, r, &change) != nil || change == nil {
					signaling.Error(w, 400, "权限设置无效")
					return
				}
			}
			report, err := d.host.ManageAccess(r.Context(), change)
			if err != nil {
				signaling.Error(w, 409, err.Error())
				return
			}
			signaling.JSON(w, 200, report)
		}))
	}
	routes.HandleFunc("GET /api/host/audio-mute", d.authorized(origin, func(w http.ResponseWriter, r *http.Request) {
		signaling.JSON(w, http.StatusOK, d.host.AudioMutePref(r.Context()))
	}))
	routes.HandleFunc("POST /api/host/audio-mute", d.authorized(origin, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MuteLocalSpeaker *bool `json:"muteLocalSpeaker"`
		}
		if signaling.ReadJSON(w, r, &req) != nil || req.MuteLocalSpeaker == nil {
			signaling.Error(w, http.StatusBadRequest, "扬声器静音设置无效")
			return
		}
		status, err := d.host.SetAudioMutePref(r.Context(), *req.MuteLocalSpeaker)
		if err != nil {
			signaling.Error(w, http.StatusConflict, err.Error())
			return
		}
		signaling.JSON(w, http.StatusOK, status)
	}))
	routes.HandleFunc("GET /api/host/logs", d.authorized(origin, d.logs))
	if d.hub != nil {
		routes.HandleFunc("GET /api/hub/config", d.authorized(origin, d.hub.handleLocalGetConfig))
		routes.HandleFunc("POST /api/hub/config", d.authorized(origin, d.hub.handleLocalPostConfig))
		routes.HandleFunc("POST /api/hub/sync-peer", d.authorized(origin, d.hub.handleLocalSyncPeer))
		routes.HandleFunc("GET /api/hub/local-mcp", d.authorized(origin, d.hub.handleLocalMCPStatus))
		routes.HandleFunc("POST /api/hub/clients/apply", d.authorized(origin, d.hub.handleLocalClientsApply))
		routes.HandleFunc("POST /api/hub/clients/remove", d.authorized(origin, d.hub.handleLocalClientRemove))
		routes.HandleFunc("POST /api/hub/setup-prompt/dismiss", d.authorized(origin, d.hub.handleLocalDismissSetupPrompt))
		routes.HandleFunc("GET /api/hub/events", d.authorized(origin, d.hub.handleLocalEvents))
		routes.HandleFunc("POST /api/hub/state", d.authorized(origin, d.hub.handleLocalState))
		routes.HandleFunc("POST /api/hub/reply", d.authorized(origin, d.hub.handleLocalReply))
		routes.HandleFunc("GET /api/hub/staged-file", d.authorized(origin, d.hub.handleLocalStagedFile))
		routes.HandleFunc("POST /api/hub/reply-file", d.authorized(origin, d.hub.handleLocalReplyFile))
		routes.HandleFunc("POST /api/hub/intervene", d.authorized(origin, d.hub.handleLocalIntervene))
		routes.HandleFunc("GET /api/hub/audit", d.authorized(origin, d.hub.handleLocalAudit))
	}
	if d.kvm != nil {
		routes.HandleFunc("GET /api/kvm/status", d.authorized(origin, d.kvm.handleLocalStatus))
		routes.HandleFunc("POST /api/kvm/config", d.authorized(origin, d.kvm.handleLocalConfig))
		routes.HandleFunc("POST /api/kvm/return", d.authorized(origin, d.kvm.handleLocalReturn))
		routes.HandleFunc("POST /api/kvm/pause", d.authorized(origin, d.kvm.handleLocalPause))
	}
	if d.files != nil {
		routes.HandleFunc("GET /api/fs/local/roots", d.authorized(origin, d.files.handleLocalRoots))
		routes.HandleFunc("GET /api/fs/local/list", d.authorized(origin, d.files.handleLocalList))
		routes.HandleFunc("POST /api/fs/local/mkdir", d.authorized(origin, d.files.handleLocalMkdir))
		routes.HandleFunc("GET /api/fs/local/preview", d.authorized(origin, d.files.handleLocalPreview))
		routes.HandleFunc("GET /api/fs/remote/roots", d.authorized(origin, d.files.handleRemoteRoots))
		routes.HandleFunc("GET /api/fs/remote/list", d.authorized(origin, d.files.handleRemoteList))
		routes.HandleFunc("POST /api/fs/remote/mkdir", d.authorized(origin, d.files.handleRemoteMkdir))
		routes.HandleFunc("POST /api/fs/remote/rename", d.authorized(origin, d.files.handleRemoteRename))
		routes.HandleFunc("POST /api/fs/remote/delete", d.authorized(origin, d.files.handleRemoteDelete))
		routes.HandleFunc("GET /api/fs/remote/preview", d.authorized(origin, d.files.handleRemotePreview))
		routes.HandleFunc("POST /api/fs/remote/upload-direct", d.authorized(origin, d.files.handleRemoteUploadDirect))
		routes.HandleFunc("POST /api/fs/transfer", d.authorized(origin, d.files.handleTransferStart))
		routes.HandleFunc("GET /api/fs/transfers", d.authorized(origin, d.files.handleTransferList))
		routes.HandleFunc("POST /api/fs/transfer/cancel", d.authorized(origin, d.files.handleTransferCancel))
	}
	for _, method := range []string{"GET", "POST"} {
		routes.HandleFunc(method+" /api/host/tools-policy", d.authorized(origin, func(w http.ResponseWriter, r *http.Request) {
			var change *host.ToolsPolicyChange
			if r.Method == http.MethodPost {
				r.Body = http.MaxBytesReader(w, r.Body, 1024)
				if signaling.ReadJSON(w, r, &change) != nil || change == nil {
					signaling.Error(w, http.StatusBadRequest, "被控工具权限参数无效")
					return
				}
			}
			result, err := d.host.ManageToolsPolicy(r.Context(), change)
			if err != nil {
				signaling.Error(w, http.StatusConflict, err.Error())
				return
			}
			signaling.JSON(w, http.StatusOK, result)
		}))
	}
	if d.terminal != nil {
		routes.HandleFunc("POST /api/terminal/open", d.authorized(origin, d.terminal.handleOpen))
		routes.HandleFunc("GET /api/terminal/events", d.authorized(origin, d.terminal.handleEvents))
		routes.HandleFunc("POST /api/terminal/input", d.authorized(origin, d.terminal.handleInput))
		routes.HandleFunc("POST /api/terminal/resize", d.authorized(origin, d.terminal.handleResize))
		routes.HandleFunc("POST /api/terminal/close", d.authorized(origin, d.terminal.handleClose))
	}
	if d.tunnels != nil {
		routes.HandleFunc("GET /api/tunnels", d.authorized(origin, d.tunnels.handleList))
		routes.HandleFunc("POST /api/tunnels", d.authorized(origin, d.tunnels.handleCreate))
		routes.HandleFunc("POST /api/tunnels/toggle", d.authorized(origin, d.tunnels.handleToggle))
		routes.HandleFunc("DELETE /api/tunnels", d.authorized(origin, d.tunnels.handleDelete))
	}
	routes.HandleFunc("GET /api/web-share/status", d.authorized(origin, d.handleWebShareStatus))
	routes.HandleFunc("POST /api/web-share/start", d.authorized(origin, d.handleWebShareStart))
	routes.HandleFunc("POST /api/web-share/stop", d.authorized(origin, d.handleWebShareStop))
	routes.HandleFunc("GET /api/security/overview", d.authorized(origin, d.handleSecurityOverview))
	routes.HandleFunc("POST /api/security/revoke-peer", d.authorized(origin, d.handleSecurityRevokePeer))
	routes.HandleFunc("POST /api/security/emergency-lockdown", d.authorized(origin, d.handleSecurityEmergencyLockdown))
	if !d.linuxDesktop || runtime.GOOS == "linux" {
		d.registerRelay(routes, origin)
	} else {
		routes.Handle("GET /api/host/relay/", http.NotFoundHandler())
	}
	if d.linuxDesktop || runtime.GOOS == "windows" {
		routes.HandleFunc("POST /api/host/share-on-launch", d.authorized(origin, d.setShareOnLaunch))
	}
	if d.linuxDesktop {
		routes.HandleFunc("POST /api/host/start", d.authorized(origin, d.startSharing))
		routes.Handle("POST /api/host/", http.NotFoundHandler())
		return
	}
	routes.HandleFunc("POST /api/host/start", d.authorized(origin, desktopAction(d.host.Start)))
	routes.HandleFunc("POST /api/host/name", d.authorized(origin, d.rename))
	routes.HandleFunc("POST /api/host/owner-link", d.authorized(origin, d.rememberOwnerLink))
	routes.HandleFunc("POST /api/host/wake", d.authorized(origin, d.wake))
	routes.HandleFunc("POST /api/host/files/share", d.authorized(origin, d.host.ShareFile))
	routes.HandleFunc("POST /api/host/files/receive", d.authorized(origin, receiveSharedFile))
	routes.HandleFunc("POST /api/host/clipboard/paste-files", d.authorized(origin, d.clipboardPasteFiles))
	routes.HandleFunc("POST /api/host/clipboard/pull-files", d.authorized(origin, d.clipboardPullFiles))
	routes.HandleFunc("POST /api/host/clipboard/quality", d.authorized(origin, d.clipboardQuality))
	routes.HandleFunc("POST /api/host/clipboard/direct-files", d.authorized(origin, d.clipboardDirectFiles))
	routes.HandleFunc("POST /api/host/clipboard/pull-image", d.authorized(origin, d.clipboardPullImage))
	routes.HandleFunc("POST /api/host/clipboard/paste-image", d.authorized(origin, d.clipboardPasteImage))
	routes.HandleFunc("GET /api/host/sync-update", d.authorized(origin, d.syncUpdateStatus))
	routes.HandleFunc("POST /api/host/sync-update", d.authorized(origin, d.syncUpdateTrigger))
	routes.HandleFunc("POST /api/host/mic/install", d.authorized(origin, d.installVirtualMic))
	routes.HandleFunc("POST /api/host/vdd/install", d.authorized(origin, d.installVirtualDisplay))
	routes.HandleFunc("POST /api/host/headless/setup", d.authorized(origin, d.setupHeadless))
	routes.HandleFunc("POST /api/host/headless/uninstall", d.authorized(origin, d.uninstallService))
}

func (d *desktopEndpoints) setNetwork(w http.ResponseWriter, r *http.Request) {
	var settings host.DesktopNetworkSettings
	if err := signaling.ReadJSON(w, r, &settings); err != nil {
		signaling.Error(w, http.StatusBadRequest, "网络范围参数无效，请检查 CIDR 格式")
		return
	}
	status, err := d.host.SetNetworkSettings(settings)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) setShareOnLaunch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Enabled == nil {
		signaling.Error(w, http.StatusBadRequest, "请选择是否在启动邻桌时开启被控")
		return
	}
	status, err := d.host.SetShareOnLaunch(*req.Enabled)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) startSharing(w http.ResponseWriter, r *http.Request) {
	var request *struct {
		Port *uint16 `json:"port"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || request == nil || (request.Port != nil && *request.Port == 0) {
		signaling.Error(w, http.StatusBadRequest, "被控端口必须是 1 到 65535 之间的整数")
		return
	}
	if request.Port == nil {
		writeDesktopStatus(w, d.host.Start())
		return
	}
	status, err := d.host.StartOnPort(*request.Port)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) rememberOwnerLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite string `json:"invite"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "配对链接格式无效")
		return
	}
	count, err := d.host.RememberOwnerInvite(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		Count int `json:"count"`
	}{count})
}

func (d *desktopEndpoints) rename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "设备名称参数无效")
		return
	}
	status, err := d.host.SetDeviceName(r.Context(), req.Name)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) installVirtualDisplay(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(95 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	status, err := d.host.InstallVirtualDisplay(ctx)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) setupHeadless(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstallVDD     bool `json:"installVDD"`
		InstallService bool `json:"installService"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "请求参数无效")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(95 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	status, err := d.host.SetupHeadless(ctx, req.InstallVDD, req.InstallService)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) uninstallService(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(65 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	status, err := d.host.UninstallService(ctx)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func (d *desktopEndpoints) installVirtualMic(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(80 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	status, err := d.host.InstallVirtualMic(ctx)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, status)
}

func validUpdateTargets(ids []string) bool {
	if len(ids) == 0 || len(ids) > 64 {
		return false
	}
	seen := make(map[string]bool)
	for _, id := range ids {
		if len(id) != 64 || seen[id] {
			return false
		}
		if _, err := hex.DecodeString(id); err != nil {
			return false
		}
		seen[id] = true
	}
	return true
}

func (d *desktopEndpoints) syncUpdateStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var peers []host.PeerUpdateResult
	if r.URL.RawQuery == "" {
		peers = d.host.QueryPeerUpdates(ctx)
	} else if ids := r.URL.Query()["target"]; validUpdateTargets(ids) {
		peers = d.host.QuerySelectedPeerUpdates(ctx, ids)
	} else {
		signaling.Error(w, http.StatusBadRequest, "请选择有效的设备")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	signaling.JSON(w, http.StatusOK, struct {
		Peers []host.PeerUpdateResult `json:"peers"`
	}{Peers: peers})
}

func (d *desktopEndpoints) syncUpdateTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Install bool     `json:"install"`
		Targets []string `json:"targets"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || !validUpdateTargets(req.Targets) {
		signaling.Error(w, http.StatusBadRequest, "同步更新参数无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	log.Printf("[update] 发起局域网同步更新 (install=%v targets=%d)", req.Install, len(req.Targets))
	peers := d.host.TriggerPeerUpdates(ctx, req.Targets, req.Install)
	signaling.JSON(w, http.StatusOK, struct {
		Peers []host.PeerUpdateResult `json:"peers"`
	}{Peers: peers})
}

func (d *desktopEndpoints) logs(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	if d.linuxDesktop {
		target = "local"
	}
	mode := diag.NormalizeMode(r.URL.Query().Get("mode"))
	lines := diag.DefaultLines
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			lines = diag.NormalizeLimit(n)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	reports := d.host.CollectLogs(ctx, target, mode, lines)
	signaling.JSON(w, http.StatusOK, struct {
		Reports   []diag.NodeReport `json:"reports"`
		Formatted string            `json:"formatted"`
	}{
		Reports:   reports,
		Formatted: diag.FormatBundle(reports),
	})
}

func (d *desktopEndpoints) request(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID string `json:"id"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || request.ID == "" || len(request.ID) > 128 {
		signaling.Error(w, http.StatusBadRequest, "请选择有效的局域网设备")
		return
	}
	invite, source, err := d.host.RequestConnectionWithIdentity(r.Context(), request.ID)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		if host.RetryableDiscoveryError(err) {
			w.Header().Set("X-LanRemote-Retryable", "1")
		}
		signaling.Error(w, http.StatusBadGateway, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		Invite            string `json:"invite"`
		SourceFingerprint string `json:"sourceFingerprint"`
	}{Invite: invite, SourceFingerprint: source})
}

func (d *desktopEndpoints) approve(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID       string `json:"id"`
		Allow    *bool  `json:"allow"`
		Remember bool   `json:"remember"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || request.ID == "" || request.Allow == nil {
		signaling.Error(w, http.StatusBadRequest, "连接审批内容无效")
		return
	}
	if err := d.host.Approve(request.ID, *request.Allow, request.Remember); err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, d.host.Status())
}

func (d *desktopEndpoints) forgetControllers(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	if err := d.host.ForgetControllers(); err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	writeDesktopStatus(w, d.host.Status())
}

func (d *desktopEndpoints) authorized(origin string, handle http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestOrigin := r.Header.Get("Origin")
		fetchSite := r.Header.Get("Sec-Fetch-Site")
		if (requestOrigin != "" && requestOrigin != origin) || (fetchSite != "" && fetchSite != "same-origin") ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("X-LanRemote-Desktop")), []byte(d.key)) != 1 {
			signaling.Error(w, http.StatusForbidden, "请在邻桌 Linzhuo 桌面应用中操作被控端")
			return
		}
		handle(w, r)
	}
}

func desktopAction(action func() host.DesktopStatus) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var payload *struct{}
		if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
			signaling.Error(w, http.StatusBadRequest, "请求内容无效")
			return
		}
		writeDesktopStatus(w, action())
	}
}
