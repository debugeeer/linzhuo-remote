package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLocalMCPPort is the fixed loopback port for Linzhuo's built-in
	// Streamable HTTP MCP interface (127.0.0.1:48738/mcp).
	DefaultLocalMCPPort uint16 = 48738

	// DefaultLocalMCPAddr is the fixed loopback host:port bind address.
	DefaultLocalMCPAddr = "127.0.0.1:48738"

	// DefaultLocalMCPURL is the zero-path, cross-platform Streamable HTTP MCP URL
	// consumed by AI clients on the local machine.
	DefaultLocalMCPURL = "http://127.0.0.1:48738/mcp"
)

// LocalMCPHealth describes the non-secret status of a running local MCP bridge.
type LocalMCPHealth struct {
	OK      bool   `json:"ok"`
	URL     string `json:"url"`
	HubName string `json:"hubName,omitempty"`
	HubID   string `json:"hubId,omitempty"`
	Address string `json:"address,omitempty"`
	Caller  string `json:"caller,omitempty"`
}

// LocalMCPBridgeOptions configures a loopback-only Streamable HTTP MCP bridge.
type LocalMCPBridgeOptions struct {
	// ListenAddr defaults to DefaultLocalMCPAddr ("127.0.0.1:48738").
	// Tests may set "127.0.0.1:0" for an ephemeral loopback port.
	ListenAddr string

	// Version is reported in MCP initialize serverInfo.
	Version string

	// Caller overrides the caller display name shown on Host's supervision banner.
	Caller string

	// ResolveConfig loads the active saved HubConfig (e.g. from mcp-hub.json).
	// Return os.ErrNotExist when no Hub credentials are saved.
	ResolveConfig func() (HubConfig, error)

	// LogOut receives diagnostic output (never secret tokens).
	LogOut io.Writer
}

type mcpSessionCtxKey struct{}

// WithMCPSessionID binds a logical MCP client session ID to ctx so multiple
// Streamable HTTP clients sharing one LocalMCPBridge maintain isolated remote
// device sessions without kicking or hijacking each other.
func WithMCPSessionID(ctx context.Context, sessionID string) context.Context {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ctx
	}
	return context.WithValue(ctx, mcpSessionCtxKey{}, sid)
}

func mcpSessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sid, ok := ctx.Value(mcpSessionCtxKey{}).(string); ok {
		return strings.TrimSpace(sid)
	}
	return ""
}

// LocalMCPBridge exposes Linzhuo's native MCP server over a strict loopback
// Streamable HTTP endpoint (http://127.0.0.1:48738/mcp). It listens ONLY while
// valid saved Hub credentials exist, hot-reloads on credential updates, and
// stops automatically when credentials are revoked.
type LocalMCPBridge struct {
	listenAddr    string
	version       string
	caller        string
	resolveConfig func() (HubConfig, error)
	logOut        io.Writer

	mu            sync.Mutex
	closed        bool
	httpServer    *http.Server
	listener      net.Listener
	boundAddr     string
	mcpServer     *Server
	activeCfg     HubConfig
	hasActiveCfg  bool
	sessionIDs    map[string]time.Time
	delegatedHost bool // true when another local Linzhuo process (e.g. LinzhuoService) owns 127.0.0.1:48738

	sseMu      sync.Mutex
	nextSSEID  uint64
	sseClients map[uint64]chan []byte
}

// NewLocalMCPBridge creates a stopped bridge; call Sync() to bind when ready.
func NewLocalMCPBridge(opts LocalMCPBridgeOptions) *LocalMCPBridge {
	addr := strings.TrimSpace(opts.ListenAddr)
	if addr == "" {
		addr = DefaultLocalMCPAddr
	}
	resolve := opts.ResolveConfig
	if resolve == nil {
		resolve = func() (HubConfig, error) {
			return ResolveHubConfig("auto")
		}
	}
	logOut := opts.LogOut
	if logOut == nil {
		logOut = io.Discard
	}
	return &LocalMCPBridge{
		listenAddr:    addr,
		version:       opts.Version,
		caller:        strings.TrimSpace(opts.Caller),
		resolveConfig: resolve,
		logOut:        logOut,
		sessionIDs:    make(map[string]time.Time),
		sseClients:    make(map[uint64]chan []byte),
	}
}

