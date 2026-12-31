package host

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/input"
	"lanremote/internal/kvm"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/terminal"
	"lanremote/internal/transfer"
	"lanremote/internal/tunnel"
)

const (
	// DefaultPort carries both TLS signaling and WebRTC media on the host.
	DefaultPort uint16 = 48731

	displayModeHeader  = "X-Linzhuo-Display-Mode"
	inputModeHeader    = "X-Linzhuo-Input-Mode"
	browserShareHeader = "X-Linzhuo-Browser-Share"
)

func parseDisplayModeHeader(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "extend":
		return "extend"
	case "mirror":
		return "mirror"
	default:
		return ""
	}
}

func parseRestrictedInputHeader(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "none")
}

func parseBrowserShareHeader(raw string) bool {
	v := strings.TrimSpace(raw)
	return v == "1" || strings.EqualFold(v, "true")
}

type Options struct {
	policy             *policyStore
	toolsPolicy        *toolsPolicyStore
	securityAudit      *securityAuditRing
	peerHints          *peerHintStore
	terminalStart      func(terminal.StartOptions) (terminal.PTY, error)
	tunnelBlockedPorts []uint16
	Listen             netip.AddrPort
	FFmpeg  string
	Encoder string

	MultiInterface bool
	NetworkScope   pairing.NetworkScope
	AllowedCIDRs   []netip.Prefix

	identityPath    string
	approvals       bool
	confirmRequests bool // Linux requires local consent for unrecognized controllers.
	remembered      rememberedDevices
	isDirectLAN     func(local, remote netip.Addr) bool
	serviceMode     bool
	interactive     *desktopBroker
	requireInvite   bool
	restrictedHost  bool // Linux exposes screen sharing without LAN management or file endpoints.
	downloads       string
	deviceName      string
	peers           func() []diag.PeerInfo
	relayReadback   func() *diag.RelayReadback
	updater         func() UpdateController
	audio           audioCaptureFunc
	mic             micStartFunc
	routing              func() func()
	keepAwake            func() func()
	hevcAvailable        func() bool
	highRefreshAvailable func() bool
	chroma444Available   func(codec string) bool
	onSession            func(connected bool, problem string)
	onRename        func(custom string) string
}

type inputDevice interface {
	Apply(input.Event) error
	ReleaseAll()
}

type captureFunc func(context.Context, capture.Config, func([]byte) error) error

type host struct {
	ctx       context.Context
	api       *webrtc.API
	invite    pairing.Invite
	options   Options
	input     inputDevice
	capture   captureFunc
	audio     audioCaptureFunc
	logger    *log.Logger
	link      netinfo.Link
	rtx       *rtxSeqFactory
	listeners *networkListeners
	// routeAudio prepares host speakers and the virtual mic for a session and
	// returns a function that restores them; nil when audio is simulated.
	routeAudio func() func()
	// keepAwake keeps the host display awake for the full connected session,
	// including background capture pauses while the controller views another tab.
	keepAwake  func() func()
	mu         sync.Mutex
	deviceName string
	active     *session
	pending    *pendingApproval
	grant      *approvalGrant
	kvmSeq          uint64
	kvmCancel       context.CancelFunc
	kvmConn         net.Conn
	activeTerminals int
	terminalSeq     uint64
	terminalCancels map[uint64]func()
	tunnelSeq       uint64
	tunnelCancels   map[uint64]func()
	auditMu         sync.Mutex
	audit           *securityAuditRing
	peerHints       *peerHintStore

	interactive *interactiveRequest
}

func Serve(ctx context.Context, options Options, output io.Writer, logger *log.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	InitAudioMutePref()
	ffmpeg, err := exec.LookPath(options.FFmpeg)
	if err != nil && !usesPortal() {
		return fmt.Errorf("找不到 FFmpeg。请安装后重试，或用 --ffmpeg 指定可执行文件：%w", err)
	}
	options.FFmpeg = ffmpeg
	if usesPortal() {
		fmt.Fprintln(output, "请在系统共享窗口中确认共享范围，并允许键鼠控制。按 Ctrl+C 可取消。")
	}
	device, stream, err := openHostDesktop(ctx, cancel, ffmpeg)
	if err != nil {
		return err
	}
	defer device.Close()
	options.restrictedHost = runtime.GOOS == "linux"
	return serve(ctx, options, device, stream, logger, func(invite pairing.Invite, h *host) {
		fmt.Fprintf(output, "被控端已启动 %s（TCP 和 UDP）\n把可达地址对应的配对链接发给自己的主控设备。关闭被控端会使链接失效。\n\n", invite.Address)
		for _, link := range h.pairingInvites() {
			fmt.Fprintln(output, link)
		}
		fmt.Fprint(output, "\n按 Ctrl+C 停止远控。\n")
	})
}

