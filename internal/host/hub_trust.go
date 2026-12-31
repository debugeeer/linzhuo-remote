package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const (
	hubTrustFileName        = "mcp-hub.json"
	hubSetupPromptFileName  = "hub-setup-prompt.json"
	minHubTrustTokenHexLen  = 32
	maxHubTrustTokenHexLen  = 256
	maxHubTrustRequestBytes = 8 << 10
)

// HubTrustPayload is pushed over an owner-authenticated TLS 1.3 LAN channel
// or active encrypted WebRTC control channel to save or revoke a Hub credential
// (<UserConfigDir>/Linzhuo/mcp-hub.json).
type HubTrustPayload struct {
	Address     string `json:"address,omitempty"`     // e.g. "192.168.1.5:48739"
	Fingerprint string `json:"fingerprint,omitempty"` // 64 lowercase hex
	Token       string `json:"token,omitempty"`       // 64 lowercase hex (>= 32 hex chars)
	Name        string `json:"name,omitempty"`        // Hub device name e.g. "Host"
	Revoke      bool   `json:"revoke,omitempty"`
	PromptSetup bool   `json:"promptSetup,omitempty"` // pop up AI client setup wizard on target PC
}

// HubSetupPrompt is a non-secret signal written next to mcp-hub.json so the
// target PC's desktop UI immediately shows the AI client setup confirmation dialog.
type HubSetupPrompt struct {
	ID        string `json:"id"`
	HubName   string `json:"hubName"`
	HubID     string `json:"hubId"`
	CreatedAt string `json:"createdAt"`
}

// HubTrustEvent notifies the local process (desktop app or LinzhuoService)
// whenever Hub trust credentials are written or revoked.
type HubTrustEvent struct {
	Revoked     bool
	PromptSetup bool
	HubName     string
	HubID       string
}

var (
	hubTrustCallbackMu sync.RWMutex
	hubTrustCallback   func(HubTrustEvent)
)

// SetHubTrustCallback registers a callback invoked after Hub credentials are
// saved or revoked on this device. Pass nil to clear.
func SetHubTrustCallback(fn func(HubTrustEvent)) {
	hubTrustCallbackMu.Lock()
	hubTrustCallback = fn
	hubTrustCallbackMu.Unlock()
}

func notifyHubTrustEvent(ev HubTrustEvent) {
	hubTrustCallbackMu.RLock()
	fn := hubTrustCallback
	hubTrustCallbackMu.RUnlock()
	if fn != nil {
		go fn(ev)
	}
}

// ActiveHubTrustConfigPaths returns the ordered candidate mcp-hub.json paths
// for the current execution mode (e.g. console user Roaming AppData first,
// then ProgramData fallback when running under Windows LinzhuoService).
func ActiveHubTrustConfigPaths(serviceMode bool) []string {
	writePath, cleanupPaths, err := hubTrustPathsFunc(serviceMode)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(cleanupPaths)+1)
	seen := make(map[string]bool)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := strings.ToLower(p)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, p)
	}
	add(writePath)
	for _, p := range cleanupPaths {
		add(p)
	}
	return out
}

func setupPromptPathForTrustFile(trustPath string) string {
	trustPath = strings.TrimSpace(trustPath)
	if trustPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(trustPath), hubSetupPromptFileName)
}