// URL returns the active Streamable HTTP MCP endpoint URL (or DefaultLocalMCPURL).
func (b *LocalMCPBridge) URL() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.boundAddr != "" {
		return "http://" + b.boundAddr + "/mcp"
	}
	return "http://" + b.listenAddr + "/mcp"
}

// Health returns the current local bridge health snapshot. If another local
// Linzhuo process (such as LinzhuoService) owns the loopback port, it probes
// that instance's loopback /health endpoint.
func (b *LocalMCPBridge) Health(ctx context.Context) LocalMCPHealth {
	b.mu.Lock()
	running := b.listener != nil && b.mcpServer != nil && b.hasActiveCfg
	bound := b.boundAddr
	cfg := b.activeCfg
	delegated := b.delegatedHost
	addr := b.listenAddr
	caller := b.caller
	b.mu.Unlock()

	if running {
		if caller == "" {
			if host, err := os.Hostname(); err == nil {
				caller = strings.TrimSpace(host)
			}
		}
		return LocalMCPHealth{
			OK:      true,
			URL:     "http://" + bound + "/mcp",
			HubName: cfg.Name,
			HubID:   cfg.SafeID(),
			Address: cfg.Address,
			Caller:  caller,
		}
	}

	if delegated || addr == DefaultLocalMCPAddr {
		if probed, ok := ProbeLocalMCPHealth(ctx, addr); ok {
			return probed
		}
	}

	return LocalMCPHealth{
		OK:  false,
		URL: "http://" + addr + "/mcp",
	}
}

// Sync reloads saved Hub credentials and starts, hot-swaps, or stops the
// loopback Streamable HTTP listener accordingly.
func (b *LocalMCPBridge) Sync() error {
	cfg, err := b.resolveConfig()
	if err != nil {
		b.mu.Lock()
		b.stopLocked()
		b.mu.Unlock()
		return nil
	}
	if err := cfg.Validate(); err != nil {
		b.mu.Lock()
		b.stopLocked()
		b.mu.Unlock()
		return nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}

	// Fast path: already running with the exact same Hub credentials.
	if b.listener != nil && b.mcpServer != nil && b.hasActiveCfg && b.activeCfg == cfg {
		return nil
	}

	hubClient, err := NewHubClient(cfg, b.caller)
	if err != nil {
		return err
	}
	auditPath := ""
	if b.listenAddr == DefaultLocalMCPAddr {
		auditPath = DefaultAuditLogPath()
	}
	srv, err := NewServer(ServerConfig{
		Version:      b.version,
		MonitorAddr:  "127.0.0.1:0",
		AuditLogPath: auditPath,
		LogOut:       b.logOut,
		Hub:          hubClient,
	})
	if err != nil {
		hubClient.Close()
		return err
	}

	// Ensure HTTP listener is bound strictly on loopback.
	if b.listener == nil {
		ln, bindErr := listenStrictLoopback(b.listenAddr)
		if bindErr != nil {
			_ = srv.Close()
			// When another local Linzhuo process (e.g. LinzhuoService) already hosts
			// 127.0.0.1:48738, defer gracefully without failing the caller.
			probeCtx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			_, healthy := ProbeLocalMCPHealth(probeCtx, b.listenAddr)
			cancel()
			if healthy {
				b.delegatedHost = true
				b.activeCfg = cfg
				b.hasActiveCfg = true
				return nil
			}
			return fmt.Errorf("无法监听本机 MCP 接口 %s: %w", b.listenAddr, bindErr)
		}
		httpSrv := &http.Server{
			Handler:           b.httpHandler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      120 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		b.listener = ln
		b.httpServer = httpSrv
		b.boundAddr = ln.Addr().String()
		b.delegatedHost = false
		log.Printf("[mcp-http] 本机 MCP 接口已启动 (http://%s/mcp, hub=%q id=%s)", b.boundAddr, cfg.Name, cfg.SafeID())
		go func(server *http.Server, listener net.Listener) {
			if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, net.ErrClosed) {
				log.Printf("[mcp-http] 本机 MCP 接口退出: %v", serveErr)
			}
		}(httpSrv, ln)
	} else {
		log.Printf("[mcp-http] 本机 MCP 接口已热更新凭据 (http://%s/mcp, hub=%q id=%s)", b.boundAddr, cfg.Name, cfg.SafeID())
	}

	prev := b.mcpServer
	b.mcpServer = srv
	b.activeCfg = cfg
	b.hasActiveCfg = true
	b.delegatedHost = false
	if prev != nil {
		go func() { _ = prev.Close() }()
		go b.NotifyToolsChanged()
	}
	return nil
}

