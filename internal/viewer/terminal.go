package viewer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/terminal"
)

const (
	maxViewerTerminalSessions = 16
	maxBufferedStdoutBytes    = 256 << 10
)

type terminalManagerOptions struct {
	configDir     string
	resolveInvite func(deviceID string) (pairing.Invite, bool)
	listPeers     func() []host.HubSyncPeerInfo
	dialFn        func(ctx context.Context, inv pairing.Invite, opts terminal.ClientOptions) (*terminal.Client, error)
	clientCert    func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

type terminalSSEEvent struct {
	Type  string `json:"type"`
	Data  string `json:"data,omitempty"`
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

type terminalSession struct {
	id         string
	deviceID   string
	deviceName string
	client     *terminal.Client

	mu           sync.Mutex
	utf8Carry    []byte
	backlog      []terminalSSEEvent
	backlogBytes int
	exited       bool
	exitCode     int
	exitErr      string
	subCh        chan terminalSSEEvent
	closed       bool
}

func (s *terminalSession) pushStdout(raw []byte) {
	if len(raw) == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	combined := raw
	if len(s.utf8Carry) > 0 {
		combined = append(append([]byte(nil), s.utf8Carry...), raw...)
		s.utf8Carry = nil
	}
	valid, carry := splitValidUTF8Tail(combined)
	if len(carry) > 0 {
		s.utf8Carry = append([]byte(nil), carry...)
	}
	if len(valid) == 0 {
		s.mu.Unlock()
		return
	}
	ev := terminalSSEEvent{Type: "stdout", Data: string(valid)}
	ch := s.subCh
	if ch == nil {
		s.appendBacklogLocked(ev)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	select {
	case ch <- ev:
	default:
		// If subscriber is slow, drop oldest unread event rather than blocking PTY read.
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *terminalSession) pushExit(code int, errMsg string) {
	s.mu.Lock()
	if s.exited {
		s.mu.Unlock()
		return
	}
	s.exited = true
	s.exitCode = code
	s.exitErr = errMsg
	var trailing []byte
	if len(s.utf8Carry) > 0 {
		trailing = s.utf8Carry
		s.utf8Carry = nil
	}
	ev := terminalSSEEvent{Type: "exit", Code: code, Error: errMsg}
	ch := s.subCh
	if ch == nil {
		if len(trailing) > 0 {
			s.appendBacklogLocked(terminalSSEEvent{Type: "stdout", Data: string(trailing)})
		}
		s.appendBacklogLocked(ev)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if len(trailing) > 0 {
		select {
		case ch <- terminalSSEEvent{Type: "stdout", Data: string(trailing)}:
		default:
		}
	}
	select {
	case ch <- ev:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *terminalSession) appendBacklogLocked(ev terminalSSEEvent) {
	s.backlog = append(s.backlog, ev)
	s.backlogBytes += len(ev.Data) + len(ev.Error) + 16
	for s.backlogBytes > maxBufferedStdoutBytes && len(s.backlog) > 1 {
		dropped := s.backlog[0]
		s.backlog = s.backlog[1:]
		s.backlogBytes -= len(dropped.Data) + len(dropped.Error) + 16
	}
}

func (s *terminalSession) attachSubscriber() ([]terminalSSEEvent, chan terminalSSEEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, false
	}
	backlog := s.backlog
	s.backlog = nil
	s.backlogBytes = 0
	if s.subCh != nil {
		close(s.subCh)
	}
	ch := make(chan terminalSSEEvent, 256)
	s.subCh = ch
	return backlog, ch, true
}

func (s *terminalSession) detachSubscriber(ch chan terminalSSEEvent) {
	s.mu.Lock()
	if s.subCh == ch {
		s.subCh = nil
	}
	s.mu.Unlock()
}

func (s *terminalSession) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	ch := s.subCh
	s.subCh = nil
	client := s.client
	s.mu.Unlock()

	if client != nil {
		_ = client.Close()
	}
	if ch != nil {
		close(ch)
	}
}

// splitValidUTF8Tail splits b into a valid UTF-8 prefix and up to 3 trailing
// bytes that belong to an incomplete multibyte UTF-8 sequence.
func splitValidUTF8Tail(b []byte) (valid, carry []byte) {
	n := len(b)
	if n == 0 {
		return nil, nil
	}
	// Check up to the last 3 bytes for an incomplete UTF-8 start byte.
	for back := 1; back <= 3 && back <= n; back++ {
		idx := n - back
		c := b[idx]
		if c < 0x80 {
			// ASCII byte terminates any prior sequence.
			return b, nil
		}
		if c&0xC0 == 0xC0 {
			// Start of multibyte sequence; check if enough bytes remain.
			var need int
			switch {
			case c&0xE0 == 0xC0:
				need = 2
			case c&0xF0 == 0xE0:
				need = 3
			case c&0xF8 == 0xF0:
				need = 4
			default:
				return b, nil
			}
			if back < need && !utf8.FullRune(b[idx:]) {
				return b[:idx], b[idx:]
			}
			return b, nil
		}
	}
	return b, nil
}

type terminalManager struct {
	parentCtx   context.Context
	desktopHost *host.Desktop
	configDir   string
	opts        terminalManagerOptions

	mu       sync.Mutex
	closed   bool
	sessions map[string]*terminalSession
}

func newTerminalManager(ctx context.Context, desktopHost *host.Desktop) *terminalManager {
	return newTerminalManagerWithOptions(ctx, desktopHost, terminalManagerOptions{})
}

func newTerminalManagerWithOptions(ctx context.Context, desktopHost *host.Desktop, opts terminalManagerOptions) *terminalManager {
	dir := opts.configDir
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "Linzhuo")
		}
	}
	if opts.dialFn == nil {
		opts.dialFn = terminal.DialStream
	}
	if opts.clientCert == nil {
		opts.clientCert = host.ClientCertificate
	}
	return &terminalManager{
		parentCtx:   ctx,
		desktopHost: desktopHost,
		configDir:   dir,
		opts:        opts,
		sessions:    make(map[string]*terminalSession),
	}
}

func (m *terminalManager) loadOwnerInvitesFromDisk() map[[32]byte]pairing.Invite {
	if m.configDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(m.configDir, ownerInvitesFileName))
	if err != nil {
		return nil
	}
	var links []string
	if json.Unmarshal(raw, &links) != nil {
		return nil
	}
	out := make(map[[32]byte]pairing.Invite, len(links))
	for _, item := range links {
		inv, err := pairing.Parse(item)
		if err != nil || strings.TrimSpace(inv.Token) == "" {
			continue
		}
		if _, exists := out[inv.Fingerprint]; !exists {
			out[inv.Fingerprint] = inv
		}
	}
	return out
}

