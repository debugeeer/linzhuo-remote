package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"lanremote/internal/netrelay"
	"lanremote/internal/signaling"
)

// Denials can only narrow the platform's existing authorizations.
type AccessPolicy struct {
	Mode        string `json:"mode"`
	DenyLogs    bool   `json:"denyLogs"`
	DenyUpdates bool   `json:"denyUpdates"`
	DenyFiles   bool   `json:"denyFiles"`
	ProxyPort   uint16 `json:"proxyPort"`
}
type AccessReport struct {
	AccessPolicy
	Service               bool               `json:"service"`
	Trusted               []string           `json:"trusted,omitempty"`
	Networks              []string           `json:"networks,omitempty"`
	Available             []netrelay.Network `json:"available,omitempty"`
	Invalid               bool               `json:"invalid,omitempty"`
	CanRequireLANApproval bool               `json:"canRequireLANApproval,omitempty"`
	RequireLANApproval    bool               `json:"requireLANApproval,omitempty"`
	CanCurtain            bool               `json:"canCurtain,omitempty"`
	CurtainUnavailable    bool               `json:"curtainUnavailable,omitempty"`
	CurtainFor            string             `json:"curtainFor,omitempty"`
	CanLock               bool               `json:"canLock,omitempty"`
	LockOnDisconnect      bool               `json:"lockOnDisconnect,omitempty"`
}
type AccessChange struct {
	AccessPolicy
	Service            bool    `json:"service"`
	Revoke             string  `json:"revoke,omitempty"`
	ProxyNetwork       string  `json:"proxyNetwork,omitempty"`
	RequireLANApproval *bool   `json:"requireLANApproval,omitempty"`
	CurtainFor         *string `json:"curtainFor,omitempty"`
	LockOnDisconnect   *bool   `json:"lockOnDisconnect,omitempty"`
}
type policyStore struct {
	mu       sync.RWMutex
	path     string
	report   AccessReport
	networks func() []netrelay.Network
}

var errInvalidAccess = errors.New("请完整提交权限设置，或仅指定要撤销的主控")

// Omitting a boolean must never silently clear a denial. Reject duplicate,
// null and unknown keys, including those in the on-disk policy.
func accessFields(data []byte, disk bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errInvalidAccess
	}
	seen := make(map[string]bool)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return errInvalidAccess
		}
		switch key {
		case "mode", "service", "denyLogs", "denyUpdates", "denyFiles", "proxyPort", "lockOnDisconnect", "curtainFor", "requireLANApproval":
		case "networks":
			if !disk {
				return errInvalidAccess
			}
		case "revoke", "proxyNetwork":
			if disk {
				return errInvalidAccess
			}
		default:
			return errInvalidAccess
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) {
			return errInvalidAccess
		}
		seen[key] = true
	}
	if _, err := dec.Token(); err != nil {
		return errInvalidAccess
	}
	if seen["revoke"] {
		if len(seen) != 2 || !seen["service"] {
			return errInvalidAccess
		}
		return nil
	}
	for _, key := range []string{"mode", "service", "denyLogs", "denyUpdates", "denyFiles", "proxyPort"} {
		if !seen[key] {
			return errInvalidAccess
		}
	}
	return nil
}
func (c *AccessChange) UnmarshalJSON(data []byte) error {
	if err := accessFields(data, false); err != nil {
		return err
	}
	type rawChange AccessChange
	var v rawChange
	if err := json.Unmarshal(data, &v); err != nil {
		return errInvalidAccess
	}
	if v.Revoke != "" {
		if !validDeviceFingerprint(v.Revoke) {
			return errInvalidAccess
		}
	} else if !v.valid() || (v.ProxyPort == 0 && v.ProxyNetwork != "") || (v.ProxyPort != 0 && !validDeviceFingerprint(v.ProxyNetwork)) {
		return errInvalidAccess
	}
	*c = AccessChange(v)
	return nil
}
func (c AccessChange) MarshalJSON() ([]byte, error) {
	if c.Revoke != "" {
		return json.Marshal(struct {
			Service bool   `json:"service"`
			Revoke  string `json:"revoke"`
		}{c.Service, c.Revoke})
	}
	type rawChange AccessChange
	return json.Marshal(rawChange(c))
}

