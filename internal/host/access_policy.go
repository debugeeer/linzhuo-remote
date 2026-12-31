package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	ActiveSession         bool               `json:"activeSession,omitempty"`
	ActivePeer            string             `json:"activePeer,omitempty"`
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
	if err != nil {
		log.Printf("[access] 无法定位权限配置文件 (%s): %v", file, err)
	} else {
		f, openErr := os.Open(path)
		if errors.Is(openErr, os.ErrNotExist) {
			return p
		}
		if openErr != nil {
			log.Printf("[access] 无法打开权限配置文件 (%s): %v", file, openErr)
		} else {
			defer f.Close()
			b, readErr := io.ReadAll(io.LimitReader(f, 16384))
			var v AccessReport
			if readErr == nil && len(b) < 16384 && accessFields(b, true) == nil && json.Unmarshal(b, &v) == nil && v.valid() && v.Service == service && validCurtainTarget(v.CurtainFor) &&
				((v.ProxyPort == 0 && len(v.Networks) == 0) || (v.ProxyPort > 0 && len(v.Networks) == 1 && validDeviceFingerprint(v.Networks[0]))) {
				p.report = v
				return p
			}
			log.Printf("[access] 权限配置文件校验失败，已启用严格默认限制 (%s readErr=%v bytes=%d)", file, readErr, len(b))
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
	if p.path == "" || pathErr != nil || p.path != wantPath || err != nil || len(data) >= 16384 {
		log.Printf("[access] 保存权限配置前置校验失败: path=%q want=%q pathErr=%v marshalErr=%v bytes=%d", p.path, wantPath, pathErr, err, len(data))
		return errors.New("保存权限失败，已保留原设置")
	}
	if saveErr := saveDesktopPreference(filepath.Base(p.path), string(data)); saveErr != nil {
		log.Printf("[access] 写入权限配置文件失败 (%s): %v", filepath.Base(p.path), saveErr)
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

func (h *host) logAccess(format string, args ...any) {
	if h != nil && h.logger != nil {
		h.logger.Printf("[access] "+format, args...)
	}
}

// Serialize the policy commit with connection grants while allowing live
// updates during an active controlled session.
func (h *host) managePolicy(change *AccessChange) (AccessReport, error) {
	h.mu.Lock()
	stopping := h.ctx != nil && h.ctx.Err() != nil
	pending := h.pending != nil && h.pending.valid()
	activeSession := h.active
	hasActive := activeSession != nil || h.interactive != nil
	activePeer := ""
	if activeSession != nil && activeSession.source.IsValid() {
		activePeer = activeSession.source.String()
	}
	if change == nil {
		h.mu.Unlock()
		result, err := h.options.policy.manage(nil, h.options.remembered)
		if err == nil {
			result.ActiveSession = hasActive
			result.ActivePeer = activePeer
		}
		return result, err
	}
	if stopping {
		h.mu.Unlock()
		h.logAccess("拒绝修改被控权限 (service=%v active=%v peer=%s): 被控服务正在停止", h.options.serviceMode, hasActive, activePeer)
		return AccessReport{}, errors.New("被控服务正在停止，请稍后重试")
	}
	if pending {
		h.mu.Unlock()
		h.logAccess("拒绝修改被控权限 (service=%v active=%v peer=%s): 存在待确认的连接申请", h.options.serviceMode, hasActive, activePeer)
		return AccessReport{}, errors.New("当前正有待确认的连接申请，请先处理后再修改权限")
	}
	result, err := h.options.policy.manage(change, h.options.remembered)
	if err == nil {
		h.grant = nil
	}
	activeSession = h.active
	hasActive = activeSession != nil || h.interactive != nil
	if activeSession != nil && activeSession.source.IsValid() {
		activePeer = activeSession.source.String()
	}
	h.mu.Unlock()
	if err != nil {
		h.logAccess("修改被控权限失败 (service=%v active=%v peer=%s revoke=%v): %v", h.options.serviceMode, hasActive, activePeer, change.Revoke != "", err)
		return AccessReport{}, err
	}
	if activeSession != nil {
		activeSession.syncDisconnectLock(bindDisconnectLock)
	}
	result.ActiveSession = hasActive
	result.ActivePeer = activePeer
	if change.Revoke != "" {
		h.logAccess("已撤销记住的主控授权 (service=%v active=%v peer=%s target=%s)", result.Service, hasActive, activePeer, change.Revoke[:min(12, len(change.Revoke))])
		h.recordSecurityAudit(SecurityAuditEntry{
			Kind:    "trust",
			Peer:    "local",
			Action:  "peer_revoked",
			Outcome: "ok",
			Detail:  shortFingerprint(change.Revoke),
		})
	} else {
		h.logAccess("已保存被控权限 (service=%v active=%v peer=%s mode=%s requireLANApproval=%v denyLogs=%v denyUpdates=%v denyFiles=%v proxyPort=%d lockOnDisconnect=%v curtain=%v)",
			result.Service, hasActive, activePeer, result.Mode, result.RequireLANApproval, result.DenyLogs, result.DenyUpdates, result.DenyFiles, result.ProxyPort, result.LockOnDisconnect, result.CurtainFor != "")
	}
	return result, nil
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
		h.logAccess("拒绝本机权限接口请求 (method=%s status=403 source=%s local=%s serviceMode=%v)", r.Method, source, local, h.options.serviceMode)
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
			h.logAccess("拒绝本机权限修改请求 (method=POST status=400): 参数格式无效")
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

func serviceAccessError(body io.Reader) string {
	var payload struct {
		Error string `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(body, 4096)).Decode(&payload) == nil {
		msg := strings.TrimSpace(payload.Error)
		switch msg {
		case "请等待连接结束后修改被控权限",
			"被控服务正在停止，请稍后重试",
			"当前正有待确认的连接申请，请先处理后再修改权限",
			"保存权限失败，已保留原设置",
			"被控服务已切换，请重新读取权限",
			"未找到这台已授权设备",
			"未能撤销该设备授权",
			"所选物理局域网已变化，请重新读取后确认公布范围",
			errInvalidAccess.Error():
			return msg
		}
	}
	return "服务无法保存权限设置，请检查日志后重试"
}

func localServiceStateSummary() (state, peer string) {
	if snap, ok := readServiceStatusSnapshot(); ok {
		return snap.State, snap.ActivePeer
	}
	return "unknown", ""
}

func (d *Desktop) ManageAccess(ctx context.Context, change *AccessChange) (AccessReport, error) {
	_, running := d.serviceState()
	if running && !d.isServiceMode() {
		svcState, svcPeer := localServiceStateSummary()
		_, _, inv, ok := LocalServiceInvite()
		if !ok {
			log.Printf("[access] 无法访问本机无人值守服务权限 (state=%s peer=%s): 未就绪或缺少机主权限", svcState, svcPeer)
			return AccessReport{}, errors.New("本机服务尚未就绪或当前账户没有机主权限")
		}
		method := http.MethodGet
		var body []byte
		if change != nil {
			if !change.Service {
				log.Printf("[access] 拒绝保存权限 (state=%s peer=%s): 表单服务标识与当前状态不一致", svcState, svcPeer)
				return AccessReport{}, errors.New("服务状态已变化，请重新读取权限")
			}
			method = http.MethodPost
			body, _ = json.Marshal(change)
		}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+inv.Authority()+"/local-access", bytes.NewReader(body))
		if err != nil {
			log.Printf("[access] 构造本机服务权限请求失败 (method=%s state=%s peer=%s): %v", method, svcState, svcPeer, err)
			return AccessReport{}, errors.New("无法读取本机服务地址")
		}
		req.Header.Set("Authorization", "Bearer "+inv.Token)
		req.Header.Set("Content-Type", "application/json")
		client := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DialContext: inv.DialContext, TLSClientConfig: inv.TLSConfig(), DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("[access] 请求本机服务权限接口失败 (method=%s state=%s peer=%s): %v", method, svcState, svcPeer, err)
			return AccessReport{}, errors.New("未能核实本机服务结果，请重新读取权限")
		}
		defer resp.Body.Close()
		if resp.StatusCode == 404 {
			log.Printf("[access] 本机无人值守服务不支持权限管理接口 (method=%s status=404 state=%s peer=%s)", method, svcState, svcPeer)
			return AccessReport{}, errors.New("请先将本机无人值守服务更新至支持权限管理的版本")
		}
		if resp.StatusCode == 409 {
			msg := serviceAccessError(resp.Body)
			log.Printf("[access] 本机无人值守服务拒绝权限操作 (method=%s status=409 state=%s peer=%s reason=%q)", method, svcState, svcPeer, msg)
			return AccessReport{}, errors.New(msg)
		}
		var result AccessReport
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&result) != nil || !result.Service || !result.valid() {
			log.Printf("[access] 本机服务权限响应异常 (method=%s status=%d state=%s peer=%s)", method, resp.StatusCode, svcState, svcPeer)
			return AccessReport{}, errors.New("无法核实服务权限，请检查机主身份与版本")
		}
		if change != nil {
			log.Printf("[access] 已通过本机无人值守服务更新被控权限 (active=%v peer=%s mode=%s requireLANApproval=%v denyLogs=%v denyUpdates=%v denyFiles=%v proxyPort=%d lockOnDisconnect=%v curtain=%v revoke=%v)",
				result.ActiveSession, result.ActivePeer, result.Mode, result.RequireLANApproval, result.DenyLogs, result.DenyUpdates, result.DenyFiles, result.ProxyPort, result.LockOnDisconnect, result.CurtainFor != "", change.Revoke != "")
		}
		return result, nil
	}
	d.mu.Lock()
	if d.run != nil {
		h := d.run.host
		d.mu.Unlock()
		if h == nil {
			log.Printf("[access] 被控正在启动，暂无法读取或保存权限")
			return AccessReport{}, errors.New("被控正在启动，请稍后重试")
		}
		return h.managePolicy(change)
	}
	defer d.mu.Unlock()
	result, err := d.policy.manage(change, d.remembered)
	if change != nil {
		if err != nil {
			log.Printf("[access] 修改普通桌面被控权限失败 (revoke=%v): %v", change.Revoke != "", err)
		} else {
			log.Printf("[access] 已保存普通桌面被控权限 (mode=%s requireLANApproval=%v denyLogs=%v denyUpdates=%v denyFiles=%v proxyPort=%d lockOnDisconnect=%v curtain=%v revoke=%v)",
				result.Mode, result.RequireLANApproval, result.DenyLogs, result.DenyUpdates, result.DenyFiles, result.ProxyPort, result.LockOnDisconnect, result.CurtainFor != "", change.Revoke != "")
		}
	}
	return result, err
}