func (m *terminalManager) resolvePeerInvite(deviceID string) (pairing.Invite, string, bool) {
	id := strings.ToLower(strings.TrimSpace(deviceID))
	if len(id) < 8 || len(id) > 64 {
		return pairing.Invite{}, "", false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return pairing.Invite{}, "", false
		}
	}

	peerName := ""
	if m.opts.listPeers != nil {
		for _, p := range m.opts.listPeers() {
			if strings.EqualFold(p.ID, id) || strings.EqualFold(p.FullID, id) || strings.HasPrefix(strings.ToLower(p.FullID), id) {
				peerName = strings.TrimSpace(p.Name)
				break
			}
		}
	} else if m.desktopHost != nil {
		for _, p := range m.desktopHost.ToolEligiblePeers() {
			if strings.EqualFold(p.ID, id) || strings.EqualFold(p.FullID, id) || strings.HasPrefix(strings.ToLower(p.FullID), id) {
				peerName = strings.TrimSpace(p.Name)
				break
			}
		}
	}

	if m.opts.resolveInvite != nil {
		inv, ok := m.opts.resolveInvite(id)
		if ok && peerName == "" {
			peerName = inv.Authority()
		}
		return inv, peerName, ok
	}

	if m.desktopHost != nil {
		if inv, ok := m.desktopHost.ToolInviteForPeer(id, ""); ok {
			if peerName == "" {
				peerName = inv.Authority()
			}
			return inv, peerName, true
		}
	}

	invites := m.loadOwnerInvitesFromDisk()
	var matched pairing.Invite
	count := 0
	for fp, inv := range invites {
		fpHex := hex.EncodeToString(fp[:])
		if fpHex == id {
			if peerName == "" {
				peerName = inv.Authority()
			}
			return inv, peerName, true
		}
		if strings.HasPrefix(fpHex, id) {
			matched = inv
			count++
		}
	}
	if count == 1 {
		if peerName == "" {
			peerName = matched.Authority()
		}
		return matched, peerName, true
	}
	return pairing.Invite{}, "", false
}