func serve(ctx context.Context, options Options, device inputDevice, runCapture captureFunc, logger *log.Logger, ready func(pairing.Invite, *host)) error {
	listeners, err := listenNetworks(options)
	if err != nil {
		return err
	}
	defer listeners.Close()
	address := listeners.primary.local
	createPairing := pairing.New
	if options.identityPath != "" {
		createPairing = func(address netip.AddrPort) (pairing.Invite, tls.Certificate, error) {
			return pairing.LoadIdentity(address, options.identityPath)
		}
	}
	if options.serviceMode {
		options.requireInvite = true
		options.interactive = platformDesktopBroker()
		createPairing = getServicePairing
	}
	invite, cert, err := createPairing(address)
	if err != nil {
		return err
	}

	settings := webrtc.SettingEngine{}
	settings.SetICEUDPMux(listeners)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetIncludeLoopbackCandidate(address.Addr().IsLoopback())
	settings.SetRemoteIPFilter(listeners.allowsPeer)
	// Pion uses disconnected + failed as the initial connectivity-check
	// deadline, starting during answer generation. Allow gathering time as
	// well as the viewer's 25-second ICE stage. Established sessions still
	// report a disconnected path after eight seconds.
	settings.SetICETimeouts(8*time.Second, initialConnectionTimeout, 2*time.Second)
	settings.SetSCTPMaxMessageSize(64 << 10)
	if options.FFmpeg != "" {
		capture.SetDefaultFFmpeg(options.FFmpeg)
	}
	mediaEngine := &webrtc.MediaEngine{}
	if err := registerVideoCodecs(mediaEngine); err != nil {
		return err
	}
	interceptorRegistry := &interceptor.Registry{}
	// Register before NACK responder so RTX retransmissions emitted by
	// nack.Responder pass through rtxSeqInterceptor before SRTP encryption.
	rtxFactory := newRTXSeqFactory()
	interceptorRegistry.Add(rtxFactory)
	if err := webrtc.ConfigureNackWithOptions(mediaEngine, interceptorRegistry, nil, nack.ResponderSize(512)); err != nil {
		return err
	}
	if err := webrtc.ConfigureRTCPReports(interceptorRegistry); err != nil {
		return err
	}
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return err
	}
	// Register sdes:mid for audio so trackless sendrecv audio transceivers
	// (attached later via replaceTrack) demux cleanly to OnTrack.
	if err := mediaEngine.RegisterHeaderExtension(
		webrtc.RTPHeaderExtensionCapability{URI: sdp.SDESMidURI},
		webrtc.RTPCodecTypeAudio,
	); err != nil {
		return err
	}
	// Negotiate Chromium's playout-delay RTP header extension so the host can
	// request min=0/max=0 jitter-buffer rendering instead of 100-150 ms buffering.
	if err := mediaEngine.RegisterHeaderExtension(
		webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI},
		webrtc.RTPCodecTypeVideo,
	); err != nil {
		return err
	}
	if err := webrtc.ConfigureStatsInterceptor(interceptorRegistry); err != nil {
		return err
	}
	if err := webrtc.ConfigureTWCCSender(mediaEngine, interceptorRegistry); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !options.restrictedHost {
		capture.RecoverPendingDisplayRestore(logger)
	}
	h := &host{
		ctx: ctx,
		api: webrtc.NewAPI(
			webrtc.WithMediaEngine(mediaEngine),
			webrtc.WithInterceptorRegistry(interceptorRegistry),
			webrtc.WithSettingEngine(settings),
		),
		invite: invite, options: options, input: device, capture: runCapture, logger: logger,
		link: netinfo.LinkOf(address.Addr()), rtx: rtxFactory, listeners: listeners, deviceName: options.deviceName,
		audit: options.securityAudit, peerHints: options.peerHints,
	}
	h.audio = options.audio
	h.routeAudio = options.routing
	h.keepAwake = options.keepAwake
	if h.keepAwake == nil && options.FFmpeg != "" {
		h.keepAwake = capture.KeepDisplayAwake
	}
	if h.audio == nil && (!options.restrictedHost || options.FFmpeg != "") && capture.AudioAvailable() {
		h.audio = capture.StreamAudio
		if h.routeAudio == nil {
			h.routeAudio = capture.PrepareSessionAudio
		}
	}
	routes := http.NewServeMux()
	routes.HandleFunc("POST /connect", h.connect)
	routes.HandleFunc("POST /disconnect", h.disconnect)
	routes.HandleFunc("POST "+terminal.StreamPath, h.handleTerminal)
	routes.HandleFunc("POST "+tunnel.ConnectPath, h.handleTunnel)
	if !options.restrictedHost {
		if options.serviceMode {
			routes.HandleFunc("GET /local-access", h.localServicePolicy)
			routes.HandleFunc("POST /local-access", h.localServicePolicy)
			routes.HandleFunc("GET /local-audio-mute", h.localServiceAudioMute)
			routes.HandleFunc("POST /local-audio-mute", h.localServiceAudioMute)
			routes.HandleFunc("GET /local-tools-policy", h.localServiceToolsPolicy)
			routes.HandleFunc("POST /local-tools-policy", h.localServiceToolsPolicy)
			routes.HandleFunc("GET /local-security", h.localServiceSecurity)
			routes.HandleFunc("POST /local-security/lockdown", h.localServiceLockdown)
		}
		routes.HandleFunc("GET /logs", h.logs)
		h.registerTrialChecks(routes)
		routes.HandleFunc("GET /update", h.getUpdate)
		routes.HandleFunc("POST /update", h.postUpdate)
		routes.HandleFunc("POST /hub-trust", h.handleHubTrust)
		routes.HandleFunc("POST "+kvm.StreamPath, h.handleKVM)
		h.registerFSBrowseRoutes(routes)
		routes.HandleFunc("GET "+MCPFileDownloadPath, h.mcpFileDownload)
	}
	if (!options.requireInvite && options.confirmRequests) || (options.approvals && !options.restrictedHost) {
		routes.HandleFunc("POST /request", h.requestApproval)
	}
	if options.approvals && !options.restrictedHost {
		routes.HandleFunc("POST /rename", h.rename)
		routes.HandleFunc("POST "+transfer.UploadPath, h.upload)
		routes.HandleFunc("GET "+FileInboxPath, h.fileInbox)
		routes.HandleFunc("GET "+FileDownloadPath, h.fileDownload)
		routes.HandleFunc("POST "+FileDownloadPath, h.confirmFileDownload)
		routes.HandleFunc("POST "+ClipboardUploadPath, h.clipboardUpload)
		routes.HandleFunc("DELETE "+ClipboardUploadPath, h.clipboardDiscardBatch)
		routes.HandleFunc("GET "+ClipboardDownloadPath, h.clipboardDownload)
		routes.HandleFunc("GET "+ClipboardManifestPath, h.clipboardManifest)
		routes.HandleFunc("POST "+ClipboardGrantPath, h.clipboardGrant)
		routes.HandleFunc("GET "+ClipboardStreamPath, h.clipboardStream)
		routes.HandleFunc("POST "+ClipboardDirectPath, h.clipboardDirect)
		routes.HandleFunc("POST "+ClipboardImagePath, h.clipboardImageUpload)
		routes.HandleFunc("GET "+ClipboardImagePath, h.clipboardImageDownload)
	}
	server := signaling.Server(listeners.requirePeer(routes))
	if options.approvals || options.confirmRequests {
		server.WriteTimeout = 35 * time.Second
	}
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if !options.requireInvite && (options.confirmRequests || (options.approvals && !options.restrictedHost)) {
		server.TLSConfig.ClientAuth = tls.RequestClientCert
	}
	listenersDone := listeners.follow(ctx, server, logger)
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		<-listenersDone
		shutdownCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
	}()
	ready(invite, h)
	err = server.ServeTLS(listeners.primary.tcp, "", "")
	cancel()
	<-shutdownDone
	h.mu.Lock()
	active := h.active
	h.mu.Unlock()
	if active != nil {
		<-active.done
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func listenPair(requested netip.AddrPort) (*net.TCPListener, *net.UDPConn, error) {
	var lastErr error
	tcpNetwork, udpNetwork := "tcp4", "udp4"
	if requested.Addr().Is6() {
		tcpNetwork, udpNetwork = "tcp6", "udp6"
	}
	for range 5 {
		listener, err := net.ListenTCP(tcpNetwork, net.TCPAddrFromAddrPort(requested))
		if err != nil {
			return nil, nil, fmt.Errorf("无法监听 TCP：%w", err)
		}
		address := listener.Addr().(*net.TCPAddr).AddrPort()
		udp, err := net.ListenUDP(udpNetwork, net.UDPAddrFromAddrPort(address))
		if err == nil {
			// Windows defaults to 64 KiB UDP socket buffers, which overflows on a
			// single 1080p/1440p IDR keyframe burst over Wi-Fi.
			_ = udp.SetWriteBuffer(4 << 20)
			_ = udp.SetReadBuffer(4 << 20)
			return listener, udp, nil
		}
		_ = listener.Close()
		lastErr = fmt.Errorf("无法在同一端口监听 UDP：%w", err)
		if requested.Port() != 0 {
			break
		}
	}
	return nil, nil, lastErr
}

func localRequester(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	if peer, ok := r.Context().Value(admittedPeerKey{}).(netip.Addr); ok {
		return peer, true
	}
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !pairing.IsLocal(remote.Addr().Unmap()) {
		signaling.Error(w, http.StatusForbidden, "被控端仅接受局域网连接")
		return netip.Addr{}, false
	}
	return remote.Addr().Unmap(), true
}

func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

func tokenEqual(token, expected string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func pairingExpired(w http.ResponseWriter) {
	signaling.Error(w, http.StatusUnauthorized, "配对授权已失效，请重新请求连接或复制配对链接")
}

// Administrative operations require the host owner's pairing capability.
// A short-lived grant for ordinary screen sharing doesn't authorize them.
func (h *host) ownerRequest(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	source, ok := localRequester(w, r)
	if ok && !tokenEqual(bearer(r), h.invite.Token) {
		signaling.Error(w, http.StatusUnauthorized, "此操作需要机主提供的配对链接")
		return netip.Addr{}, false
	}
	return source, ok
}

const errTrustedToolAuthRequired = "此操作需要机主配对链接，或在目标设备上先通过「允许并记住」授权"

// trustedToolRequest authorizes local tool endpoints (/kvm/stream, /fs/*,
// /terminal/stream, /tunnel/connect) while preserving strict security boundaries:
//   - Path A: Owner pairing link Bearer token (works on LAN and VPN/overlay).
//   - Path B: Remembered controller TLS client certificate (mode != strict and
//     RequireLANApproval disabled).
//   - Path C: Verified direct physical LAN peer on open/unattended LAN hosts
//     (mode == lan, !RequireLANApproval, approvals enabled, !confirmRequests,
//     !restrictedHost, and !requireInvite || serviceMode), rejecting loopback,
//     local == source, and any proxy forwarding headers.
func (h *host) trustedToolRequest(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	if h.options.restrictedHost {
		signaling.Error(w, http.StatusForbidden, "当前设备模式不支持此操作")
		return netip.Addr{}, false
	}
	source, ok := localRequester(w, r)
	if !ok {
		return netip.Addr{}, false
	}
	if tokenEqual(bearer(r), h.invite.Token) {
		return source, true
	}
	policy := h.options.policy.read()
	if !policy.Invalid && !policy.RequireLANApproval {
		if policy.Mode != "strict" && h.options.remembered != "" && h.options.remembered.contains(requestDeviceFingerprint(r)) {
			return source, true
		}
		if policy.Mode == "lan" && h.options.approvals && (!h.options.requireInvite || h.options.serviceMode) && !h.options.confirmRequests {
			local, directLAN := h.approvalRoute(r, source)
			if local.Addr().IsLoopback() || source.IsLoopback() ||
				local.Addr().Unmap() == source.Unmap() ||
				r.Header.Get("Forwarded") != "" ||
				r.Header.Get("X-Forwarded-For") != "" ||
				r.Header.Get("X-Real-IP") != "" {
				directLAN = false
			}
			if directLAN {
				return source, true
			}
		}
	}
	signaling.Error(w, http.StatusUnauthorized, errTrustedToolAuthRequired)
	return netip.Addr{}, false
}

func (h *host) connect(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	token := bearer(r)
	manual := tokenEqual(token, h.invite.Token)
	if !manual {
		h.mu.Lock()
		granted := h.validGrant(source, token)
		h.mu.Unlock()
		if !granted {
			if h.logger != nil {
				h.logger.Printf("[host] /connect 拒绝 (%s): 配对授权已失效或无效", source)
			}
			pairingExpired(w)
			return
		}
	}
	var request signaling.Offer
	if err := signaling.ReadJSON(w, r, &request); err != nil {
		if h.logger != nil {
			h.logger.Printf("[host] /connect 解析失败 (%s): %v", source, err)
		}
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	link := netinfo.PeerLink(requestLocalAddress(r).Addr(), source)
	config, err := h.profileForLink(request.Preset, link)
	if err != nil || request.Offer.Type != webrtc.SDPTypeOffer || request.Offer.SDP == "" {
		if h.logger != nil {
			h.logger.Printf("[host] /connect 参数无效 (%s): preset=%q sdpType=%q err=%v", source, request.Preset, request.Offer.Type, err)
		}
		signaling.Error(w, http.StatusBadRequest, "画质选项或连接描述无效")
		return
	}
	viewerW, viewerH := parseScreenHeader(r.Header.Get("X-Linzhuo-Screen"))
	wantLocalCursor := strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Linzhuo-Cursor")), "local") && h.cursorSupported()
	preferCodec := parsePreferredCodecHeader(r.Header.Get(codecHeader))
	preferChroma := parsePreferredChromaHeader(r.Header.Get(chromaHeader))
	displayMode := parseDisplayModeHeader(r.Header.Get(displayModeHeader))
	restrictedInput := parseRestrictedInputHeader(r.Header.Get(inputModeHeader))
	browserShare := parseBrowserShareHeader(r.Header.Get(browserShareHeader))
	config.HideCursor = wantLocalCursor
	ctx, cancel := context.WithCancel(h.ctx)
	s := &session{host: h, id: rand.Text(), ctx: ctx, cancel: cancel, done: make(chan struct{}),
		connected: make(chan struct{}), control: make(chan *webrtc.DataChannel, 1), bgWake: make(chan struct{}, 1),
		keyFrameReq: make(chan struct{}, 1), localCursor: wantLocalCursor, cursorWake: make(chan struct{}, 1),
		source: source, token: token, preset: request.Preset, preferCodec: preferCodec, preferChroma: preferChroma, viewerW: viewerW, viewerH: viewerH, link: link,
		displayMode: displayMode, restrictedInput: restrictedInput, browserShare: browserShare}
	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		cancel()
		signaling.Error(w, http.StatusServiceUnavailable, "被控端正在停止，请重新开启后连接")
		return
	}
	if h.interactive != nil && h.interactive.reserved {
		h.mu.Unlock()
		cancel()
		signaling.Error(w, http.StatusConflict, "被控端已有桌面连接，请先断开该连接")
		return
	}
	if h.active != nil {
		existing := h.active.source
		h.mu.Unlock()
		cancel()
		if h.logger != nil {
			h.logger.Printf("[host] /connect 冲突 (%s): 当前已有来自 %s 的活跃会话", source, existing)
		}
		signaling.Error(w, http.StatusConflict, "被控端已有连接，请先断开该连接")
		return
	}
	if !manual && !h.validGrant(source, token) {
		h.mu.Unlock()
		cancel()
		if h.logger != nil {
			h.logger.Printf("[host] /connect 拒绝 (%s): 授权在加锁后失效", source)
		}
		pairingExpired(w)
		return
	}
	// Check again under the same lock as policy edits and ticket consumption.
	// A valid owner link identifies the peer but cannot replace local consent.
	if h.options.policy.read().RequireLANApproval && (manual || !h.grant.approved) {
		if _, direct := h.approvalRoute(r, source); direct {
			h.mu.Unlock()
			cancel()
			w.Header().Set(lanApprovalHeader, "required")
			signaling.Error(w, http.StatusPreconditionRequired, "此设备需要在本机确认每次局域网连接，请重新申请连接")
			return
		}
	}
	h.bindApprovedSession(s, manual)
	h.mu.Unlock()

	answer, err := s.negotiate(r.Context(), request.Offer, &config)
	if err != nil {
		h.logger.Printf("连接协商失败: %v", err)
		s.close()
		signaling.Error(w, http.StatusBadRequest, "连接协商失败，请检查浏览器的 H.264 和局域网连接支持")
		return
	}
	go s.run(config)
	signaling.JSON(w, http.StatusOK, signaling.Answer{Session: s.id, Answer: answer})
}

// Called with h.mu held after checking the owner link or the single-use
// grant and any required local consent. A manual connection can win the slot
// just after local approval, but must never inherit the other device's grant.
func (h *host) bindApprovedSession(s *session, manual bool) {
	if h.interactive != nil {
		h.interactive.cancel()
	}
	if manual {
		s.curtainPrincipal = "owner"
	} else {
		s.curtainPrincipal = h.grant.curtainPrincipal
	}
	h.grant = nil
	if h.pending != nil {
		h.pending.result <- approvalResult{occupied: true}
		h.pending = nil
	}
	h.active = s
}

func (h *host) disconnect(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	token := bearer(r)
	h.mu.Lock()
	s := h.active
	allowed := tokenEqual(token, h.invite.Token) || (s != nil && s.source == source && tokenEqual(token, s.token))
	h.mu.Unlock()
	if !allowed {
		pairingExpired(w)
		return
	}
	var request signaling.Disconnect
	if err := signaling.ReadJSON(w, r, &request); err != nil || request.Session == "" {
		signaling.Error(w, http.StatusBadRequest, "会话编号无效")
		return
	}
	if s != nil && s.id == request.Session {
		if h.logger != nil {
			h.logger.Printf("[host] 收到主控端主动断开请求 (%s)", source)
		}
		s.cancel()
		select {
		case <-s.done:
		case <-r.Context().Done():
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type browserShareOffer struct {
	Source           netip.Addr
	Local            netip.AddrPort
	Preset           string
	Offer            webrtc.SessionDescription
	ViewerWidth      int
	ViewerHeight     int
	PreferCodec      string
	DisplayMode      string
	AllowInput       bool
	OnSessionClosed  func(sessionID string)
	AttachExtendedFn attachExtendedFunc
}

// connectBrowserShare negotiates a WebRTC session for an already-authenticated
// opt-in LAN browser share client, strictly enforcing server-side display mode
// and input permissions.
func (h *host) connectBrowserShare(parent context.Context, req browserShareOffer) (signaling.Answer, int, string) {
	preset := strings.TrimSpace(req.Preset)
	if preset == "" {
		preset = "auto"
	}
	link := h.link
	if req.Local.IsValid() && req.Source.IsValid() {
		link = netinfo.PeerLink(req.Local.Addr(), req.Source)
	}
	config, err := h.profileForLink(preset, link)
	if err != nil || req.Offer.Type != webrtc.SDPTypeOffer || req.Offer.SDP == "" {
		return signaling.Answer{}, http.StatusBadRequest, "画质选项或连接描述无效"
	}
	ctx, cancel := context.WithCancel(h.ctx)
	s := &session{
		host:             h,
		id:               rand.Text(),
		ctx:              ctx,
		cancel:           cancel,
		done:             make(chan struct{}),
		connected:        make(chan struct{}),
		control:          make(chan *webrtc.DataChannel, 1),
		bgWake:           make(chan struct{}, 1),
		keyFrameReq:      make(chan struct{}, 1),
		cursorWake:       make(chan struct{}, 1),
		source:           req.Source,
		preset:           preset,
		preferCodec:      parsePreferredCodecHeader(req.PreferCodec),
		viewerW:          req.ViewerWidth,
		viewerH:          req.ViewerHeight,
		link:             link,
		displayMode:      parseDisplayModeHeader(req.DisplayMode),
		restrictedInput:  !req.AllowInput,
		browserShare:     true,
		onClose:          req.OnSessionClosed,
		attachExtendedFn: req.AttachExtendedFn,
	}
	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		cancel()
		return signaling.Answer{}, http.StatusServiceUnavailable, "被控端正在停止，请重新开启后连接"
	}
	if h.interactive != nil && h.interactive.reserved {
		h.mu.Unlock()
		cancel()
		return signaling.Answer{}, http.StatusConflict, "被控端已有桌面连接，请先断开该连接"
	}
	if h.active != nil {
		h.mu.Unlock()
		cancel()
		return signaling.Answer{}, http.StatusConflict, "被控端已有连接，请先断开该连接"
	}
	if h.interactive != nil {
		h.interactive.cancel()
	}
	h.grant = nil
	if h.pending != nil {
		h.pending.result <- approvalResult{occupied: true}
		h.pending = nil
	}
	h.active = s
	h.mu.Unlock()

	answer, err := s.negotiate(parent, req.Offer, &config)
	if err != nil {
		if h.logger != nil {
			h.logger.Printf("[web-share] 连接协商失败: %v", err)
		}
		s.close()
		return signaling.Answer{}, http.StatusBadRequest, "连接协商失败，请检查浏览器的 H.264 和局域网连接支持"
	}
	go s.run(config)
	return signaling.Answer{Session: s.id, Answer: answer}, http.StatusOK, ""
}

// disconnectBrowserShare terminates the active browser-share session matching sessionID.
func (h *host) disconnectBrowserShare(ctx context.Context, sessionID string) {
	if h == nil || sessionID == "" {
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || !s.browserShare || s.id != sessionID {
		return
	}
	s.cancel()
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

func parseScreenHeader(raw string) (int, int) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 24 {
		return 0, 0
	}
	var w, h int
	if _, err := fmt.Sscanf(raw, "%dx%d", &w, &h); err != nil {
		return 0, 0
	}
	if w < 640 || w > 7680 || h < 480 || h > 4320 {
		return 0, 0
	}
	return w, h
}

func (h *host) profile(preset string) (capture.Config, error) {
	return h.profileForLink(preset, h.link)
}

func (h *host) profileForLink(preset string, link netinfo.Link) (capture.Config, error) {
	config := capture.Config{FFmpeg: h.options.FFmpeg, Encoder: h.options.Encoder}
	switch preset {
	case "auto", "auto-wifi":
		viewerLink := netinfo.Unknown
		if preset == "auto-wifi" {
			viewerLink = netinfo.WiFi
		}
		dispW, dispH, gpu := capture.PrimaryDisplayInfo()
		diagInfo := capture.DesktopDiagnostics()
		chosen := chooseAutoProfile(link, viewerLink, dispW, dispH, gpu)
		chosen.FFmpeg = h.options.FFmpeg
		chosen.Encoder = h.options.Encoder
		if h.logger != nil {
			h.logger.Printf("[auto-quality] host=%s viewer=%s display=%dx%d gpu=%q adapters=%q -> %dx%d@%dfps %dkbps L%d",
				link, viewerLink, dispW, dispH, gpu, strings.Join(diagInfo.Adapters, ","), chosen.Width, chosen.Height, chosen.FPS, chosen.BitrateKbps, chosen.H264Level)
		}
		return chosen, nil
	case "quality":
		if link == netinfo.WiFi || link == netinfo.Overlay || link == netinfo.Routed {
			// Over Wi-Fi / overlay / routed paths, native 4K@45fps (22.2ms frame budget,
			// exact 2000 ticks on the 90kHz RTP clock) feels markedly smoother than 30fps
			// while staying comfortably within hardware 4K encode and software FFmpeg
			// 4K decode budgets; the 4K perf guard still steps to 30fps if needed.
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 3840, 2160, 45, 12000, 52
		} else {
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 3840, 2160, 60, 14000, 52
		}
	case "qhd":
		if link == netinfo.WiFi || link == netinfo.Overlay || link == netinfo.Routed {
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 2560, 1600, 60, 10000, 52
		} else {
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 2560, 1600, 60, 12000, 52
		}
	case "balanced":
		config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 1920, 1080, 30, 5000, 40
	case "wired":
		config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 1920, 1080, 60, 10000, 42
	case "smooth120":
		if link == netinfo.WiFi || link == netinfo.Overlay || link == netinfo.Routed {
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 1920, 1080, 120, 14000, 52
		} else {
			config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 1920, 1080, 120, 20000, 52
		}
	case "wifi":
		config.Width, config.Height, config.FPS, config.BitrateKbps, config.H264Level = 1280, 720, 30, 2500, 31
	default:
		return config, errors.New("无效的画质选项")
	}
	return config, nil
}

// chooseAutoProfile selects the lowest-latency, highest-clarity stream profile
// for the host's display geometry, GPU vendor, and both ends' LAN links.
// On NVIDIA GPUs with <= 2K displays, native resolution avoids GPU->CPU copies
// completely (zero-copy ddagrab -> h264_nvenc) while VBR-CQ keeps desktop
// bandwidth around 1-3 Mbps.
func chooseAutoProfile(hostLink, viewerLink netinfo.Link, dispW, dispH int, gpuVendor string) capture.Config {
	if hostLink == netinfo.Overlay || hostLink == netinfo.Routed || viewerLink == netinfo.Overlay || viewerLink == netinfo.Routed {
		if gpuVendor == "software" {
			return capture.Config{Width: 1280, Height: 720, FPS: 30, BitrateKbps: 2500, H264Level: 31}
		}
		return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 4500, H264Level: 42}
	}
	anyWiFi := hostLink == netinfo.WiFi || viewerLink == netinfo.WiFi
	bothWired := hostLink == netinfo.Wired && (viewerLink == netinfo.Wired || viewerLink == netinfo.Unknown)

	if gpuVendor == "software" {
		if anyWiFi {
			return capture.Config{Width: 1280, Height: 720, FPS: 30, BitrateKbps: 3000, H264Level: 31}
		}
		return capture.Config{Width: 1920, Height: 1080, FPS: 30, BitrateKbps: 5000, H264Level: 40}
	}

	switch gpuVendor {
	case "apple", "macos-mid", "macos-low", "macos":
		return chooseMacAutoProfile(hostLink, viewerLink, dispW, dispH, gpuVendor)
	}

	if dispW > 0 && dispH > 0 {
		// <= 2K (including 1920x1080 and 2560x1440): prefer native zero-copy capture.
		if dispW <= 2560 && dispH <= 1600 {
			if gpuVendor != "nvidia" && anyWiFi && (dispW > 1920 || dispH > 1080) {
				return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000, H264Level: 42}
			}
			w, h := max(dispW, 1920), max(dispH, 1080)
			level := 42
			if w > 1920 || h > 1080 {
				level = 52
			}
			kbps := 12000
			if bothWired {
				kbps = 14000
			} else if anyWiFi {
				kbps = 10000
			}
			return capture.Config{Width: w, Height: h, FPS: 60, BitrateKbps: kbps, H264Level: level}
		}
		// 4K+ display: native 4K60 on wired gigabit, 1080p60 on Wi-Fi to avoid huge IDR bursts.
		if bothWired {
			return capture.Config{Width: 3840, Height: 2160, FPS: 60, BitrateKbps: 16000, H264Level: 52}
		}
		if anyWiFi {
			return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000, H264Level: 42}
		}
		return capture.Config{Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 12000, H264Level: 52}
	}

	// Unknown display geometry (e.g. non-Windows host).
	if bothWired {
		return capture.Config{Width: 3840, Height: 2160, FPS: 60, BitrateKbps: 14000, H264Level: 52}
	}
	if anyWiFi {
		return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000, H264Level: 42}
	}
	return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 10000, H264Level: 42}
}

