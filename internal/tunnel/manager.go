package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"lanremote/internal/pairing"
)

const (
	// ConfigFileName stores persisted forwarding rules in the Linzhuo config dir.
	ConfigFileName = "tunnels.json"

	// MaxRules bounds the total number of saved port forwarding rules.
	MaxRules = 64
)

// Rule defines one persisted loopback-to-remote TCP port forward.
// Contains zero secrets, tokens, or pairing links.
type Rule struct {
	ID         string `json:"id"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Label      string `json:"label"`
	LocalPort  uint16 `json:"localPort"`
	RemotePort uint16 `json:"remotePort"`
	Enabled    bool   `json:"enabled"`
}

// RuleStatus adds live listener state and traffic counters to Rule.
type RuleStatus struct {
	Rule
	Listening   bool   `json:"listening"`
	ActiveConns int64  `json:"activeConns"`
	BytesIn     int64  `json:"bytesIn"`
	BytesOut    int64  `json:"bytesOut"`
	LastError   string `json:"lastError,omitempty"`
}

// CreateRequest describes user input to add a new tunnel rule.
type CreateRequest struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Label      string `json:"label"`
	LocalPort  int    `json:"localPort"`
	RemotePort int    `json:"remotePort"`
	Enabled    *bool  `json:"enabled,omitempty"`
}

// ManagerOptions configures a local tunnel Manager.
type ManagerOptions struct {
	ConfigDir            string
	ResolveInvite        func(deviceID string) (pairing.Invite, bool)
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	DialFn               func(ctx context.Context, inv pairing.Invite, remotePort uint16) (net.Conn, error)
	Logger               *log.Logger
}

type ruleEntry struct {
	rule Rule

	mu          sync.Mutex
	listener    *net.TCPListener
	cancel      context.CancelFunc
	done        chan struct{}
	listening   bool
	lastError   string
	conns       map[net.Conn]struct{}
	activeConns atomic.Int64
	bytesIn     atomic.Int64
	bytesOut    atomic.Int64
}

// Manager owns persisted TCP port forwarding rules and their local 127.0.0.1 listeners.
type Manager struct {
	parentCtx context.Context
	opts      ManagerOptions

	mu     sync.Mutex
	closed bool
	rules  map[string]*ruleEntry
}

// NewManager creates a Manager and loads any persisted rules from tunnels.json.
// Call StartEnabled() after creation to bind listeners for enabled rules.
func NewManager(ctx context.Context, opts ManagerOptions) *Manager {
	if opts.DialFn == nil {
		clientCert := opts.GetClientCertificate
		opts.DialFn = func(dctx context.Context, inv pairing.Invite, remotePort uint16) (net.Conn, error) {
			return DialTunnelWithOptions(dctx, inv, remotePort, DialOptions{GetClientCertificate: clientCert})
		}
	}
	if opts.ConfigDir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			opts.ConfigDir = filepath.Join(base, "Linzhuo")
		}
	}
	m := &Manager{
		parentCtx: ctx,
		opts:      opts,
		rules:     make(map[string]*ruleEntry),
	}
	m.loadFromDisk()
	return m
}

func (m *Manager) configPath() string {
	if m.opts.ConfigDir == "" {
		return ""
	}
	return filepath.Join(m.opts.ConfigDir, ConfigFileName)
}

func sanitizeDeviceID(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if len(clean) < 8 || len(clean) > 64 {
		return ""
	}
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return clean
}

func sanitizeText(raw string, maxRunes int) string {
	clean := strings.TrimSpace(raw)
	runes := []rune(clean)
	if len(runes) > maxRunes {
		clean = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return clean
}

func newRuleID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "tun-" + hex.EncodeToString(b[:])
}

func (m *Manager) loadFromDisk() {
	path := m.configPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []Rule
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	usedLocal := make(map[uint16]bool, len(list))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range list {
		if len(m.rules) >= MaxRules {
			break
		}
		devID := sanitizeDeviceID(r.DeviceID)
		if devID == "" || r.LocalPort < 1024 || r.RemotePort == 0 ||
			IsBlockedTargetPort(r.LocalPort, nil) || IsBlockedTargetPort(r.RemotePort, nil) ||
			usedLocal[r.LocalPort] {
			continue
		}
		id := strings.TrimSpace(r.ID)
		if id == "" || len(id) > 64 {
			id = newRuleID()
		}
		if _, exists := m.rules[id]; exists {
			continue
		}
		usedLocal[r.LocalPort] = true
		r.ID = id
		r.DeviceID = devID
		r.DeviceName = sanitizeText(r.DeviceName, 64)
		r.Label = sanitizeText(r.Label, 64)
		if r.Label == "" {
			r.Label = fmt.Sprintf("端口 %d", r.RemotePort)
		}
		m.rules[id] = &ruleEntry{
			rule:  r,
			conns: make(map[net.Conn]struct{}),
		}
	}
}

func (m *Manager) saveLocked() error {
	path := m.configPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	list := make([]Rule, 0, len(m.rules))
	for _, e := range m.rules {
		list = append(list, e.rule)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].LocalPort != list[j].LocalPort {
			return list[i].LocalPort < list[j].LocalPort
		}
		return list[i].ID < list[j].ID
	})
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".tunnels-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(path)
		if retryErr := os.Rename(tmpName, path); retryErr != nil {
			return retryErr
		}
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

// StartEnabled binds local loopback listeners for all enabled rules loaded from disk.
func (m *Manager) StartEnabled() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	entries := make([]*ruleEntry, 0, len(m.rules))
	for _, e := range m.rules {
		if e.rule.Enabled {
			entries = append(entries, e)
		}
	}
	m.mu.Unlock()

	for _, e := range entries {
		if err := m.startEntry(e); err != nil {
			e.setError(err.Error())
			if m.opts.Logger != nil {
				m.opts.Logger.Printf("[tunnel] 自动启动规则 %s (127.0.0.1:%d -> %d) 失败: %v", e.rule.ID, e.rule.LocalPort, e.rule.RemotePort, err)
			}
		}
	}
}

// Create validates, optionally starts, and persists a new port forwarding rule.
func (m *Manager) Create(req CreateRequest) (RuleStatus, error) {
	devID := sanitizeDeviceID(req.DeviceID)
	if devID == "" {
		return RuleStatus{}, errors.New("请选择有效的目标设备")
	}
	if req.LocalPort < 1024 || req.LocalPort > 65535 {
		return RuleStatus{}, errors.New("本机端口必须在 1024 到 65535 之间")
	}
	if req.RemotePort < 1 || req.RemotePort > 65535 {
		return RuleStatus{}, errors.New("远端端口必须在 1 到 65535 之间")
	}
	localPort := uint16(req.LocalPort)
	remotePort := uint16(req.RemotePort)
	if IsBlockedTargetPort(localPort, nil) {
		return RuleStatus{}, fmt.Errorf("本机端口 %d 为邻桌保留端口，请换用其他端口", localPort)
	}
	if IsBlockedTargetPort(remotePort, nil) {
		return RuleStatus{}, fmt.Errorf("出于安全限制，禁止转发远端敏感端口 %d", remotePort)
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	label := sanitizeText(req.Label, 64)
	if label == "" {
		label = fmt.Sprintf("端口 %d", remotePort)
	}
	deviceName := sanitizeText(req.DeviceName, 64)
	if deviceName == "" {
		deviceName = devID
		if len(deviceName) > 12 {
			deviceName = deviceName[:12]
		}
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return RuleStatus{}, errors.New("端口转发服务已关闭")
	}
	if len(m.rules) >= MaxRules {
		m.mu.Unlock()
		return RuleStatus{}, fmt.Errorf("最多可保存 %d 条端口转发规则", MaxRules)
	}
	for _, existing := range m.rules {
		if existing.rule.LocalPort == localPort {
			m.mu.Unlock()
			return RuleStatus{}, fmt.Errorf("本机端口 %d 已被其他转发规则占用", localPort)
		}
	}

	entry := &ruleEntry{
		rule: Rule{
			ID:         newRuleID(),
			DeviceID:   devID,
			DeviceName: deviceName,
			Label:      label,
			LocalPort:  localPort,
			RemotePort: remotePort,
			Enabled:    enabled,
		},
		conns: make(map[net.Conn]struct{}),
	}
	m.rules[entry.rule.ID] = entry
	m.mu.Unlock()

	if enabled {
		if err := m.startEntry(entry); err != nil {
			m.mu.Lock()
			delete(m.rules, entry.rule.ID)
			m.mu.Unlock()
			return RuleStatus{}, err
		}
	}

	m.mu.Lock()
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		m.stopEntry(entry)
		m.mu.Lock()
		delete(m.rules, entry.rule.ID)
		m.mu.Unlock()
		return RuleStatus{}, fmt.Errorf("保存端口转发配置失败：%w", saveErr)
	}

	return entry.snapshot(), nil
}

// Toggle starts or stops the loopback listener for an existing rule and saves tunnels.json.
func (m *Manager) Toggle(id string, enabled bool) (RuleStatus, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RuleStatus{}, errors.New("规则编号无效")
	}

	m.mu.Lock()
	entry, ok := m.rules[id]
	if !ok {
		m.mu.Unlock()
		return RuleStatus{}, errors.New("未找到该端口转发规则")
	}
	if m.closed {
		m.mu.Unlock()
		return RuleStatus{}, errors.New("端口转发服务已关闭")
	}
	m.mu.Unlock()

	if enabled {
		if err := m.startEntry(entry); err != nil {
			entry.setError(err.Error())
			return entry.snapshot(), err
		}
	} else {
		m.stopEntry(entry)
		entry.setError("")
	}

	m.mu.Lock()
	entry.rule.Enabled = enabled
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return entry.snapshot(), fmt.Errorf("保存端口转发配置失败：%w", saveErr)
	}
	return entry.snapshot(), nil
}

// Delete stops and removes a rule permanently from tunnels.json.
func (m *Manager) Delete(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("规则编号无效")
	}

	m.mu.Lock()
	entry, ok := m.rules[id]
	if !ok {
		m.mu.Unlock()
		return errors.New("未找到该端口转发规则")
	}
	delete(m.rules, id)
	saveErr := m.saveLocked()
	m.mu.Unlock()

	m.stopEntry(entry)
	return saveErr
}

// List returns all rules sorted deterministically by LocalPort with live stats.
func (m *Manager) List() []RuleStatus {
	m.mu.Lock()
	entries := make([]*ruleEntry, 0, len(m.rules))
	for _, e := range m.rules {
		entries = append(entries, e)
	}
	m.mu.Unlock()

	out := make([]RuleStatus, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LocalPort != out[j].LocalPort {
			return out[i].LocalPort < out[j].LocalPort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// StopAllForLockdown immediately stops all active listeners and proxy
// connections and marks enabled rules disabled without permanently closing the
// manager, returning the number of active tunnels/connections terminated.
func (m *Manager) StopAllForLockdown() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return 0
	}
	entries := make([]*ruleEntry, 0, len(m.rules))
	for _, e := range m.rules {
		entries = append(entries, e)
	}
	m.mu.Unlock()

	stopped := 0
	changed := false
	for _, e := range entries {
		e.mu.Lock()
		wasListening := e.listening
		wasEnabled := e.rule.Enabled
		e.mu.Unlock()
		activeConns := int(e.activeConns.Load())
		if wasListening || activeConns > 0 {
			if activeConns > 0 {
				stopped += activeConns
			} else {
				stopped++
			}
			m.stopEntry(e)
		}
		if wasEnabled {
			e.mu.Lock()
			e.rule.Enabled = false
			e.lastError = ""
			e.mu.Unlock()
			changed = true
		}
	}
	if changed {
		m.mu.Lock()
		_ = m.saveLocked()
		m.mu.Unlock()
	}
	return stopped
}

// Close deterministically stops all local listeners and active proxy connections.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	entries := make([]*ruleEntry, 0, len(m.rules))
	for _, e := range m.rules {
		entries = append(entries, e)
	}
	m.mu.Unlock()

	for _, e := range entries {
		m.stopEntry(e)
	}
}

func (e *ruleEntry) setError(msg string) {
	e.mu.Lock()
	e.lastError = msg
	e.mu.Unlock()
}

func (e *ruleEntry) snapshot() RuleStatus {
	e.mu.Lock()
	rule := e.rule
	listening := e.listening
	lastErr := e.lastError
	e.mu.Unlock()
	return RuleStatus{
		Rule:        rule,
		Listening:   listening,
		ActiveConns: e.activeConns.Load(),
		BytesIn:     e.bytesIn.Load(),
		BytesOut:    e.bytesOut.Load(),
		LastError:   lastErr,
	}
}

func (m *Manager) startEntry(e *ruleEntry) error {
	e.mu.Lock()
	if e.listening {
		e.mu.Unlock()
		return nil
	}
	localPort := e.rule.LocalPort
	e.mu.Unlock()

	// Bind strictly to IPv4 loopback so forwarded remote services are never exposed to the LAN.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{
		IP:   net.IPv4(127, 0, 0, 1),
		Port: int(localPort),
	})
	if err != nil {
		return fmt.Errorf("无法监听本机 127.0.0.1:%d（端口可能已被占用）：%w", localPort, err)
	}

	ctx, cancel := context.WithCancel(m.parentCtx)
	done := make(chan struct{})

	e.mu.Lock()
	if e.listening {
		e.mu.Unlock()
		cancel()
		_ = ln.Close()
		return nil
	}
	e.listener = ln
	e.cancel = cancel
	e.done = done
	e.listening = true
	e.lastError = ""
	e.mu.Unlock()

	go m.acceptLoop(ctx, e, ln, done)
	return nil
}

func (m *Manager) stopEntry(e *ruleEntry) {
	e.mu.Lock()
	ln := e.listener
	cancel := e.cancel
	done := e.done
	e.listener = nil
	e.cancel = nil
	e.done = nil
	e.listening = false
	conns := make([]net.Conn, 0, len(e.conns))
	for c := range e.conns {
		conns = append(conns, c)
	}
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	if done != nil {
		<-done
	}
}

func (m *Manager) acceptLoop(ctx context.Context, e *ruleEntry, ln *net.TCPListener, done chan struct{}) {
	defer close(done)
	defer ln.Close()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = ln.Close()
	})
	defer stopCancel()

	var wg sync.WaitGroup
	for {
		localConn, err := ln.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			continue
		}
		_ = localConn.SetNoDelay(true)
		wg.Add(1)
		go func(c *net.TCPConn) {
			defer wg.Done()
			m.handleLocalConn(ctx, e, c)
		}(localConn)
	}
	wg.Wait()
}

func (m *Manager) handleLocalConn(ctx context.Context, e *ruleEntry, localConn *net.TCPConn) {
	e.mu.Lock()
	e.conns[localConn] = struct{}{}
	devID := e.rule.DeviceID
	remotePort := e.rule.RemotePort
	e.mu.Unlock()

	e.activeConns.Add(1)
	defer func() {
		e.activeConns.Add(-1)
		e.mu.Lock()
		delete(e.conns, localConn)
		e.mu.Unlock()
		_ = localConn.Close()
	}()

	if m.opts.ResolveInvite == nil {
		e.setError("无法解析目标设备配对信息")
		return
	}
	inv, ok := m.opts.ResolveInvite(devID)
	if !ok {
		e.setError("未找到该设备的连接信息，请确认设备在线或先用配对链接连接一次")
		return
	}

	remoteConn, err := m.opts.DialFn(ctx, inv, remotePort)
	if err != nil {
		e.setError(err.Error())
		if m.opts.Logger != nil {
			m.opts.Logger.Printf("[tunnel] 127.0.0.1:%d -> %s:%d 连接失败: %v", e.rule.LocalPort, devID, remotePort, err)
		}
		return
	}

	e.setError("")
	ProxyBidirectional(
		ctx,
		localConn,
		localConn,
		remoteConn,
		func(n int64) { e.bytesOut.Add(n) },
		func(n int64) { e.bytesIn.Add(n) },
	)
}