func writeHubSetupPromptFile(path string, prompt HubSetupPrompt) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(prompt, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".hub-setup-prompt-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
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
	_ = os.Chmod(tmpPath, 0o600)
	if err := renamePreferenceFile(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	_ = os.Chmod(path, 0o600)
	return nil
}

func newHubSetupPromptID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// ReadHubSetupPrompt reads any pending non-secret setup confirmation prompt
// from configDir (or active ProgramData fallback when absent).
func ReadHubSetupPrompt(configDir string) (*HubSetupPrompt, bool) {
	paths := make([]string, 0, 2)
	if dir := strings.TrimSpace(configDir); dir != "" {
		paths = append(paths, filepath.Join(dir, hubSetupPromptFileName))
	}
	for _, tp := range ActiveHubTrustConfigPaths(false) {
		sp := setupPromptPathForTrustFile(tp)
		if sp != "" {
			paths = append(paths, sp)
		}
	}
	seen := make(map[string]bool)
	for _, p := range paths {
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var prompt HubSetupPrompt
		if json.Unmarshal(raw, &prompt) != nil || strings.TrimSpace(prompt.ID) == "" {
			continue
		}
		return &prompt, true
	}
	return nil, false
}

// DismissHubSetupPrompt removes any pending setup confirmation prompt file so
// the confirmation modal is not shown again until the next explicit authorization.
func DismissHubSetupPrompt(configDir string) {
	if dir := strings.TrimSpace(configDir); dir != "" {
		_ = os.Remove(filepath.Join(dir, hubSetupPromptFileName))
	}
	for _, tp := range ActiveHubTrustConfigPaths(false) {
		if sp := setupPromptPathForTrustFile(tp); sp != "" {
			_ = os.Remove(sp)
		}
	}
}

// HubSyncPeerInfo describes a LAN/paired peer eligible for encrypted
// Hub credential synchronization or local desktop tools. Never contains pairing secrets or tokens.
type HubSyncPeerInfo struct {
	ID             string
	FullID         string
	Name           string
	OS             string
	Address        string
	Online         bool
	HasOwnerInvite bool
	TrustedLAN     bool
}

type savedHubTrustFile struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
	Name        string `json:"name,omitempty"`
}

// hubTrustPathsFunc resolves where POST /hub-trust writes and revokes mcp-hub.json.
// Overridden only by unit tests so tests never modify real user/system config dirs.
var hubTrustPathsFunc = platformHubTrustPaths

func sanitizeHubDisplayName(raw string) string {
	cleaned := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, raw))
	if utf8.RuneCountInString(cleaned) > 64 {
		runes := []rune(cleaned)
		cleaned = strings.TrimSpace(string(runes[:64]))
	}
	return cleaned
}

func validateHubTrustPayload(p HubTrustPayload) (savedHubTrustFile, error) {
	addrRaw := strings.TrimSpace(p.Address)
	ap, err := netip.ParseAddrPort(addrRaw)
	if err != nil || ap.Port() == 0 {
		return savedHubTrustFile{}, errors.New("Hub 地址格式无效，需为有效内网 IP:端口")
	}
	ip := ap.Addr().Unmap()
	if !pairing.IsLocal(ip) || (ip.Is6() && ip.IsLinkLocalUnicast() && ip.Zone() == "") {
		return savedHubTrustFile{}, errors.New("Hub 地址仅允许局域网、组网或本机私有地址")
	}
	canonicalAddr := netip.AddrPortFrom(ip, ap.Port()).String()

	fp := strings.ToLower(strings.TrimSpace(p.Fingerprint))
	if len(fp) != sha256.Size*2 {
		return savedHubTrustFile{}, errors.New("Hub 证书指纹必须是 64 位十六进制 SHA-256")
	}
	if decoded, err := hex.DecodeString(fp); err != nil || len(decoded) != sha256.Size {
		return savedHubTrustFile{}, errors.New("Hub 证书指纹格式无效")
	}

	tok := strings.TrimSpace(p.Token)
	if len(tok) < minHubTrustTokenHexLen || len(tok) > maxHubTrustTokenHexLen {
		return savedHubTrustFile{}, errors.New("Hub 凭据长度无效")
	}
	for _, ch := range tok {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return savedHubTrustFile{}, errors.New("Hub 凭据格式无效")
		}
	}

	return savedHubTrustFile{
		Address:     canonicalAddr,
		Fingerprint: fp,
		Token:       strings.ToLower(tok),
		Name:        sanitizeHubDisplayName(p.Name),
	}, nil
}

func writeHubTrustFile(path string, cfg savedHubTrustFile) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("无法定位本机 AI 枢纽配置路径")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".mcp-hub-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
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
	_ = os.Chmod(tmpPath, 0o600)
	if err := renamePreferenceFile(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	_ = os.Chmod(path, 0o600)
	return nil
}

