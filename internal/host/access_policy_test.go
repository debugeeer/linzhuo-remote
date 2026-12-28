package host

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/netrelay"
	"lanremote/internal/pairing"
)

func accessTestProfile(t *testing.T) *policyStore {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, dir)
	}
	p := newPolicyStore(false)
	if !strings.HasPrefix(p.path, dir+string(filepath.Separator)) {
		t.Fatal("unisolated profile")
	}
	p.networks = nil
	return p
}

func TestAccessChangeValidation(t *testing.T) {
	const valid = `{"mode":"strict","denyLogs":false,"denyUpdates":true,"denyFiles":true,"service":false,"proxyPort":0}`
	var c AccessChange
	if err := json.Unmarshal([]byte(valid), &c); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{}`, `{"mode":"lan","service":false}`, `{"service":false,"revoke":""}`,
		strings.Replace(valid, "false", "null", 1), strings.Replace(valid, `"mode"`, `"mode":"lan","mode"`, 1),
		strings.Replace(valid, `"mode"`, `"Mode"`, 1), strings.Replace(valid, `"strict"`, `"unknown"`, 1),
		strings.Replace(valid, `:0}`, `:48731}`, 1), strings.Replace(valid, `:0}`, `:8080}`, 1),
		strings.Replace(valid, `}`, `,"trusted":[]}`, 1), strings.Replace(valid, `}`, `,"revoke":"`+strings.Repeat("a", 64)+`"}`, 1),
	} {
		if json.Unmarshal([]byte(bad), &c) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	revoke := AccessChange{Service: true, Revoke: strings.Repeat("a", 64)}
	b, err := json.Marshal(revoke)
	if err != nil || json.Unmarshal(b, &c) != nil || c != revoke {
		t.Fatalf("revoke did not survive service forwarding: %s", b)
	}
}

func TestAccessPolicyNetworkAndPersistence(t *testing.T) {
	p := accessTestProfile(t)
	a := netrelay.Network{ID: strings.Repeat("1", 64), Address: "192.168.0.2"}
	b := netrelay.Network{ID: strings.Repeat("2", 64), Address: "10.1.0.2"}
	p.networks = func() []netrelay.Network { return []netrelay.Network{a, b} }
	target := netip.MustParseAddr(a.Address)
	c := AccessChange{AccessPolicy: AccessPolicy{Mode: "known", DenyFiles: true, ProxyPort: 8888}, ProxyNetwork: a.ID}
	if _, err := p.manage(&c, ""); err != nil {
		t.Fatal(err)
	}
	if p.proxyPort(target) != 8888 || p.proxyPort(netip.MustParseAddr(b.Address)) != 0 {
		t.Fatal("port advertised on wrong network")
	}
	reload := newPolicyStore(false)
	if reload.read().AccessPolicy != c.AccessPolicy {
		t.Fatal("saved policy was not restored")
	}
	b.Address = a.Address
	p.networks = func() []netrelay.Network { return []netrelay.Network{b} }
	if p.proxyPort(target) != 0 {
		t.Fatal("advertised after moving to similarly addressed network")
	}
	c.DenyLogs = true
	if _, err := p.manage(&c, ""); err != nil || p.proxyPort(target) != 0 {
		t.Fatal("saving unrelated policy changed binding")
	}
	c.ProxyPort++
	if _, err := p.manage(&c, ""); err == nil {
		t.Fatal("rebound to stale network")
	}
	c.Service = true
	if _, err := p.manage(&c, ""); err == nil {
		t.Fatal("wrong role")
	}
	if err := os.WriteFile(p.path, []byte(`{"mode":"lan","service":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	v := newPolicyStore(false).read()
	if !v.Invalid || v.Mode != "strict" || !v.DenyFiles || !v.DenyUpdates || !v.DenyLogs || v.ProxyPort != 0 {
		t.Fatal("incomplete policy did not fail closed")
	}
}

func TestAccessPolicyGrantAndRevocation(t *testing.T) {
	p := accessTestProfile(t)
	remembered := rememberedDevices(t.TempDir())
	id := strings.Repeat("a", 64)
	if err := remembered.add(id); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	h := &host{
		ctx:     t.Context(),
		logger:  log.New(&logBuf, "", 0),
		options: Options{policy: p, remembered: remembered},
		grant:   &approvalGrant{requestID: "old"},
	}
	c := &AccessChange{Revoke: id}
	h.pending = &pendingApproval{deadline: time.Now().Add(time.Minute)}
	if _, err := h.managePolicy(c); err == nil {
		t.Fatal("changed policy during an approval")
	}
	h.pending = nil
	if _, err := h.managePolicy(&AccessChange{Revoke: "../bad"}); err == nil || h.grant == nil || !remembered.contains(id) {
		t.Fatal("failed change mutated grants")
	}

	// Live sessions may edit policy without disconnecting.
	h.active = &session{source: netip.MustParseAddr("192.168.1.9")}
	save := &AccessChange{AccessPolicy: AccessPolicy{Mode: "known", DenyFiles: true}}
	report, err := h.managePolicy(save)
	if err != nil || !report.ActiveSession || report.ActivePeer != "192.168.1.9" || !report.DenyFiles || h.allowFiles() || h.grant != nil {
		t.Fatalf("active session save failed: report=%+v err=%v grant=%v", report, err, h.grant)
	}
	h.active = nil

	// Interactive worker sessions may also edit policy and revoke remembered peers.
	h.interactive = &interactiveRequest{}
	h.grant = &approvalGrant{requestID: "old2"}
	report, err = h.managePolicy(c)
	if err != nil || !report.ActiveSession || h.grant != nil || remembered.contains(id) || len(report.Trusted) != 0 {
		t.Fatalf("revocation during interactive session failed: report=%+v err=%v", report, err)
	}
	h.interactive = nil

	logged := logBuf.String()
	if !strings.Contains(logged, "[access] 拒绝修改被控权限") || !strings.Contains(logged, "[access] 已保存被控权限") || !strings.Contains(logged, "[access] 已撤销记住的主控授权") {
		t.Fatalf("expected structured access logs, got:\n%s", logged)
	}
}

