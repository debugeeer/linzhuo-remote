package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const (
	// WebShareModeExtend creates an extended virtual second screen for the browser client.
	WebShareModeExtend = "extend"
	// WebShareModeMirror mirrors the host's screen for zero-install browser viewing/control.
	WebShareModeMirror = "mirror"

	defaultWebSharePort        uint16 = 48736
	defaultWebShareIdleTimeout        = 4 * time.Hour
	webSharePINMaxFails               = 5
	webSharePINFailWindow             = time.Minute
)

// WebShareEndpoint describes one LAN address reachable by browser clients.
type WebShareEndpoint struct {
	URL    string `json:"url"`
	PinURL string `json:"pinUrl"`
	IP     string `json:"ip"`
	Name   string `json:"name,omitempty"`
	Link   string `json:"link,omitempty"`
}

// WebShareStatus summarizes the current opt-in LAN browser share state.
type WebShareStatus struct {
	Enabled      bool               `json:"enabled"`
	Mode         string             `json:"mode"`
	AllowInput   bool               `json:"allowInput"`
	URL          string             `json:"url,omitempty"`
	PinURL       string             `json:"pinUrl,omitempty"`
	PIN          string             `json:"pin,omitempty"`
	URLs         []string           `json:"urls,omitempty"`
	Endpoints    []WebShareEndpoint `json:"endpoints,omitempty"`
	VDDReady     bool               `json:"vddReady"`
	VDDDetail    string             `json:"vddDetail,omitempty"`
	Platform     string             `json:"platform,omitempty"`
	ActiveClient string             `json:"activeClient,omitempty"`
	ActiveCount  int                `json:"activeCount"`
	ExpiresAt    string             `json:"expiresAt,omitempty"`
	LastError    string             `json:"lastError,omitempty"`
}

type pinFailureBucket struct {
	windowStart time.Time
	failures    int
}

type webShareManager struct {
	ctx     context.Context
	desktop *Desktop

	// Injectable dependencies for deterministic unit testing.
	discoverIfaces func() []netinfo.Interface
	vddStatusFn    func() (bool, string)
	connectFn      func(ctx context.Context, req browserShareOffer) (signaling.Answer, int, string)
	disconnectFn   func(ctx context.Context, sessionID string)
	hostNameFn     func() string
	allowedPeerFn  func(ip netip.Addr) bool
	idleTimeout    time.Duration
	preferredPort  uint16
	bindAddrs      []netip.Addr

	mu              sync.Mutex
	enabled         bool
	mode            string
	allowInput      bool
	token           string
	pin             string
	port            uint16
	endpoints       []WebShareEndpoint
	listeners       []*net.TCPListener
	server          *http.Server
	generation      uint64
	activeSessionID string
	activeClient    string
	serviceInvite   pairing.Invite
	expiresAt       time.Time
	idleTimer       *time.Timer
	lastError       string
	pinFails        map[netip.Addr]*pinFailureBucket
}

func newWebShareManager(ctx context.Context, desktop *Desktop) *webShareManager {
	return &webShareManager{
		ctx:           ctx,
		desktop:       desktop,
		mode:          WebShareModeExtend,
		idleTimeout:   defaultWebShareIdleTimeout,
		preferredPort: defaultWebSharePort,
		pinFails:      make(map[netip.Addr]*pinFailureBucket),
	}
}

func normalizeWebShareMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", WebShareModeExtend:
		return WebShareModeExtend, nil
	case WebShareModeMirror:
		return WebShareModeMirror, nil
	default:
		return "", errors.New("共享模式无效，请选择无线扩展副屏或浏览器远控")
	}
}

func generateWebShareToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("无法生成随机访问令牌：%w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func generateWebSharePIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("无法生成访问码：%w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (m *webShareManager) vddStatus() (bool, string) {
	if m.vddStatusFn != nil {
		return m.vddStatusFn()
	}
	return capture.VDDStatus()
}

func (m *webShareManager) hostName() string {
	if m.hostNameFn != nil {
		return m.hostNameFn()
	}
	if m.desktop != nil {
		return m.desktop.DeviceName()
	}
	return "Linzhuo"
}

func (m *webShareManager) allowsPeer(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !pairing.IsLocal(ip) {
		return false
	}
	if m.allowedPeerFn != nil {
		return m.allowedPeerFn(ip)
	}
	if m.desktop != nil {
		scope, cidrs := m.desktop.networkSettings()
		if scope == pairing.ScopeCustom && !ip.IsLoopback() {
			return pairing.IsAllowedPeer(ip, cidrs)
		}
	}
	return true
}

func (m *webShareManager) candidateInterfaces() []netinfo.Interface {
	if len(m.bindAddrs) > 0 {
		out := make([]netinfo.Interface, 0, len(m.bindAddrs))
		for _, ip := range m.bindAddrs {
			ip = ip.Unmap()
			if ip.IsValid() && pairing.IsLocal(ip) {
				out = append(out, netinfo.Interface{Name: "test", Addr: ip, Link: netinfo.Wired})
			}
		}
		return out
	}
	listFn := m.discoverIfaces
	if listFn == nil {
		listFn = netinfo.Interfaces
	}
	scope := pairing.ScopePrivate
	if m.desktop != nil {
		scope, _ = m.desktop.networkSettings()
	}
	raw := netinfo.Ranked(listFn())
	var ipv4List, ipv6List []netinfo.Interface
	seen := make(map[netip.Addr]bool)
	for _, nic := range raw {
		if nic.Link == netinfo.Virtual {
			continue
		}
		if scope == pairing.ScopeLAN && !nic.Physical() {
			continue
		}
		addr := nic.Addr.Unmap()
		if !addr.IsValid() || addr.IsLoopback() || !pairing.IsLocal(addr) {
			continue
		}
		// Skip link-local IPv6 addresses because browser URLs cannot carry zone IDs reliably.
		if addr.Is6() && addr.IsLinkLocalUnicast() {
			continue
		}
		if seen[addr] {
			continue
		}
		seen[addr] = true
		nic.Addr = addr
		if addr.Is4() {
			ipv4List = append(ipv4List, nic)
		} else {
			ipv6List = append(ipv6List, nic)
		}
	}
	return append(ipv4List, ipv6List...)
}

func formatHostPort(ip netip.Addr, port uint16) string {
	return net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(int(port)))
}