func (p AccessPolicy) valid() bool {
	return (p.Mode == "lan" || p.Mode == "known" || p.Mode == "strict") && (p.ProxyPort < 48731 || p.ProxyPort > 48735)
}
func newPolicyStore(service bool) *policyStore {
	// Service agents use the system profile, never a writable user's network file.
	file := "access.json"
	if service {
		file = "service-access.json"
	}
	path, err := desktopPreferencePath(file)
	p := &policyStore{path: path, report: AccessReport{Service: service, AccessPolicy: AccessPolicy{Mode: "lan"}}, networks: netrelay.Networks}
	if err == nil {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return p
		}
		if err == nil {
			defer f.Close()
			b, err := io.ReadAll(io.LimitReader(f, 16384))
			var v AccessReport
			if err == nil && len(b) < 16384 && accessFields(b, true) == nil && json.Unmarshal(b, &v) == nil && v.valid() && v.Service == service && validCurtainTarget(v.CurtainFor) &&
				((v.ProxyPort == 0 && len(v.Networks) == 0) || (v.ProxyPort > 0 && len(v.Networks) == 1 && validDeviceFingerprint(v.Networks[0]))) {
				p.report = v
				return p
			}
		}
	}
	p.report = AccessReport{Invalid: true, RequireLANApproval: true, Service: service, AccessPolicy: AccessPolicy{Mode: "strict", DenyLogs: true, DenyUpdates: true, DenyFiles: true}}
	return p
}
func (p *policyStore) read() AccessReport {
	if p == nil {
		return AccessReport{AccessPolicy: AccessPolicy{Mode: "lan"}}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := p.report
	result.Networks = slices.Clone(result.Networks)
	return result
}
func (p *policyStore) proxyPort(local netip.Addr) uint16 {
	v := p.read()
	if v.ProxyPort != 0 && len(v.Networks) == 1 && p.networks != nil {
		for _, n := range p.networks() {
			if n.Address == local.Unmap().String() && v.Networks[0] == n.ID {
				p.mu.RLock()
				current := v.ProxyPort == p.report.ProxyPort && slices.Equal(v.Networks, p.report.Networks)
				p.mu.RUnlock()
				if current {
					return v.ProxyPort
				}
			}
		}
	}
	return 0
}
func (h *host) allowFiles() bool { return !h.options.policy.read().DenyFiles }

// Called only under p.mu. Capabilities and lists are response-only fields.
func (p *policyStore) save(next AccessReport) error {
	data, err := json.Marshal(next)
	wantPath, pathErr := desktopPreferencePath(filepath.Base(p.path))
	if p.path == "" || pathErr != nil || p.path != wantPath || err != nil || len(data) >= 16384 || saveDesktopPreference(filepath.Base(p.path), string(data)) != nil {
		return errors.New("保存权限失败，已保留原设置")
	}
	p.report = next
	return nil
}

func (p *policyStore) manage(change *AccessChange, remembered rememberedDevices) (AccessReport, error) {
	if p == nil {
		return AccessReport{}, errors.New("无法读取被控权限")
	}
	var networks []netrelay.Network
	if p.networks != nil {
		networks = p.networks()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if change != nil {
		if change.Service != p.report.Service {
			return AccessReport{}, errors.New("被控服务已切换，请重新读取权限")
		}
		if change.Revoke != "" {
			if change.AccessPolicy != (AccessPolicy{}) || change.ProxyNetwork != "" || change.LockOnDisconnect != nil || change.CurtainFor != nil || change.RequireLANApproval != nil {
				return AccessReport{}, errInvalidAccess
			}
			if remembered == "" || !validDeviceFingerprint(change.Revoke) || !remembered.contains(change.Revoke) {
				return AccessReport{}, errors.New("未找到这台已授权设备")
			}
			if p.report.CurtainFor == change.Revoke {
				next := p.report
				next.CurtainFor = ""
				if err := p.save(next); err != nil {
					return AccessReport{}, err
				}
			}
			if err := os.Remove(filepath.Join(string(remembered), change.Revoke)); err != nil {
				return AccessReport{}, errors.New("未能撤销该设备授权")
			}
		} else {
			if !change.valid() || (change.ProxyPort == 0 && change.ProxyNetwork != "") {
				return AccessReport{}, errInvalidAccess
			}
			// Preserve local choices omitted by older clients.
			next := AccessReport{AccessPolicy: change.AccessPolicy, Service: change.Service, LockOnDisconnect: p.report.LockOnDisconnect, CurtainFor: p.report.CurtainFor}
			next.RequireLANApproval = p.report.RequireLANApproval
			if change.RequireLANApproval != nil {
				next.RequireLANApproval = *change.RequireLANApproval
			}
			if change.CurtainFor != nil {
				target := *change.CurtainFor
				if !validCurtainTarget(target) || target != "" && target != p.report.CurtainFor &&
					(!curtainSupported() || target != "owner" && !remembered.contains(target)) {
					return AccessReport{}, errInvalidAccess
				}
				next.CurtainFor = target
			}
			if change.LockOnDisconnect != nil {
				if *change.LockOnDisconnect && !canLockOnDisconnect() {
					return AccessReport{}, errInvalidAccess
				}
				next.LockOnDisconnect = *change.LockOnDisconnect
			}
			if change.ProxyPort != 0 {
				_, found := netrelay.FindNetwork(networks, change.ProxyNetwork)
				unchanged := p.report.ProxyPort == change.ProxyPort && slices.Contains(p.report.Networks, change.ProxyNetwork)
				if !validDeviceFingerprint(change.ProxyNetwork) || (!found && !unchanged) {
					return AccessReport{}, errors.New("所选物理局域网已变化，请重新读取后确认公布范围")
				}
				next.Networks = []string{change.ProxyNetwork}
			}
			if err := p.save(next); err != nil {
				return AccessReport{}, err
			}
		}
	}
	result := p.report
	result.Networks = slices.Clone(result.Networks)
	result.CanRequireLANApproval = true
	result.CanLock = canLockOnDisconnect()
	result.CurtainUnavailable = !curtainSupported()
	result.CanCurtain = !result.CurtainUnavailable || result.CurtainFor != ""
	result.Available = networks
	if remembered != "" {
		entries, _ := os.ReadDir(string(remembered))
		for _, entry := range entries {
			if entry.Type().IsRegular() && validDeviceFingerprint(entry.Name()) {
				result.Trusted = append(result.Trusted, entry.Name())
			}
		}
	}
	return result, nil
}

// Serialize the policy commit with connection grants. Reject an in-flight
// connection instead of silently changing the meaning of a live session.
func (h *host) managePolicy(change *AccessChange) (AccessReport, error) {
	if change != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		if (h.ctx != nil && h.ctx.Err() != nil) || h.active != nil || h.interactive != nil || (h.pending != nil && h.pending.valid()) {
			return AccessReport{}, errors.New("请等待连接结束后修改被控权限")
		}
	}
	result, err := h.options.policy.manage(change, h.options.remembered)
	if change != nil && err == nil {
		h.grant = nil
	}
	return result, err
}

func (h *host) localServicePolicy(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	// A remote owner link alone never authorizes editing local host policy.
	local := requestLocalAddress(r).Addr().Unmap()
	if !h.options.serviceMode || !local.IsValid() || source.Unmap() != local || !tokenEqual(bearer(r), h.invite.Token) ||
		r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
		signaling.Error(w, 403, "仅限本机登记机主管理权限")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		signaling.Error(w, 405, "权限操作无效")
		return
	}
	var change *AccessChange
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if signaling.ReadJSON(w, r, &change) != nil || change == nil {
			signaling.Error(w, 400, "请检查权限设置")
			return
		}
	}
	result, err := h.managePolicy(change)
	if err != nil {
		signaling.Error(w, 409, err.Error())
		return
	}
	signaling.JSON(w, 200, result)
}