func TestServiceAccessErrorWhitelist(t *testing.T) {
	for _, want := range []string{
		"请等待连接结束后修改被控权限",
		"当前正有待确认的连接申请，请先处理后再修改权限",
		"保存权限失败，已保留原设置",
		"所选物理局域网已变化，请重新读取后确认公布范围",
		errInvalidAccess.Error(),
	} {
		body := `{"error":` + func() string { b, _ := json.Marshal(want); return string(b) }() + `}`
		if got := serviceAccessError(strings.NewReader(body)); got != want {
			t.Fatalf("serviceAccessError(%q) = %q, want %q", want, got, want)
		}
	}
	if got := serviceAccessError(strings.NewReader(`{"error":"raw internal path C:\\secret"}`)); got != "服务无法保存权限设置，请检查日志后重试" {
		t.Fatalf("unexpected fallback for unknown error: %q", got)
	}
	if got := serviceAccessError(strings.NewReader("not-json")); got != "服务无法保存权限设置，请检查日志后重试" {
		t.Fatalf("unexpected fallback for invalid json: %q", got)
	}
}

func TestAccessPolicyDisableDuringNetworkCheck(t *testing.T) {
	p := accessTestProfile(t)
	id := strings.Repeat("b", 64)
	p.report.ProxyPort = 8888
	p.report.Networks = []string{id}
	started, release := make(chan struct{}), make(chan struct{})
	p.networks = func() []netrelay.Network {
		close(started)
		<-release
		return []netrelay.Network{{ID: id, Address: "192.168.0.2"}}
	}
	result := make(chan uint16, 1)
	go func() { result <- p.proxyPort(netip.MustParseAddr("192.168.0.2")) }()
	<-started
	p.mu.Lock()
	p.report.ProxyPort = 0
	p.report.Networks = nil
	p.mu.Unlock()
	close(release)
	if port := <-result; port != 0 {
		t.Fatal("published stale port after disabling it")
	}
}

func TestAccessPolicyLocalOwnerOnly(t *testing.T) {
	h := &host{ctx: t.Context(), options: Options{policy: &policyStore{report: AccessReport{Service: true, AccessPolicy: AccessPolicy{Mode: "strict"}}}, serviceMode: true}, invite: pairing.Invite{Token: "owner"}}
	for _, tc := range []struct {
		ip, token, forwarded string
		status               int
	}{
		{"192.168.0.2", "owner", "", 200}, {"192.168.0.3", "owner", "", 403}, {"192.168.0.2", "other", "", 403}, {"192.168.0.2", "owner", "192.168.0.3", 403},
	} {
		r := httptest.NewRequest("GET", "/local-access", nil)
		r.RemoteAddr = tc.ip + ":42000"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.168.0.2"), Port: 48731}))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("X-Forwarded-For", tc.forwarded)
		w := httptest.NewRecorder()
		h.localServicePolicy(w, r)
		if w.Code != tc.status {
			t.Fatalf("status %d want %d", w.Code, tc.status)
		}
	}
}

func TestAccessPolicyWorkerRestriction(t *testing.T) {
	deny := make(chan bool, 1)
	broker := &desktopBroker{check: func() error { return nil }, confirm: func(context.Context, ApprovalRequest) error { return nil },
		serve: func(ctx context.Context, _, _ netip.Addr, _ chan<- pairing.Invite, _ func()) error {
			denied, _ := ctx.Value(interactiveDenyFilesKey{}).(bool)
			deny <- denied
			return context.Canceled
		}}
	h := &host{ctx: t.Context(), invite: pairing.Invite{Address: netip.MustParseAddrPort("192.168.1.1:48731")}, options: Options{
		policy:      &policyStore{report: AccessReport{Service: true, AccessPolicy: AccessPolicy{Mode: "strict", DenyFiles: true}}},
		interactive: broker, serviceMode: true, requireInvite: true, isDirectLAN: func(_, _ netip.Addr) bool { return true },
	}}
	r := httptest.NewRequest("POST", "/request", strings.NewReader(`{"name":"viewer"}`))
	r.RemoteAddr = "192.168.1.2:43000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(interactiveHeader, "1")
	h.requestApproval(httptest.NewRecorder(), r)
	select {
	case denied := <-deny:
		if !denied {
			t.Fatal("worker lost denial")
		}
	default:
		t.Fatal("file denial blocked ordinary interactive approval")
	}
}