// Start activates the opt-in LAN HTTP browser share server with fresh
// cryptographic credentials and binds strictly to local private interfaces.
func (m *webShareManager) Start(ctx context.Context, mode string, allowInput bool) (WebShareStatus, error) {
	normMode, err := normalizeWebShareMode(mode)
	if err != nil {
		return m.Status(), err
	}
	if m.connectFn == nil && m.desktop != nil {
		if err := m.desktop.ensureHostForWebShare(ctx); err != nil {
			m.mu.Lock()
			m.lastError = err.Error()
			m.mu.Unlock()
			return m.Status(), err
		}
	}

	// Stop any previous listener/session cleanly before starting fresh.
	m.Stop()

	ifaces := m.candidateInterfaces()
	if len(ifaces) == 0 {
		err := errors.New("未检测到可用的局域网地址，请检查 Wi-Fi 或网线连接")
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return m.Status(), err
	}

	token, err := generateWebShareToken()
	if err != nil {
		return m.Status(), err
	}
	pin, err := generateWebSharePIN()
	if err != nil {
		return m.Status(), err
	}

	var listeners []*net.TCPListener
	var endpoints []WebShareEndpoint
	var chosenPort uint16

	listenOn := func(ip netip.Addr, port uint16) (*net.TCPListener, error) {
		network := "tcp4"
		if ip.Is6() {
			network = "tcp6"
		}
		return net.ListenTCP(network, net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, port)))
	}

	for _, nic := range ifaces {
		var ln *net.TCPListener
		var lErr error
		if chosenPort == 0 {
			if m.preferredPort != 0 {
				ln, lErr = listenOn(nic.Addr, m.preferredPort)
			}
			if ln == nil {
				ln, lErr = listenOn(nic.Addr, 0)
			}
			if lErr != nil {
				continue
			}
			chosenPort = ln.Addr().(*net.TCPAddr).AddrPort().Port()
		} else {
			ln, lErr = listenOn(nic.Addr, chosenPort)
			if lErr != nil {
				continue
			}
		}
		listeners = append(listeners, ln)
		hp := formatHostPort(nic.Addr, chosenPort)
		endpoints = append(endpoints, WebShareEndpoint{
			URL:    "http://" + hp + "/w/" + token,
			PinURL: "http://" + hp + "/w",
			IP:     nic.Addr.String(),
			Name:   nic.Name,
			Link:   string(nic.Link),
		})
	}
	if len(listeners) == 0 {
		err := errors.New("无法在局域网地址上启动浏览器直连监听端口，请检查防火墙或端口占用")
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return m.Status(), err
	}

	m.mu.Lock()
	m.generation++
	gen := m.generation
	m.enabled = true
	m.mode = normMode
	m.allowInput = allowInput
	m.token = token
	m.pin = pin
	m.port = chosenPort
	m.endpoints = endpoints
	m.listeners = listeners
	m.activeSessionID = ""
	m.activeClient = ""
	m.serviceInvite = pairing.Invite{}
	m.lastError = ""
	m.pinFails = make(map[netip.Addr]*pinFailureBucket)
	srv := m.newHTTPServer(gen)
	m.server = srv
	m.armIdleTimerLocked(gen)
	m.mu.Unlock()

	for _, ln := range listeners {
		listener := ln
		go func() {
			if serveErr := srv.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, net.ErrClosed) {
				log.Printf("[web-share] listener %s stopped: %v", listener.Addr(), serveErr)
			}
		}()
	}
	log.Printf("[web-share] started LAN browser share mode=%s allowInput=%v port=%d endpoints=%d",
		normMode, allowInput, chosenPort, len(endpoints))
	return m.Status(), nil
}

// Stop shuts down the LAN HTTP share server, disconnects any active browser
// client (releasing any extended virtual display), and wipes credentials.
func (m *webShareManager) Stop() WebShareStatus {
	m.mu.Lock()
	srv := m.server
	listeners := m.listeners
	activeSession := m.activeSessionID
	svcInvite := m.serviceInvite
	timer := m.idleTimer

	m.generation++
	m.enabled = false
	m.token = ""
	m.pin = ""
	m.port = 0
	m.endpoints = nil
	m.listeners = nil
	m.server = nil
	m.activeSessionID = ""
	m.activeClient = ""
	m.serviceInvite = pairing.Invite{}
	m.expiresAt = time.Time{}
	m.idleTimer = nil
	m.pinFails = make(map[netip.Addr]*pinFailureBucket)
	m.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if activeSession != "" {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		m.disconnectSession(stopCtx, activeSession, svcInvite)
		cancel()
	}
	if srv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := srv.Shutdown(shutCtx); err != nil {
			_ = srv.Close()
		}
		cancel()
	}
	for _, ln := range listeners {
		_ = ln.Close()
	}
	return m.Status()
}

// Close stops any active browser share listener during app shutdown.
func (m *webShareManager) Close() {
	if m == nil {
		return
	}
	m.Stop()
}

