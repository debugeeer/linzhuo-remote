package viewer

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	brand "lanremote/assets"
	"lanremote/internal/diag"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

//go:embed web/*
var assets embed.FS

func Serve(ctx context.Context, port uint16, output io.Writer) error {
	server, listener, origin, err := localServer(port, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "请在本机 Chrome 或 Edge 打开 %s\n然后粘贴被控端生成的配对链接。\n", origin)
	return serveLocal(ctx, server, listener)
}

func localServer(port uint16, desktop *desktopEndpoints) (*http.Server, *net.TCPListener, string, error) {
	listener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port)))
	if err != nil {
		return nil, nil, "", err
	}
	address := listener.Addr().String()
	origin := "http://" + address
	web, err := fs.Sub(assets, "web")
	if err != nil {
		_ = listener.Close()
		return nil, nil, "", err
	}
	routes := http.NewServeMux()
	approvals := newLANApprovals(desktop)
	routes.HandleFunc("POST /api/pairing/lan-approval", approvals.request)
	routes.HandleFunc("POST /api/connect", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Invite       string `json:"invite"`
			ViewerWidth  int    `json:"viewerWidth,omitempty"`
			ViewerHeight int    `json:"viewerHeight,omitempty"`
			LocalCursor  bool   `json:"localCursor,omitempty"`
			PreferCodec  string `json:"preferCodec,omitempty"`
			Prefer444    bool   `json:"prefer444,omitempty"`
			signaling.Offer
		}
		if err := signaling.ReadJSON(w, r, &request); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		var headers map[string]string
		if request.ViewerWidth >= 640 && request.ViewerHeight >= 480 {
			headers = map[string]string{
				"X-Linzhuo-Screen": fmt.Sprintf("%dx%d", request.ViewerWidth, request.ViewerHeight),
			}
		}
		if request.LocalCursor {
			if headers == nil {
				headers = make(map[string]string, 1)
			}
			headers["X-Linzhuo-Cursor"] = "local"
		}
		if codec := strings.ToLower(strings.TrimSpace(request.PreferCodec)); codec == "h265" || codec == "hevc" {
			if headers == nil {
				headers = make(map[string]string, 1)
			}
			headers["X-Linzhuo-Codec"] = "h265"
		}
		if request.Prefer444 {
			if headers == nil {
				headers = make(map[string]string, 1)
			}
			headers["X-Linzhuo-Chroma"] = "444"
		}
		forwardWithHeaders(w, r, request.Invite, "/connect", request.Offer, headers, approvals)
	})
	routes.HandleFunc("POST /api/disconnect", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Invite string `json:"invite"`
			signaling.Disconnect
		}
		if err := signaling.ReadJSON(w, r, &request); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		forward(w, r, request.Invite, "/disconnect", request.Disconnect)
	})
	routes.HandleFunc("POST /api/link", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Invite string `json:"invite"`
		}
		if err := signaling.ReadJSON(w, r, &request); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		invite, err := pairing.Parse(request.Invite)
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		addresses, err := invite.Resolve(ctx)
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		link := netinfo.Unknown
		for _, address := range addresses {
			if link = netinfo.RouteLink(ctx, address); link != netinfo.Unknown {
				break
			}
		}
		signaling.JSON(w, http.StatusOK, struct {
			Link string `json:"link"`
		}{string(link)})
	})
	routes.HandleFunc("POST /api/pairing/address", changePairingAddress)
	routes.HandleFunc("POST /api/files/upload", uploadFile)
	routes.HandleFunc("POST /api/files/inbox", fileInbox)
	routes.HandleFunc("POST /api/files/download", downloadFile)
	routes.HandleFunc("POST /api/logs/client", recordClientLog)
	if desktop != nil {
		desktop.register(routes, origin)
	}
	routes.Handle("GET /brand/", http.FileServerFS(brand.Brand))
	routes.Handle("GET /", http.FileServerFS(web))
	server := signaling.Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if desktop == nil && (strings.HasPrefix(r.URL.Path, "/api/host/") ||
			strings.HasPrefix(r.URL.Path, "/api/hub/") ||
			strings.HasPrefix(r.URL.Path, "/api/fs/") ||
			strings.HasPrefix(r.URL.Path, "/api/kvm/") ||
			strings.HasPrefix(r.URL.Path, "/api/terminal/") ||
			strings.HasPrefix(r.URL.Path, "/api/tunnels") ||
			strings.HasPrefix(r.URL.Path, "/api/web-share/") ||
			strings.HasPrefix(r.URL.Path, "/api/security/")) {
			http.NotFound(w, r)
			return
		}
		if r.Host != address || ((r.Method == http.MethodPost || r.Method == http.MethodDelete) && r.Header.Get("Origin") != origin) {
			signaling.Error(w, http.StatusForbidden, "请从主控端终端显示的本机地址打开界面")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		routes.ServeHTTP(w, r)
	}))
	return server, listener, origin, nil
}