// NotifyToolsChanged pushes an MCP notifications/tools/list_changed event to
// all connected Streamable HTTP SSE clients so they refresh tool definitions
// (e.g. after Hub credential reload or read-only policy change).
func (b *LocalMCPBridge) NotifyToolsChanged() {
	if b == nil {
		return
	}
	payload := []byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`)
	b.sseMu.Lock()
	for _, ch := range b.sseClients {
		select {
		case ch <- payload:
		default:
		}
	}
	b.sseMu.Unlock()
}

// Close shuts down the loopback MCP HTTP server and active session cleanly.
func (b *LocalMCPBridge) Close() error {
	b.mu.Lock()
	b.closed = true
	b.stopLocked()
	b.mu.Unlock()
	return nil
}

func (b *LocalMCPBridge) stopLocked() {
	srv := b.httpServer
	ln := b.listener
	mcpSrv := b.mcpServer
	wasRunning := ln != nil
	b.httpServer = nil
	b.listener = nil
	b.boundAddr = ""
	b.mcpServer = nil
	b.activeCfg = HubConfig{}
	b.hasActiveCfg = false
	b.delegatedHost = false
	b.sessionIDs = make(map[string]time.Time)

	b.sseMu.Lock()
	for id, ch := range b.sseClients {
		close(ch)
		delete(b.sseClients, id)
	}
	b.sseMu.Unlock()

	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if mcpSrv != nil {
		go func() { _ = mcpSrv.Close() }()
	}
	if wasRunning {
		log.Printf("[mcp-http] 本机 MCP 接口已关闭")
	}
}

func listenStrictLoopback(addr string) (net.Listener, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return nil, errors.New("loopback listen address must be host:port")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return nil, errors.New("local MCP bridge must bind strictly to loopback (127.0.0.1 or ::1)")
	}
	if _, err := strconv.Atoi(portStr); err != nil {
		return nil, errors.New("invalid loopback port")
	}
	network := "tcp4"
	if ip.Is6() {
		network = "tcp6"
	}
	return net.Listen(network, net.JoinHostPort(ip.String(), portStr))
}

func (b *LocalMCPBridge) httpHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", b.handleMCP)
	mux.HandleFunc("/health", b.handleHealth)
	return b.requireLoopbackGuard(mux)
}

func (b *LocalMCPBridge) requireLoopbackGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !remote.Addr().IsLoopback() {
			http.Error(w, "loopback only", http.StatusForbidden)
			return
		}
		// Reject any browser-originated request (blocks CSRF and cross-origin probes).
		if strings.TrimSpace(r.Header.Get("Origin")) != "" || strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")) != "" {
			http.Error(w, "browser cross-origin requests are forbidden", http.StatusForbidden)
			return
		}
		// Strict Host header validation blocks DNS rebinding attacks.
		b.mu.Lock()
		bound := b.boundAddr
		b.mu.Unlock()
		if !isAllowedLoopbackHost(r.Host, bound) {
			http.Error(w, "invalid loopback Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isAllowedLoopbackHost(reqHost, boundAddr string) bool {
	reqHost = strings.TrimSpace(reqHost)
	if reqHost == "" {
		return false
	}
	_, boundPort, err := net.SplitHostPort(boundAddr)
	if err != nil || boundPort == "" {
		return false
	}
	host, port, err := net.SplitHostPort(reqHost)
	if err != nil {
		return false
	}
	if port != boundPort {
		return false
	}
	h := strings.ToLower(strings.Trim(host, "[]"))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (b *LocalMCPBridge) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	health := b.Health(r.Context())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !health.OK {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(health)
}

func (b *LocalMCPBridge) handleMCPSSE(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		w.Header().Set("Allow", "POST, DELETE, GET")
		http.Error(w, "GET /mcp requires Accept: text/event-stream", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE streaming unsupported", http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
		w.Header().Set("Mcp-Session-Id", sid)
	}
	w.WriteHeader(http.StatusOK)

	ch := make(chan []byte, 8)
	b.sseMu.Lock()
	b.nextSSEID++
	id := b.nextSSEID
	if b.sseClients == nil {
		b.sseClients = make(map[uint64]chan []byte)
	}
	b.sseClients[id] = ch
	b.sseMu.Unlock()

	defer func() {
		b.sseMu.Lock()
		delete(b.sseClients, id)
		b.sseMu.Unlock()
	}()

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (b *LocalMCPBridge) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		b.handleMCPSSE(w, r)
		return
	case http.MethodDelete:
		if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
			b.mu.Lock()
			delete(b.sessionIDs, sid)
			srv := b.mcpServer
			b.mu.Unlock()
			if srv != nil {
				srv.CloseClientSession(context.Background(), sid)
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
		// Handled below.
	default:
		w.Header().Set("Allow", "POST, DELETE, GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if ct != "" && !strings.HasPrefix(ct, "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	b.mu.Lock()
	srv := b.mcpServer
	b.mu.Unlock()
	if srv == nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: errCodeInternalError, Message: noSavedHubConfigMsg},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxRPCMessageBytes+1))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	if len(body) > maxRPCMessageBytes {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: errCodeParseError, Message: "empty JSON-RPC payload"},
		})
		return
	}

	transport := srv.Transport()

	// Support JSON-RPC 2.0 batch arrays cleanly as well as single requests.
	if trimmed[0] == '[' {
		var batch []RPCRequest
		if err := json.Unmarshal(trimmed, &batch); err != nil || len(batch) == 0 {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(RPCResponse{
				JSONRPC: jsonRPCVersion,
				ID:      json.RawMessage("null"),
				Error:   &RPCError{Code: errCodeParseError, Message: "invalid JSON-RPC batch"},
			})
			return
		}
		reqSID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		responses := make([]RPCResponse, 0, len(batch))
		var newSessionID string
		for _, req := range batch {
			if req.Method == "initialize" && newSessionID == "" {
				newSessionID = b.issueSessionID()
				reqSID = newSessionID
			}
			reqCtx := WithMCPSessionID(r.Context(), reqSID)
			if resp := transport.HandleRequest(reqCtx, req); resp != nil {
				responses = append(responses, *resp)
			}
		}
		if newSessionID != "" {
			w.Header().Set("Mcp-Session-Id", newSessionID)
		} else if reqSID != "" {
			w.Header().Set("Mcp-Session-Id", reqSID)
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(responses)
		return
	}

	var req RPCRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: errCodeParseError, Message: "invalid JSON payload"},
		})
		return
	}

	reqSID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if req.Method == "initialize" {
		reqSID = b.issueSessionID()
		w.Header().Set("Mcp-Session-Id", reqSID)
	} else if reqSID != "" {
		w.Header().Set("Mcp-Session-Id", reqSID)
		b.touchSessionID(reqSID)
	}

	reqCtx := WithMCPSessionID(r.Context(), reqSID)
	resp := transport.HandleRequest(reqCtx, req)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func (b *LocalMCPBridge) touchSessionID(sid string) {
	if sid == "" {
		return
	}
	b.mu.Lock()
	b.sessionIDs[sid] = time.Now()
	b.mu.Unlock()
}

func (b *LocalMCPBridge) issueSessionID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	sid := "lz-" + hex.EncodeToString(raw[:])
	now := time.Now()
	var expired []string
	var srv *Server
	b.mu.Lock()
	if len(b.sessionIDs) > 128 {
		cutoff := now.Add(-24 * time.Hour)
		for k, ts := range b.sessionIDs {
			if ts.Before(cutoff) {
				delete(b.sessionIDs, k)
				expired = append(expired, k)
			}
		}
		srv = b.mcpServer
	}
	b.sessionIDs[sid] = now
	b.mu.Unlock()
	if srv != nil && len(expired) > 0 {
		go func() {
			for _, id := range expired {
				srv.CloseClientSession(context.Background(), id)
			}
		}()
	}
	return sid
}

// ProbeLocalMCPHealth checks whether a local Linzhuo MCP bridge is actively
// listening on addr (strictly loopback) and returns its non-secret health info.
func ProbeLocalMCPHealth(ctx context.Context, addr string) (LocalMCPHealth, bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = DefaultLocalMCPAddr
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return LocalMCPHealth{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return LocalMCPHealth{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return LocalMCPHealth{}, false
	}
	client := &http.Client{
		Timeout: 800 * time.Millisecond,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Proxy:             nil,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return LocalMCPHealth{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return LocalMCPHealth{}, false
	}
	var out LocalMCPHealth
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&out); err != nil {
		return LocalMCPHealth{}, false
	}
	return out, out.OK
}