func chooseMacAutoProfile(hostLink, viewerLink netinfo.Link, dispW, dispH int, tier string) capture.Config {
	anyWiFi := hostLink == netinfo.WiFi || viewerLink == netinfo.WiFi
	bothWired := hostLink == netinfo.Wired && (viewerLink == netinfo.Wired || viewerLink == netinfo.Unknown)

	// Never upscale a <= 1080p display regardless of Mac chip tier.
	if dispW > 0 && dispH > 0 && dispW <= 1920 && dispH <= 1080 {
		kbps := 10000
		if bothWired {
			kbps = 12000
		} else if anyWiFi {
			kbps = 8000
		}
		return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: kbps, H264Level: 42}
	}

	switch tier {
	case "apple":
		// Apple Silicon (M1/M2/M3/M4) dedicated Media Engine:
		//   - <= 2.5K display (e.g. MacBook Air 2560x1600 / 2K monitor): native 60fps
		//   - > 2.5K Retina / 4K+ display: native 4K60 on wired gigabit, 2.5K60 on Wi-Fi
		//     (keeps text crisp without 4K Wi-Fi IDR bursts or software-decode stalls).
		if dispW > 0 && dispH > 0 && dispW <= 2560 && dispH <= 1600 {
			kbps := 12000
			if bothWired {
				kbps = 14000
			} else if anyWiFi {
				kbps = 10000
			}
			return capture.Config{Width: max(dispW, 1920), Height: max(dispH, 1080), FPS: 60, BitrateKbps: kbps, H264Level: 52}
		}
		if bothWired {
			kbps := 16000
			if dispW == 0 || dispH == 0 {
				kbps = 14000
			}
			return capture.Config{Width: 3840, Height: 2160, FPS: 60, BitrateKbps: kbps, H264Level: 52}
		}
		if anyWiFi {
			return capture.Config{Width: 2560, Height: 1600, FPS: 60, BitrateKbps: 10000, H264Level: 52}
		}
		return capture.Config{Width: 2560, Height: 1600, FPS: 60, BitrateKbps: 12000, H264Level: 52}

	case "macos-mid":
		// 4+ core Skylake (2016+) Intel Mac / Xeon W: VideoToolbox easily sustains
		// 2560x1600@60fps (~12.5ms/frame) while native 4K Retina exceeds 16.67ms/frame.
		// Auto targets 2.5K60 on Retina/4K displays for both crisp text and smooth 60fps.
		w, h := 2560, 1600
		if dispW > 0 && dispH > 0 && dispW <= 2560 && dispH <= 1600 {
			w, h = max(dispW, 1920), max(dispH, 1080)
		}
		kbps := 12000
		if anyWiFi {
			kbps = 10000
		}
		return capture.Config{Width: w, Height: h, FPS: 60, BitrateKbps: kbps, H264Level: 52}

	default:
		// Older / dual-core / <= 7th-gen Intel Mac ("macos-low") or unknown fallback:
		// prioritize steady 60fps at 1080p with Wi-Fi-friendly 6 Mbps starting bitrate.
		kbps := 10000
		if anyWiFi {
			kbps = 6000
		}
		return capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: kbps, H264Level: 42}
	}
}
