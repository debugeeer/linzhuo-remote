package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const (
	hubTrustFileName        = "mcp-hub.json"
	minHubTrustTokenHexLen  = 32
	maxHubTrustTokenHexLen  = 256
	maxHubTrustRequestBytes = 8 << 10
)

// HubTrustPayload is pushed over an owner-authenticated TLS 1.3 LAN channel
// to save or revoke a Hub credential (<UserConfigDir>/Linzhuo/mcp-hub.json).
type HubTrustPayload struct {
	Address     string `json:"address,omitempty"`     // e.g. "192.168.1.5:48739"
	Fingerprint string `json:"fingerprint,omitempty"` // 64 lowercase hex
	Token       string `json:"token,omitempty"`       // 64 lowercase hex (>= 32 hex chars)
	Name        string `json:"name,omitempty"`        // Hub device name e.g. "Host"
	Revoke      bool   `json:"revoke,omitempty"`
}

// HubSyncPeerInfo describes an owner-paired LAN peer eligible for encrypted
// Hub credential synchronization. Never contains pairing secrets or tokens.
type HubSyncPeerInfo struct {
	ID             string
	FullID         string
	Name           string
	OS             string
	Address        string
	Online         bool
	HasOwnerInvite bool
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

	writePath, cleanupPaths, err := hubTrustPathsFunc(h.options.serviceMode)
	if err != nil {
		if h.logger != nil {
			h.logger.Printf("[host] /hub-trust 无法定位配置目录 (%s): %v", source, err)
		}
		signaling.Error(w, http.StatusInternalServerError, "无法定位本机 AI 枢纽配置目录")
		return
	}

	if payload.Revoke {
		for _, p := range cleanupPaths {
			if strings.TrimSpace(p) == "" {
				continue
			}
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				if h.logger != nil {
					h.logger.Printf("[host] /hub-trust 删除凭据失败 (%s): %v", source, err)
				}
				signaling.Error(w, http.StatusInternalServerError, "撤销本机 AI 枢纽凭据失败")
				return
			}
		}
		if h.logger != nil {
			h.logger.Printf("[host] 机主 %s 已撤销本机 AI 枢纽凭据", source)
		}
		signaling.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"revoked": true,
		})
		return
	}

	cfg, err := validateHubTrustPayload(payload)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := writeHubTrustFile(writePath, cfg); err != nil {
		if h.logger != nil {
			h.logger.Printf("[host] /hub-trust 写入凭据失败 (%s): %v", source, err)
		}
		signaling.Error(w, http.StatusInternalServerError, "写入本机 AI 枢纽凭据失败")
		return
	}
	// Remove any stale fallback file at secondary locations so a single canonical credential exists.
	for _, p := range cleanupPaths {
		if p != "" && p != writePath {
			_ = os.Remove(p)
		}
	}
	if h.logger != nil {
		h.logger.Printf("[host] 机主 %s 已同步 AI 枢纽凭据 (hub=%q addr=%s fp=%s)", source, cfg.Name, cfg.Address, cfg.Fingerprint[:12])
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"revoked":     false,
		"fingerprint": cfg.Fingerprint[:12],
	})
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