// Status returns a snapshot of the browser share server and VDD readiness.
func (m *webShareManager) Status() WebShareStatus {
	vddReady, vddDetail := m.vddStatus()
	m.mu.Lock()
	defer m.mu.Unlock()

	st := WebShareStatus{
		Enabled:      m.enabled,
		Mode:         m.mode,
		AllowInput:   m.allowInput,
		VDDReady:     vddReady,
		VDDDetail:    vddDetail,
		Platform:     runtime.GOOS,
		ActiveClient: m.activeClient,
		LastError:    m.lastError,
	}
	if st.Mode == "" {
		st.Mode = WebShareModeExtend
	}
	if m.activeClient != "" {
		st.ActiveCount = 1
	}
	if m.enabled && len(m.endpoints) > 0 {
		st.URL = m.endpoints[0].URL
		st.PinURL = m.endpoints[0].PinURL
		st.PIN = m.pin
		st.Endpoints = append([]WebShareEndpoint(nil), m.endpoints...)
		st.URLs = make([]string, len(m.endpoints))
		for i, ep := range m.endpoints {
			st.URLs[i] = ep.URL
		}
		if !m.expiresAt.IsZero() {
			st.ExpiresAt = m.expiresAt.UTC().Format(time.RFC3339)
		}
	}
	return st
}

func (m *webShareManager) armIdleTimerLocked(gen uint64) {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	dur := m.idleTimeout
	if dur <= 0 {
		m.expiresAt = time.Time{}
		return
	}
	m.expiresAt = time.Now().Add(dur)
	m.idleTimer = time.AfterFunc(dur, func() {
		m.mu.Lock()
		if !m.enabled || m.generation != gen {
			m.mu.Unlock()
			return
		}
		if m.activeSessionID != "" {
			// Keep alive while a browser client is actively streaming; re-arm
			// so idle expiry begins once that client disconnects.
			m.armIdleTimerLocked(gen)
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		log.Printf("[web-share] idle timeout reached, stopping LAN browser share")
		m.Stop()
	})
}

func (m *webShareManager) newHTTPServer(gen uint64) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", m.handlePinPage)
	mux.HandleFunc("GET /w", m.handlePinPage)
	mux.HandleFunc("GET /w/", m.handleTokenPage)
	mux.HandleFunc("POST /w/api/auth", m.handleAuth)
	mux.HandleFunc("GET /w/api/info", m.handleInfo)
	mux.HandleFunc("POST /w/api/connect", func(w http.ResponseWriter, r *http.Request) {
		m.handleConnect(w, r, gen)
	})
	mux.HandleFunc("POST /w/api/disconnect", m.handleDisconnect)

	handler := m.requireLANPeer(mux)
	srv := signaling.Server(handler)
	srv.WriteTimeout = 25 * time.Second
	return srv
}

func (m *webShareManager) requireLANPeer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			signaling.Error(w, http.StatusForbidden, "仅允许局域网设备访问")
			return
		}
		ip := remote.Addr().Unmap().WithZone("")
		if !m.allowsPeer(ip) {
			signaling.Error(w, http.StatusForbidden, "仅允许局域网或私有网络设备访问")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		ctx := context.WithValue(r.Context(), admittedPeerKey{}, ip)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func serveWebShareHTML(w http.ResponseWriter, status int, html string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; media-src 'self' blob:; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, html)
}

func (m *webShareManager) handlePinPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/w" {
		http.NotFound(w, r)
		return
	}
	serveWebShareHTML(w, http.StatusOK, webShareClientHTML)
}