func applyHubTrustPayload(serviceMode bool, payload HubTrustPayload, source string, logger *log.Logger) (revoked bool, fpPrefix string, status int, err error) {
	writePath, cleanupPaths, pathErr := hubTrustPathsFunc(serviceMode)
	if pathErr != nil {
		if logger != nil {
			logger.Printf("[host] /hub-trust 无法定位配置目录 (%s): %v", source, pathErr)
		}
		return false, "", http.StatusInternalServerError, errors.New("无法定位本机 AI 枢纽配置目录")
	}

	if payload.Revoke {
		for _, p := range cleanupPaths {
			if strings.TrimSpace(p) == "" {
				continue
			}
			if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				if logger != nil {
					logger.Printf("[host] /hub-trust 删除凭据失败 (%s): %v", source, rmErr)
				}
				return false, "", http.StatusInternalServerError, errors.New("撤销本机 AI 枢纽凭据失败")
			}
			if sp := setupPromptPathForTrustFile(p); sp != "" {
				_ = os.Remove(sp)
			}
		}
		if logger != nil {
			logger.Printf("[host] 机主 %s 已撤销本机 AI 枢纽凭据", source)
		}
		notifyHubTrustEvent(HubTrustEvent{Revoked: true})
		return true, "", http.StatusOK, nil
	}

	cfg, valErr := validateHubTrustPayload(payload)
	if valErr != nil {
		return false, "", http.StatusBadRequest, valErr
	}
	if writeErr := writeHubTrustFile(writePath, cfg); writeErr != nil {
		if logger != nil {
			logger.Printf("[host] /hub-trust 写入凭据失败 (%s): %v", source, writeErr)
		}
		return false, "", http.StatusInternalServerError, errors.New("写入本机 AI 枢纽凭据失败")
	}
	// Remove any stale fallback file at secondary locations so a single canonical credential exists.
	for _, p := range cleanupPaths {
		if p != "" && p != writePath {
			_ = os.Remove(p)
			if sp := setupPromptPathForTrustFile(p); sp != "" {
				_ = os.Remove(sp)
			}
		}
	}
	if payload.PromptSetup {
		prompt := HubSetupPrompt{
			ID:        newHubSetupPromptID(),
			HubName:   cfg.Name,
			HubID:     cfg.Fingerprint[:12],
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		if sp := setupPromptPathForTrustFile(writePath); sp != "" {
			if err := writeHubSetupPromptFile(sp, prompt); err != nil && logger != nil {
				logger.Printf("[host] 写入 AI 接入弹窗信号失败: %v", err)
			}
		}
	}
	if logger != nil {
		logger.Printf("[host] 机主 %s 已同步 AI 枢纽凭据 (hub=%q addr=%s fp=%s prompt=%t)", source, cfg.Name, cfg.Address, cfg.Fingerprint[:12], payload.PromptSetup)
	}
	notifyHubTrustEvent(HubTrustEvent{
		Revoked:     false,
		PromptSetup: payload.PromptSetup,
		HubName:     cfg.Name,
		HubID:       cfg.Fingerprint[:12],
	})
	return false, cfg.Fingerprint[:12], http.StatusOK, nil
}

func (h *host) handleHubTrust(w http.ResponseWriter, r *http.Request) {
	source, ok := h.ownerRequest(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxHubTrustRequestBytes)
	var payload HubTrustPayload
	if err := signaling.ReadJSON(w, r, &payload); err != nil {
		signaling.Error(w, http.StatusBadRequest, "AI 枢纽凭据参数无效")
		return
	}

	revoked, fpPrefix, status, err := applyHubTrustPayload(h.options.serviceMode, payload, source.String(), h.logger)
	if err != nil {
		signaling.Error(w, status, err.Error())
		return
	}
	if revoked {
		signaling.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"revoked": true,
		})
		return
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"revoked":     false,
		"fingerprint": fpPrefix,
	})
}