func (d *Desktop) ManageAccess(ctx context.Context, change *AccessChange) (AccessReport, error) {
	_, running := d.serviceState()
	if running && !d.isServiceMode() {
		_, _, inv, ok := LocalServiceInvite()
		if !ok {
			return AccessReport{}, errors.New("本机服务尚未就绪或当前账户没有机主权限")
		}
		method := http.MethodGet
		var body []byte
		if change != nil {
			if !change.Service {
				return AccessReport{}, errors.New("服务状态已变化，请重新读取权限")
			}
			method = http.MethodPost
			body, _ = json.Marshal(change)
		}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+inv.Authority()+"/local-access", bytes.NewReader(body))
		if err != nil {
			return AccessReport{}, errors.New("无法读取本机服务地址")
		}
		req.Header.Set("Authorization", "Bearer "+inv.Token)
		req.Header.Set("Content-Type", "application/json")
		client := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DialContext: inv.DialContext, TLSClientConfig: inv.TLSConfig(), DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return AccessReport{}, errors.New("未能核实本机服务结果，请重新读取权限")
		}
		defer resp.Body.Close()
		if resp.StatusCode == 404 {
			return AccessReport{}, errors.New("请先将本机无人值守服务更新至支持权限管理的版本")
		}
		if resp.StatusCode == 409 {
			return AccessReport{}, errors.New("服务正在处理连接或无法保存设置，请检查后重试")
		}
		var result AccessReport
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&result) != nil || !result.Service || !result.valid() {
			return AccessReport{}, errors.New("无法核实服务权限，请检查机主身份与版本")
		}
		return result, nil
	}
	d.mu.Lock()
	if d.run != nil {
		h := d.run.host
		d.mu.Unlock()
		if h == nil {
			return AccessReport{}, errors.New("被控正在启动，请稍后重试")
		}
		return h.managePolicy(change)
	}
	defer d.mu.Unlock()
	return d.policy.manage(change, d.remembered)
}