func (m *webShareManager) handleTokenPage(w http.ResponseWriter, r *http.Request) {
	cand, ok := strings.CutPrefix(r.URL.Path, "/w/")
	if !ok || cand == "" {
		serveWebShareHTML(w, http.StatusOK, webShareClientHTML)
		return
	}
	if strings.Contains(cand, "/") {
		http.NotFound(w, r)
		return
	}
	if !m.validToken(cand) {
		serveWebShareHTML(w, http.StatusForbidden, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Linzhuo</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#090b10;color:#f5f7fb;font-family:-apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif;padding:24px;text-align:center}.box{max-width:360px;padding:24px;border-radius:16px;background:#141821;border:1px solid rgba(255,255,255,.12)}a{display:inline-block;margin-top:14px;padding:10px 18px;border-radius:10px;background:#0a84ff;color:#fff;text-decoration:none;font-weight:600}</style></head><body><div class="box"><h2>链接已失效</h2><p>请重新扫描主机上的二维码，或使用 6 位访问码连接。</p><a href="/w">输入 6 位访问码</a></div></body></html>`)
		return
	}
	serveWebShareHTML(w, http.StatusOK, webShareClientHTML)
}

func (m *webShareManager) validToken(candidate string) bool {
	m.mu.Lock()
	enabled := m.enabled
	expected := m.token
	m.mu.Unlock()
	return enabled && expected != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

func (m *webShareManager) handleAuth(w http.ResponseWriter, r *http.Request) {
	peer, _ := r.Context().Value(admittedPeerKey{}).(netip.Addr)
	var req struct {
		PIN string `json:"pin"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "访问码格式无效")
		return
	}
	cand := strings.TrimSpace(req.PIN)
	if len(cand) != 6 {
		signaling.Error(w, http.StatusBadRequest, "请输入 6 位数字访问码")
		return
	}

	now := time.Now()
	m.mu.Lock()
	if !m.enabled || m.pin == "" {
		m.mu.Unlock()
		signaling.Error(w, http.StatusForbidden, "主机已关闭浏览器直连共享")
		return
	}
	bucket := m.pinFails[peer]
	if bucket != nil && now.Sub(bucket.windowStart) < webSharePINFailWindow && bucket.failures >= webSharePINMaxFails {
		m.mu.Unlock()
		signaling.Error(w, http.StatusTooManyRequests, "尝试次数过多，请 1 分钟后再试")
		return
	}
	matched := subtle.ConstantTimeCompare([]byte(cand), []byte(m.pin)) == 1
	if !matched {
		if bucket == nil || now.Sub(bucket.windowStart) >= webSharePINFailWindow {
			bucket = &pinFailureBucket{windowStart: now, failures: 1}
			m.pinFails[peer] = bucket
		} else {
			bucket.failures++
		}
		m.mu.Unlock()
		signaling.Error(w, http.StatusUnauthorized, "6 位访问码不正确，请核对后重试")
		return
	}
	delete(m.pinFails, peer)
	token := m.token
	mode := m.mode
	allowInput := m.allowInput
	m.mu.Unlock()

	vddReady, _ := m.vddStatus()
	signaling.JSON(w, http.StatusOK, struct {
		Token      string `json:"token"`
		Mode       string `json:"mode"`
		AllowInput bool   `json:"allowInput"`
		HostName   string `json:"hostName"`
		VDDReady   bool   `json:"vddReady"`
		Platform   string `json:"platform"`
	}{
		Token:      token,
		Mode:       mode,
		AllowInput: allowInput,
		HostName:   m.hostName(),
		VDDReady:   vddReady,
		Platform:   runtime.GOOS,
	})
}

func (m *webShareManager) handleInfo(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(bearer(r)) {
		signaling.Error(w, http.StatusUnauthorized, "访问凭证无效或已过期，请重新扫码")
		return
	}
	m.mu.Lock()
	mode := m.mode
	allowInput := m.allowInput
	m.mu.Unlock()
	vddReady, _ := m.vddStatus()
	signaling.JSON(w, http.StatusOK, struct {
		HostName   string `json:"hostName"`
		Mode       string `json:"mode"`
		AllowInput bool   `json:"allowInput"`
		VDDReady   bool   `json:"vddReady"`
		Platform   string `json:"platform"`
	}{
		HostName:   m.hostName(),
		Mode:       mode,
		AllowInput: allowInput,
		VDDReady:   vddReady,
		Platform:   runtime.GOOS,
	})
}

func describeBrowserClient(ua string, peer netip.Addr) string {
	low := strings.ToLower(ua)
	label := "Browser"
	switch {
	case strings.Contains(low, "ipad"):
		label = "iPad"
	case strings.Contains(low, "iphone"):
		label = "iPhone"
	case strings.Contains(low, "android"):
		label = "Android"
	case strings.Contains(low, "macintosh"):
		label = "Mac"
	case strings.Contains(low, "windows"):
		label = "Windows"
	case strings.Contains(low, "linux"):
		label = "Linux"
	}
	if peer.IsValid() {
		return fmt.Sprintf("%s (%s)", label, peer.String())
	}
	return label
}

func (m *webShareManager) handleConnect(w http.ResponseWriter, r *http.Request, gen uint64) {
	if !m.validToken(bearer(r)) {
		signaling.Error(w, http.StatusUnauthorized, "访问凭证无效或已过期，请重新扫码")
		return
	}
	peer, _ := r.Context().Value(admittedPeerKey{}).(netip.Addr)
	var req struct {
		Preset       string                    `json:"preset"`
		Offer        webrtc.SessionDescription `json:"offer"`
		ViewerWidth  int                       `json:"viewerWidth,omitempty"`
		ViewerHeight int                       `json:"viewerHeight,omitempty"`
		PreferCodec  string                    `json:"preferCodec,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Offer.Type != webrtc.SDPTypeOffer || req.Offer.SDP == "" {
		signaling.Error(w, http.StatusBadRequest, "连接描述无效")
		return
	}
	if req.Preset == "" {
		req.Preset = "auto"
	}

	m.mu.Lock()
	if !m.enabled || m.generation != gen {
		m.mu.Unlock()
		signaling.Error(w, http.StatusForbidden, "浏览器直连共享已关闭")
		return
	}
	mode := m.mode
	allowInput := m.allowInput
	m.mu.Unlock()

	clientLabel := describeBrowserClient(r.UserAgent(), peer)
	offerReq := browserShareOffer{
		Source:       peer,
		Local:        requestLocalAddress(r),
		Preset:       req.Preset,
		Offer:        req.Offer,
		ViewerWidth:  req.ViewerWidth,
		ViewerHeight: req.ViewerHeight,
		PreferCodec:  req.PreferCodec,
		DisplayMode:  mode,
		AllowInput:   allowInput,
		OnSessionClosed: func(closedID string) {
			m.onSessionClosed(gen, closedID)
		},
	}

	var answer signaling.Answer
	var code int
	var errMsg string
	var svcInvite pairing.Invite

	if m.connectFn != nil {
		answer, code, errMsg = m.connectFn(r.Context(), offerReq)
	} else if m.desktop != nil {
		answer, svcInvite, code, errMsg = m.desktop.connectBrowserShare(r.Context(), offerReq)
	} else {
		code, errMsg = http.StatusServiceUnavailable, "被控端服务尚未就绪"
	}
	if code != http.StatusOK {
		if code == 0 {
			code = http.StatusBadGateway
		}
		signaling.Error(w, code, errMsg)
		return
	}

	m.mu.Lock()
	if m.enabled && m.generation == gen {
		m.activeSessionID = answer.Session
		m.activeClient = clientLabel
		m.serviceInvite = svcInvite
		m.lastError = ""
	}
	m.mu.Unlock()

	signaling.JSON(w, http.StatusOK, struct {
		Session    string                    `json:"session"`
		Answer     webrtc.SessionDescription `json:"answer"`
		Mode       string                    `json:"mode"`
		AllowInput bool                      `json:"allowInput"`
		HostName   string                    `json:"hostName"`
	}{
		Session:    answer.Session,
		Answer:     answer.Answer,
		Mode:       mode,
		AllowInput: allowInput,
		HostName:   m.hostName(),
	})
}

func (m *webShareManager) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(bearer(r)) {
		signaling.Error(w, http.StatusUnauthorized, "访问凭证无效或已过期")
		return
	}
	var req signaling.Disconnect
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" {
		signaling.Error(w, http.StatusBadRequest, "会话编号无效")
		return
	}
	m.mu.Lock()
	matched := m.activeSessionID != "" && m.activeSessionID == req.Session
	svcInvite := m.serviceInvite
	gen := m.generation
	if matched {
		m.activeSessionID = ""
		m.activeClient = ""
		m.serviceInvite = pairing.Invite{}
		m.armIdleTimerLocked(gen)
	}
	m.mu.Unlock()
	if matched {
		m.disconnectSession(r.Context(), req.Session, svcInvite)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *webShareManager) onSessionClosed(gen uint64, closedID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.generation != gen || m.activeSessionID != closedID {
		return
	}
	m.activeSessionID = ""
	m.activeClient = ""
	m.serviceInvite = pairing.Invite{}
	if m.enabled {
		m.armIdleTimerLocked(gen)
	}
}

func (m *webShareManager) disconnectSession(ctx context.Context, sessionID string, svcInvite pairing.Invite) {
	if m.disconnectFn != nil {
		m.disconnectFn(ctx, sessionID)
		return
	}
	if m.desktop != nil {
		m.desktop.disconnectBrowserShare(ctx, sessionID, svcInvite)
	}
}

// Desktop integration methods.

func (d *Desktop) ensureWebShare() *webShareManager {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.webShare == nil {
		d.webShare = newWebShareManager(d.ctx, d)
	}
	return d.webShare
}

// WebShareStatus reports the current state of the opt-in LAN browser share listener.
func (d *Desktop) WebShareStatus() WebShareStatus {
	return d.ensureWebShare().Status()
}

// StartWebShare enables the opt-in LAN browser share listener in either
// "extend" (Wireless Extended Second Screen) or "mirror" mode.
func (d *Desktop) StartWebShare(ctx context.Context, mode string, allowInput bool) (WebShareStatus, error) {
	return d.ensureWebShare().Start(ctx, mode, allowInput)
}

// StopWebShare stops the opt-in LAN browser share listener and disconnects
// any active browser client cleanly.
func (d *Desktop) StopWebShare() WebShareStatus {
	d.mu.Lock()
	ws := d.webShare
	d.mu.Unlock()
	if ws == nil {
		return d.WebShareStatus()
	}
	return ws.Stop()
}

func (d *Desktop) closeWebShare() {
	d.mu.Lock()
	ws := d.webShare
	d.mu.Unlock()
	if ws != nil {
		ws.Close()
	}
}

func (d *Desktop) ensureHostForWebShare(ctx context.Context) error {
	if h := d.activeHostInstance(); h != nil {
		return nil
	}
	st := d.Status()
	if st.ServiceManaged {
		if st.Invite != "" {
			return nil
		}
		// Service may still be coming up briefly; wait up to 2s.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st = d.Status(); st.Invite != "" {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(120 * time.Millisecond):
			}
		}
		return errors.New("无人值守系统服务尚未就绪，请稍后重试")
	}
	if _, err := d.start(0); err != nil {
		return err
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if h := d.activeHostInstance(); h != nil {
			return nil
		}
		cur := d.Status()
		if cur.State == "idle" && cur.Error != "" {
			return errors.New(cur.Error)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	if runtime.GOOS == "darwin" {
		if screenOK, _ := capture.PlatformPermissions(); !screenOK {
			return errors.New("请先授予邻桌 macOS「屏幕录制」权限后再开启无线副屏 / 浏览器直连")
		}
	}
	return errors.New("本机被控服务正在准备（如首次下载视频组件），请稍候再试")
}

func (d *Desktop) activeHostInstance() *host {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil && d.run.ctx.Err() == nil && d.run.host != nil {
		return d.run.host
	}
	return nil
}

func (d *Desktop) connectBrowserShare(ctx context.Context, req browserShareOffer) (signaling.Answer, pairing.Invite, int, string) {
	if h := d.activeHostInstance(); h != nil {
		ans, code, msg := h.connectBrowserShare(ctx, req)
		return ans, pairing.Invite{}, code, msg
	}
	// Windows unattended service mode: forward over pinned TLS using the local
	// service's owner invite, setting X-Linzhuo-Display-Mode and X-Linzhuo-Input-Mode.
	st := d.Status()
	if st.ServiceManaged && st.Invite != "" {
		inv, err := pairing.Parse(st.Invite)
		if err != nil {
			return signaling.Answer{}, pairing.Invite{}, http.StatusBadGateway, "无法解析本机无人值守服务连接信息"
		}
		ans, code, msg := forwardBrowserShareToService(ctx, inv, req)
		return ans, inv, code, msg
	}
	return signaling.Answer{}, pairing.Invite{}, http.StatusServiceUnavailable, "被控端未运行，请在主机开启被控后重试"
}

func (d *Desktop) disconnectBrowserShare(ctx context.Context, sessionID string, svcInvite pairing.Invite) {
	if h := d.activeHostInstance(); h != nil {
		h.disconnectBrowserShare(ctx, sessionID)
		return
	}
	if svcInvite.Token != "" && svcInvite.Address.IsValid() {
		forwardBrowserShareDisconnectToService(ctx, svcInvite, sessionID)
	}
}

func forwardBrowserShareToService(ctx context.Context, inv pairing.Invite, req browserShareOffer) (signaling.Answer, int, string) {
	body, err := json.Marshal(signaling.Offer{Preset: req.Preset, Offer: req.Offer})
	if err != nil {
		return signaling.Answer{}, http.StatusBadRequest, "连接请求无效"
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/connect", bytes.NewReader(body))
	if err != nil {
		return signaling.Answer{}, http.StatusBadGateway, "服务连接地址无效"
	}
	httpReq.Header.Set("Authorization", "Bearer "+inv.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(browserShareHeader, "1")
	if req.DisplayMode != "" {
		httpReq.Header.Set(displayModeHeader, req.DisplayMode)
	}
	if !req.AllowInput {
		httpReq.Header.Set(inputModeHeader, "none")
	}
	if req.ViewerWidth >= 640 && req.ViewerHeight >= 480 {
		httpReq.Header.Set("X-Linzhuo-Screen", fmt.Sprintf("%dx%d", req.ViewerWidth, req.ViewerHeight))
	}
	if req.PreferCodec != "" {
		httpReq.Header.Set(codecHeader, req.PreferCodec)
	}

	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		TLSClientConfig:     inv.TLSConfig(),
		TLSHandshakeTimeout: 4 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   18 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return signaling.Answer{}, http.StatusBadGateway, "无法连接本机无人值守服务，请确认服务正在运行"
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, signaling.MaxBody))
	if resp.StatusCode != http.StatusOK {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errPayload) == nil && errPayload.Error != "" {
			return signaling.Answer{}, resp.StatusCode, errPayload.Error
		}
		return signaling.Answer{}, resp.StatusCode, "本机无人值守服务拒绝了连接请求"
	}
	var ans signaling.Answer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return signaling.Answer{}, http.StatusBadGateway, "无法解析服务返回的连接响应"
	}
	return ans, http.StatusOK, ""
}

func forwardBrowserShareDisconnectToService(ctx context.Context, inv pairing.Invite, sessionID string) {
	body, err := json.Marshal(signaling.Disconnect{Session: sessionID})
	if err != nil {
		return
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/disconnect", bytes.NewReader(body))
	if err != nil {
		return
	}
	httpReq.Header.Set("Authorization", "Bearer "+inv.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSClientConfig:     inv.TLSConfig(),
		TLSHandshakeTimeout: 3 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(httpReq)
	if err == nil {
		_ = resp.Body.Close()
	}
}