type hubTrustControlMessage struct {
	Type        string `json:"type"`
	ID          string `json:"id"`
	Address     string `json:"address,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Token       string `json:"token,omitempty"`
	Name        string `json:"name,omitempty"`
	Revoke      bool   `json:"revoke,omitempty"`
	PromptSetup bool   `json:"promptSetup,omitempty"`
}

type hubTrustControlResult struct {
	Type        string `json:"type"`
	ID          string `json:"id,omitempty"`
	OK          bool   `json:"ok"`
	Revoked     bool   `json:"revoked,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Error       string `json:"error,omitempty"`
}

func (s *session) handleHubTrust(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	if msgType != "hub-trust" {
		return false
	}
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	sendResult := func(res hubTrustControlResult) {
		res.Type = "hub-trust-result"
		if raw, err := json.Marshal(res); err == nil {
			_ = channel.SendText(string(raw))
		}
	}
	if len(data) > maxHubTrustRequestBytes {
		sendResult(hubTrustControlResult{OK: false, Error: "AI 枢纽凭据请求过大"})
		return true
	}
	var req hubTrustControlMessage
	if err := json.Unmarshal(data, &req); err != nil {
		sendResult(hubTrustControlResult{OK: false, Error: "AI 枢纽凭据参数无效"})
		return true
	}
	if s.host == nil || s.host.options.restrictedHost {
		sendResult(hubTrustControlResult{ID: req.ID, OK: false, Error: "当前设备模式不支持写入 AI 枢纽凭据"})
		return true
	}
	if s.curtainPending() {
		sendResult(hubTrustControlResult{ID: req.ID, OK: false, Error: "请先完成当前桌面连接后再授权 AI 枢纽"})
		return true
	}
	payload := HubTrustPayload{
		Address:     req.Address,
		Fingerprint: req.Fingerprint,
		Token:       req.Token,
		Name:        req.Name,
		Revoke:      req.Revoke,
		PromptSetup: req.PromptSetup,
	}
	source := "控制通道"
	if s.source.IsValid() {
		source = s.source.String() + " (控制通道)"
	}
	revoked, fpPrefix, _, err := applyHubTrustPayload(s.host.options.serviceMode, payload, source, s.host.logger)
	if err != nil {
		sendResult(hubTrustControlResult{ID: req.ID, OK: false, Error: err.Error()})
		return true
	}
	sendResult(hubTrustControlResult{
		ID:          req.ID,
		OK:          true,
		Revoked:     revoked,
		Fingerprint: fpPrefix,
	})
	return true
}