func changePairingAddress(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite  string `json:"invite"`
		Address string `json:"address"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "配对参数无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err == nil && strings.TrimSpace(req.Address) != "" {
		invite, err = invite.WithEndpoint(req.Address)
	}
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		Invite  string `json:"invite"`
		Address string `json:"address"`
	}{invite.String(), invite.Authority()})
}

func serveLocal(ctx context.Context, server *http.Server, listener net.Listener) error {
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func forward(w http.ResponseWriter, r *http.Request, rawInvite string, path string, value any) {
	forwardWithHeaders(w, r, rawInvite, path, value, nil, nil)
}

func forwardWithHeaders(w http.ResponseWriter, r *http.Request, rawInvite string, path string, value any, extraHeaders map[string]string, approvals *lanApprovals) {
	invite, err := pairing.Parse(rawInvite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body, err := json.Marshal(value)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "连接请求无效")
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"https://"+invite.Authority()+path, bytes.NewReader(body))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	request.Header.Set("Authorization", "Bearer "+invite.Token)
	request.Header.Set("Content-Type", "application/json")
	for k, v := range extraHeaders {
		request.Header.Set(k, v)
	}
	// Trace the outbound connection so a TLS timeout is distinguishable from
	// a blocked TCP port, including when http.Client wraps the underlying error.
	var tcpConnected, tlsConnected atomic.Bool
	var endpoint atomic.Pointer[netip.AddrPort]
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() { tcpConnected.Store(true) },
		GotConn: func(info httptrace.GotConnInfo) {
			tlsConnected.Store(true)
			if addr, ok := info.Conn.RemoteAddr().(*net.TCPAddr); ok {
				actual := addr.AddrPort()
				endpoint.Store(&actual)
			}
		},
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	timeout := 14 * time.Second
	if path == "/connect" {
		// TCP and TLS may each take four seconds on a cold connection.
		// Leave the host its eight-second ICE gathering window as well.
		timeout = 18 * time.Second
	}
	response, err := peerClient(invite, timeout).Do(request)
	if err != nil {
		address := invite.Authority()
		log.Printf("[viewer] POST https://%s%s 网络错误: %v", address, path, err)
		var message string
		switch {
		case errors.Is(err, pairing.ErrFingerprint):
			message = pairing.ErrFingerprint.Error()
		case tlsConnected.Load():
			message = fmt.Sprintf("已与 %s 完成 TLS 握手，未收到信令响应。请确认被控服务仍在运行。", address)
		case tcpConnected.Load():
			message = fmt.Sprintf("已连接 %s 的 TCP 端口，TLS 握手未完成。请确认该端口运行的是当前配对的邻桌服务。", address)
		default:
			message = fmt.Sprintf("无法连接被控端 %s 的 TCP 端口。请确认已开启被控、地址可达，并检查该端口的入站规则。", address)
		}
		if path == "/connect" && !errors.Is(err, pairing.ErrFingerprint) {
			w.Header().Set("X-LanRemote-Retryable", "1")
		}
		signaling.Error(w, http.StatusBadGateway, message)
		return
	}
	if path == "/connect" && approvals != nil && approvals.challenge(w, response, invite, endpoint.Load()) {
		return
	}
	writePeerResponse(w, response)
}

func recordClientLog(w http.ResponseWriter, r *http.Request) {
	var entry struct {
		Level   string `json:"level"`
		Tag     string `json:"tag"`
		Session string `json:"session"`
		Message string `json:"message"`
	}
	if err := signaling.ReadJSON(w, r, &entry); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	msg := strings.TrimSpace(diag.Sanitize(entry.Message))
	if msg == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(msg) > 1500 {
		msg = msg[:1500] + "…"
	}
	tag := strings.TrimSpace(entry.Tag)
	if tag == "" {
		tag = "ui"
	}
	level := strings.ToUpper(strings.TrimSpace(entry.Level))
	if level == "" {
		level = "INFO"
	}
	if sess := strings.TrimSpace(entry.Session); sess != "" {
		log.Printf("[viewer-%s] %s (%s): %s", tag, level, sess, msg)
	} else {
		log.Printf("[viewer-%s] %s: %s", tag, level, msg)
	}
	w.WriteHeader(http.StatusNoContent)
}

func peerClient(invite pairing.Invite, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext:     invite.DialContext,
		TLSClientConfig: invite.TLSConfig(), TLSHandshakeTimeout: 4 * time.Second,
		DisableKeepAlives: true,
	}
	return &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func writePeerResponse(w http.ResponseWriter, response *http.Response) {
	defer response.Body.Close()
	target := ""
	if response.Request != nil && response.Request.URL != nil {
		target = response.Request.URL.String()
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, signaling.MaxBody+1))
	if err != nil || len(data) > signaling.MaxBody || (response.StatusCode != http.StatusNoContent && !json.Valid(data)) ||
		(response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNoContent && response.StatusCode/100 < 4) {
		log.Printf("[viewer] %s 返回无效响应 HTTP %d err=%v len=%d", target, response.StatusCode, err, len(data))
		signaling.Error(w, http.StatusBadGateway, "被控端返回了无效的连接响应")
		return
	}
	if response.StatusCode >= 400 {
		log.Printf("[viewer] %s 返回 HTTP %d: %s", target, response.StatusCode, strings.TrimSpace(diag.Sanitize(string(data))))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(response.StatusCode)
	if response.StatusCode != http.StatusNoContent {
		_, _ = w.Write(data)
	}
}
