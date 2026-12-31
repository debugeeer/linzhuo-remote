package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"lanremote/internal/signaling"
)

const toolsPolicyFileName = "host-tools-policy.json"

// ToolsPolicy stores opt-in host permissions for Zero-SSH Remote Terminal and
// Encrypted TCP Port Forwarding separately from access.json so upgrades and
// downgrades never invalidate access_policy.go's strict schema check.
type ToolsPolicy struct {
	AllowTerminal bool `json:"allowTerminal"`
	AllowTunnel   bool `json:"allowTunnel"`
}

// ToolsPolicyChange updates one or both switches in host-tools-policy.json.
type ToolsPolicyChange struct {
	AllowTerminal *bool `json:"allowTerminal,omitempty"`
	AllowTunnel   *bool `json:"allowTunnel,omitempty"`
}

// DefaultToolsPolicy returns the secure defaults:
// remote terminal OFF by default, loopback port forwarding ON by default.
func DefaultToolsPolicy() ToolsPolicy {
	return ToolsPolicy{
		AllowTerminal: false,
		AllowTunnel:   true,
	}
}

type toolsPolicyStore struct {
	mu     sync.RWMutex
	path   string
	policy ToolsPolicy
}

func newToolsPolicyStore() *toolsPolicyStore {
	path, err := desktopPreferencePath(toolsPolicyFileName)
	if err != nil {
		log.Printf("[tools-policy] 无法定位工具策略文件: %v", err)
		return &toolsPolicyStore{policy: DefaultToolsPolicy()}
	}
	return newToolsPolicyStoreAt(path)
}

func newToolsPolicyStoreAt(path string) *toolsPolicyStore {
	s := &toolsPolicyStore{
		path:   path,
		policy: DefaultToolsPolicy(),
	}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[tools-policy] 无法读取 %s: %v", filepath.Base(path), err)
		}
		return s
	}
	if len(raw) > 4096 {
		log.Printf("[tools-policy] 策略文件异常过大，已回退安全默认")
		return s
	}
	loaded := DefaultToolsPolicy()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		log.Printf("[tools-policy] 策略文件解析失败，已回退安全默认: %v", err)
		return s
	}
	s.policy = loaded
	return s
}

func (s *toolsPolicyStore) read() ToolsPolicy {
	if s == nil {
		return DefaultToolsPolicy()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policy
}

func (s *toolsPolicyStore) allowTerminal() bool {
	return s.read().AllowTerminal
}

func (s *toolsPolicyStore) allowTunnel() bool {
	return s.read().AllowTunnel
}

func (s *toolsPolicyStore) update(change *ToolsPolicyChange) (ToolsPolicy, error) {
	if s == nil {
		return DefaultToolsPolicy(), errors.New("无法读取工具权限配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if change == nil {
		return s.policy, nil
	}
	next := s.policy
	if change.AllowTerminal != nil {
		next.AllowTerminal = *change.AllowTerminal
	}
	if change.AllowTunnel != nil {
		next.AllowTunnel = *change.AllowTunnel
	}
	if err := s.saveLocked(next); err != nil {
		return s.policy, err
	}
	s.policy = next
	return next, nil
}

func (s *toolsPolicyStore) saveLocked(next ToolsPolicy) error {
	if s.path == "" {
		return errors.New("无法定位工具权限配置文件路径")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".host-tools-policy-*")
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
	if err := renamePreferenceFile(tmpName, s.path); err != nil {
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	return nil
}

// localServiceToolsPolicy exposes GET/POST /local-tools-policy exclusively to
// the same-machine GUI process holding the unattended service owner token.
func (h *host) localServiceToolsPolicy(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local := requestLocalAddress(r).Addr().Unmap()
	if !h.options.serviceMode || !local.IsValid() || source.Unmap() != local || !tokenEqual(bearer(r), h.invite.Token) ||
		r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
		signaling.Error(w, http.StatusForbidden, "仅限本机登记机主管理被控工具权限")
		return
	}
	var change *ToolsPolicyChange
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := signaling.ReadJSON(w, r, &change); err != nil || change == nil {
			signaling.Error(w, http.StatusBadRequest, "工具权限参数无效")
			return
		}
	}
	result, err := h.options.toolsPolicy.update(change)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, result)
}

// ManageToolsPolicy reads or updates host-tools-policy.json for the local desktop
// host (or forwards to the live Windows unattended service when active).
func (d *Desktop) ManageToolsPolicy(ctx context.Context, change *ToolsPolicyChange) (ToolsPolicy, error) {
	_, running := d.serviceState()
	if running && !d.isServiceMode() {
		_, _, inv, ok := LocalServiceInvite()
		if !ok {
			return DefaultToolsPolicy(), errors.New("本机无人值守服务尚未就绪或当前账户没有机主权限")
		}
		method := http.MethodGet
		var body []byte
		if change != nil {
			method = http.MethodPost
			body, _ = json.Marshal(change)
		}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+inv.Authority()+"/local-tools-policy", bytes.NewReader(body))
		if err != nil {
			return DefaultToolsPolicy(), errors.New("无法读取本机服务地址")
		}
		req.Header.Set("Authorization", "Bearer "+inv.Token)
		req.Header.Set("Content-Type", "application/json")
		client := http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DialContext:       inv.DialContext,
				TLSClientConfig:   inv.TLSConfig(),
				DisableKeepAlives: true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		resp, err := client.Do(req)
		if err != nil {
			return DefaultToolsPolicy(), errors.New("未能核实本机服务工具权限，请重试")
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return DefaultToolsPolicy(), errors.New("请先将本机无人值守服务更新至支持远程终端与端口转发的版本")
		}
		var result ToolsPolicy
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) != nil {
			return DefaultToolsPolicy(), errors.New("无法读取或保存本机服务的工具权限")
		}
		return result, nil
	}

	d.mu.Lock()
	store := d.toolsPolicy
	d.mu.Unlock()
	result, err := store.update(change)
	if err != nil {
		return ToolsPolicy{}, errors.New("保存工具权限失败：" + err.Error())
	}
	if change != nil {
		log.Printf("[tools-policy] 已更新被控工具权限 (allowTerminal=%v allowTunnel=%v)", result.AllowTerminal, result.AllowTunnel)
	}
	return result, nil
}