// PushHubTrust pushes or revokes Hub trust credentials on a LAN peer over
// Linzhuo's TLS 1.3 certificate-pinned HTTPS channel with owner Bearer auth.
func PushHubTrust(ctx context.Context, inv pairing.Invite, payload HubTrustPayload) error {
	if strings.TrimSpace(inv.Token) == "" {
		return errors.New("缺少该设备的机主配对链接，请先用对方配对链接连接一次")
	}
	if strings.TrimSpace(inv.Authority()) == "" {
		return errors.New("目标设备地址无效")
	}
	wire := HubTrustPayload{Revoke: payload.Revoke}
	if !payload.Revoke {
		cfg, err := validateHubTrustPayload(payload)
		if err != nil {
			return err
		}
		wire = HubTrustPayload{
			Address:     cfg.Address,
			Fingerprint: cfg.Fingerprint,
			Token:       cfg.Token,
			Name:        cfg.Name,
			PromptSetup: payload.PromptSetup,
		}
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return errors.New("编码 AI 枢纽凭据失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/hub-trust", bytes.NewReader(body))
	if err != nil {
		return errors.New("构造同步请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+inv.Token)
	req.Header.Set("Content-Type", "application/json")

	tlsConfig := inv.TLSConfig()
	tlsConfig.GetClientCertificate = discoveryClientCertificate
	transport := &http.Transport{
		DialContext:         inv.DialContext,
		TLSClientConfig:     tlsConfig,
		TLSHandshakeTimeout: 3 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return errors.New("设备证书指纹已变化，请核对设备并重新配对")
		}
		return errors.New("无法连接该设备，请确认对方已打开邻桌且在同一局域网")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return errors.New("对方设备的邻桌版本过旧，请先更新后再一键授权")
	case http.StatusUnauthorized:
		return errors.New("机主配对授权已失效，请重新复制对方最新配对链接连接一次后再试")
	case http.StatusForbidden:
		return errors.New("对方设备拒绝了同步请求（仅允许局域网访问）")
	}
	var errPayload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &errPayload) == nil && strings.TrimSpace(errPayload.Error) != "" {
		return errors.New(strings.TrimSpace(errPayload.Error))
	}
	return fmt.Errorf("同步 AI 枢纽凭据失败 (HTTP %d)", resp.StatusCode)
}

// OwnerInviteForPeer looks up a saved owner pairing invite by full fingerprint
// or hex prefix (e.g. 12-hex device ID), updating the endpoint to liveAddress
// (or the latest discovered LAN address) when available.
func (d *Desktop) OwnerInviteForPeer(idPrefix, liveAddress string) (pairing.Invite, bool) {
	prefix := strings.ToLower(strings.TrimSpace(idPrefix))
	if len(prefix) < 8 {
		return pairing.Invite{}, false
	}
	discovered := d.discoveredDevices()

	findInMap := func(invites map[[32]byte]pairing.Invite) (pairing.Invite, string, bool) {
		var matched pairing.Invite
		var matchedFP string
		count := 0
		for fp, inv := range invites {
			fpHex := hex.EncodeToString(fp[:])
			if fpHex == prefix {
				return inv, fpHex, true
			}
			if strings.HasPrefix(fpHex, prefix) {
				matched = inv
				matchedFP = fpHex
				count++
			}
		}
		if count == 1 {
			return matched, matchedFP, true
		}
		return pairing.Invite{}, "", false
	}

	d.mu.Lock()
	inv, fpHex, found := findInMap(d.ownerInvites)
	path := d.ownerInvitesPath
	d.mu.Unlock()

	if !found && path != "" {
		if reloaded := loadOwnerInvites(path); len(reloaded) > 0 {
			d.mu.Lock()
			d.ownerInvites = reloaded
			inv, fpHex, found = findInMap(d.ownerInvites)
			d.mu.Unlock()
		}
	}
	if !found || strings.TrimSpace(inv.Token) == "" {
		return pairing.Invite{}, false
	}

	endpoint := strings.TrimSpace(liveAddress)
	if endpoint == "" {
		for _, dev := range discovered {
			fp := dev.Fingerprint
			if fp == "" {
				fp = dev.ID
			}
			if strings.EqualFold(fp, fpHex) && strings.TrimSpace(dev.Address) != "" {
				endpoint = strings.TrimSpace(dev.Address)
				break
			}
		}
	}
	if endpoint != "" {
		if updated, err := inv.WithEndpoint(endpoint); err == nil {
			inv = updated
		}
	}
	return inv, true
}

// OwnerPairedPeers returns all devices paired via saved owner links, merged
// with live discovery metadata (display name, OS, current IP:port, online flag).
func (d *Desktop) OwnerPairedPeers() []HubSyncPeerInfo {
	discovered := d.discoveredDevices()
	onlineByFP := make(map[string]bool, len(discovered))
	for _, dev := range discovered {
		fp := dev.Fingerprint
		if fp == "" {
			fp = dev.ID
		}
		if fp != "" {
			onlineByFP[strings.ToLower(fp)] = true
		}
	}

	d.mu.Lock()
	if len(d.ownerInvites) == 0 && d.ownerInvitesPath != "" {
		d.ownerInvites = loadOwnerInvites(d.ownerInvitesPath)
	}
	peers := d.managementPeersLocked(discovered)
	d.mu.Unlock()

	out := make([]HubSyncPeerInfo, 0, len(peers))
	for _, p := range peers {
		fp := strings.ToLower(p.Fingerprint)
		if fp == "" {
			fp = strings.ToLower(p.ID)
		}
		if len(fp) < 12 {
			continue
		}
		out = append(out, HubSyncPeerInfo{
			ID:             fp[:12],
			FullID:         fp,
			Name:           p.Name,
			OS:             p.OS,
			Address:        p.Address,
			Online:         onlineByFP[fp],
			HasOwnerInvite: strings.TrimSpace(p.invite.Token) != "",
		})
	}
	return out
}

// ToolEligiblePeers returns all owner-paired peers merged with live discovered
// LAN desktop peers (valid local address + 64-hex TLS fingerprint), allowing
// KVM, File Manager, Remote Terminal, and Port Forwarding to target trusted LAN
// peers seamlessly without requiring manual owner link pasting.
func (d *Desktop) ToolEligiblePeers() []HubSyncPeerInfo {
	return mergeToolEligiblePeers(d.OwnerPairedPeers(), d.discoveredDevices())
}

func mergeToolEligiblePeers(ownerPeers []HubSyncPeerInfo, discovered []discovery.Device) []HubSyncPeerInfo {
	seen := make(map[string]bool, len(ownerPeers)+len(discovered))
	out := make([]HubSyncPeerInfo, 0, len(ownerPeers)+len(discovered))
	for _, p := range ownerPeers {
		full := strings.ToLower(strings.TrimSpace(p.FullID))
		if full != "" {
			seen[full] = true
		}
		out = append(out, p)
	}

	for _, dev := range discovered {
		osLower := strings.ToLower(strings.TrimSpace(dev.OS))
		if osLower == "android" || osLower == "ios" {
			continue
		}
		fp := strings.ToLower(strings.TrimSpace(dev.Fingerprint))
		if fp == "" {
			fp = strings.ToLower(strings.TrimSpace(dev.ID))
		}
		if len(fp) != 64 || seen[fp] {
			continue
		}
		if _, err := diag.PeerInvite(dev.Address, fp); err != nil {
			continue
		}
		seen[fp] = true
		name := strings.TrimSpace(dev.Name)
		if name == "" {
			name = strings.TrimSpace(dev.Address)
		}
		out = append(out, HubSyncPeerInfo{
			ID:             fp[:12],
			FullID:         fp,
			Name:           name,
			OS:             dev.OS,
			Address:        strings.TrimSpace(dev.Address),
			Online:         true,
			HasOwnerInvite: false,
			TrustedLAN:     true,
		})
	}
	return out
}

// ToolInviteForPeer resolves a pinned pairing.Invite for idPrefix (full 64-hex
// fingerprint or >=8-hex prefix). It prefers a saved owner link (with Bearer
// token) and falls back to constructing a fingerprint-pinned LAN invite without
// token from live LAN discovery.
func (d *Desktop) ToolInviteForPeer(idPrefix, liveAddress string) (pairing.Invite, bool) {
	if inv, ok := d.OwnerInviteForPeer(idPrefix, liveAddress); ok {
		return inv, true
	}
	return resolveDiscoveredToolInvite(d.discoveredDevices(), idPrefix, liveAddress)
}

func resolveDiscoveredToolInvite(discovered []discovery.Device, idPrefix, liveAddress string) (pairing.Invite, bool) {
	prefix := strings.ToLower(strings.TrimSpace(idPrefix))
	if len(prefix) < 8 {
		return pairing.Invite{}, false
	}
	var matchedFP, matchedAddr string
	count := 0
	for _, dev := range discovered {
		fp := strings.ToLower(strings.TrimSpace(dev.Fingerprint))
		if fp == "" {
			fp = strings.ToLower(strings.TrimSpace(dev.ID))
		}
		if len(fp) != 64 {
			continue
		}
		addr := strings.TrimSpace(liveAddress)
		if addr == "" {
			addr = strings.TrimSpace(dev.Address)
		}
		if fp == prefix {
			inv, err := diag.PeerInvite(addr, fp)
			if err != nil {
				return pairing.Invite{}, false
			}
			return inv, true
		}
		if strings.HasPrefix(fp, prefix) {
			matchedFP = fp
			matchedAddr = addr
			count++
		}
	}
	if count == 1 {
		inv, err := diag.PeerInvite(matchedAddr, matchedFP)
		if err != nil {
			return pairing.Invite{}, false
		}
		return inv, true
	}
	return pairing.Invite{}, false
}