func (m *terminalManager) handleOpen(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		DeviceID string `json:"deviceId"`
		Cols     int    `json:"cols"`
		Rows     int    `json:"rows"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.DeviceID) == "" {
		signaling.Error(w, http.StatusBadRequest, "请选择有效的已配对设备")
		return
	}

	inv, peerName, ok := m.resolvePeerInvite(req.DeviceID)
	if !ok {
		signaling.Error(w, http.StatusForbidden, "未找到该设备，请确认对方在线或先用配对链接连接一次")
		return
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		signaling.Error(w, http.StatusServiceUnavailable, "远程终端服务已关闭")
		return
	}
	if len(m.sessions) >= maxViewerTerminalSessions {
		m.mu.Unlock()
		signaling.Error(w, http.StatusTooManyRequests, "当前打开的远程终端数量已达上限，请先关闭其他终端")
		return
	}
	m.mu.Unlock()

	cols, rows := terminal.ClampSize(req.Cols, req.Rows)
	sessionID := "term-" + rand.Text()
	sess := &terminalSession{
		id:         sessionID,
		deviceID:   strings.ToLower(strings.TrimSpace(req.DeviceID)),
		deviceName: peerName,
	}

	client, err := m.opts.dialFn(m.parentCtx, inv, terminal.ClientOptions{
		Cols:                 cols,
		Rows:                 rows,
		GetClientCertificate: m.opts.clientCert,
		OnStdout: func(chunk []byte) {
			sess.pushStdout(chunk)
		},
		OnExit: func(code int, errMsg string) {
			sess.pushExit(code, errMsg)
		},
	})
	if err != nil {
		var dialErr *terminal.DialError
		if errors.As(err, &dialErr) {
			code := ""
			if dialErr.Status == http.StatusForbidden && strings.Contains(dialErr.Message, "允许远程终端") {
				code = "terminal_disabled"
			}
			signaling.JSON(w, dialErr.Status, struct {
				Error string `json:"error"`
				Code  string `json:"code,omitempty"`
			}{
				Error: dialErr.Message,
				Code:  code,
			})
			return
		}
		signaling.Error(w, http.StatusBadGateway, err.Error())
		return
	}

	sess.client = client

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		sess.close()
		signaling.Error(w, http.StatusServiceUnavailable, "远程终端服务已关闭")
		return
	}
	m.sessions[sessionID] = sess
	m.mu.Unlock()

	log.Printf("[terminal] 已打开远程终端会话 %s -> %s (%dx%d)", sessionID, peerName, cols, rows)
	signaling.JSON(w, http.StatusOK, struct {
		SessionID  string `json:"sessionId"`
		DeviceID   string `json:"deviceId"`
		DeviceName string `json:"deviceName"`
		Cols       uint16 `json:"cols"`
		Rows       uint16 `json:"rows"`
	}{
		SessionID:  sessionID,
		DeviceID:   sess.deviceID,
		DeviceName: sess.deviceName,
		Cols:       cols,
		Rows:       rows,
	})
}

func (m *terminalManager) lookup(id string) *terminalSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[strings.TrimSpace(id)]
}

func (m *terminalManager) removeAndClose(id string) {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if sess != nil {
		sess.close()
	}
}

func (m *terminalManager) handleEvents(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	sess := m.lookup(id)
	if sess == nil {
		signaling.Error(w, http.StatusNotFound, "远程终端会话不存在或已关闭")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		signaling.Error(w, http.StatusInternalServerError, "SSE 不受支持")
		return
	}

	// Clear server WriteTimeout so this SSE terminal stream remains open indefinitely.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	backlog, ch, attached := sess.attachSubscriber()
	if !attached {
		return
	}
	defer func() {
		sess.detachSubscriber(ch)
		m.removeAndClose(id)
	}()

	writeEvent := func(ev terminalSSEEvent) bool {
		payload, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	for _, ev := range backlog {
		if !writeEvent(ev) {
			return
		}
		if ev.Type == "exit" {
			return
		}
	}

	// Flush initial comment so the browser receives response headers immediately
	// even if the remote shell has not produced output yet.
	if _, err := io.WriteString(w, ": ready\n\n"); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-m.parentCtx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if !writeEvent(ev) {
				return
			}
			if ev.Type == "exit" {
				return
			}
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (m *terminalManager) handleInput(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var req struct {
		ID   string `json:"id"`
		Data string `json:"data"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		signaling.Error(w, http.StatusBadRequest, "终端输入参数无效")
		return
	}
	sess := m.lookup(req.ID)
	if sess == nil || sess.client == nil {
		signaling.Error(w, http.StatusNotFound, "远程终端会话不存在或已关闭")
		return
	}
	if err := sess.client.SendInput([]byte(req.Data)); err != nil {
		signaling.Error(w, http.StatusConflict, "发送终端输入失败："+err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: true})
}

func (m *terminalManager) handleResize(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<10)
	var req struct {
		ID   string `json:"id"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		signaling.Error(w, http.StatusBadRequest, "终端尺寸参数无效")
		return
	}
	sess := m.lookup(req.ID)
	if sess == nil || sess.client == nil {
		signaling.Error(w, http.StatusNotFound, "远程终端会话不存在或已关闭")
		return
	}
	cols, rows := terminal.ClampSize(req.Cols, req.Rows)
	if err := sess.client.Resize(cols, rows); err != nil {
		signaling.Error(w, http.StatusConflict, "调整终端尺寸失败："+err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		OK   bool   `json:"ok"`
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}{OK: true, Cols: cols, Rows: rows})
}

func (m *terminalManager) handleClose(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<10)
	var req struct {
		ID string `json:"id"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		signaling.Error(w, http.StatusBadRequest, "终端会话编号无效")
		return
	}
	m.removeAndClose(req.ID)
	signaling.JSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: true})
}

func (m *terminalManager) activeCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *terminalManager) closeAllSessions() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	sessions := make([]*terminalSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.sessions = make(map[string]*terminalSession)
	m.mu.Unlock()

	for _, s := range sessions {
		s.close()
	}
	return len(sessions)
}

// Close terminates all open remote terminal sessions cleanly on desktop exit.
func (m *terminalManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	sessions := make([]*terminalSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.sessions = make(map[string]*terminalSession)
	m.mu.Unlock()

	for _, s := range sessions {
		s.close()
	}
}
