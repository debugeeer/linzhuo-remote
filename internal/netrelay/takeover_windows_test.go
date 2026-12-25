package netrelay

import (
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows/registry"
	"os"
	"strings"
	"testing"
)

// Actual planner, DPAPI protection and lease, but no OS proxy/registry writes.
type modelWindows struct{ *fakeProxySettings }

func (f modelWindows) plan(r proxyRequest) ([]proxyEntry, error) {
	var x inetSetting
	if err := json.Unmarshal([]byte(f.values["wininet"]), &x); err != nil {
		return nil, err
	}
	env, _ := windowsNoProxyPlan(f.values["NO_PROXY"])
	return []proxyEntry{windowsProxyPlan(x, r.Address),
		{Key: "HTTP_PROXY", After: proxyJSON(proxyEnvValue{registry.SZ, "http://" + r.Address})}, env}, nil
}
func (f modelWindows) conflicts(e []proxyEntry, addr string) ([]string, error) {
	return (&nativeProxy{}).conflicts(e, addr)
}
func takeoverFixture(t *testing.T) (*relayManagerCase, *SystemProxy, *fakeProxySettings) {
	f := newRelayManagerCase(t)
	p, fake := proxyFixture(t)
	f.m.proxy = p
	target := f.cfg.endpoint().String()
	fake.values = map[string]string{
		"wininet":    proxyJSON(inetSetting{Flags: inetManual | inetDirect, Server: target, Bypass: "private.example"}),
		"HTTP_PROXY": proxyJSON(proxyEnvValue{registry.SZ, "http://" + target}),
		"NO_PROXY":   proxyJSON(proxyEnvValue{registry.EXPAND_SZ, "internal.example,%MY_DOMAIN%"}),
	}
	p.backend = modelWindows{fake}
	f.cfg.AutoReconnect, f.cfg.Environment, f.cfg.Adopt = true, true, true
	return f, p, fake
}
func consentAdoption(t *testing.T, f *relayManagerCase) {
	t.Helper()
	var ask *ProxyConflict
	if err := f.start(); !errors.As(err, &ask) || !ask.Adoption || len(ask.AdoptedKeys) != 2 || f.m.Active() {
		t.Fatalf("expected scoped confirmation, got %v", err)
	}
	f.cfg.Confirmation = ask.Token
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
}
func TestRelayAdoptReconnectBackup(t *testing.T) {
	f, p, fake := takeoverFixture(t)
	before := proxyJSON(fake.values)
	consentAdoption(t, f)
	if !p.hasBackup() || p.systemSource() != "adopted" || !strings.Contains(fake.values["NO_PROXY"], "internal.example,%MY_DOMAIN%,localhost") {
		t.Fatal("lost old exceptions or backup")
	}
	data, err := os.ReadFile(p.backupPath())
	if err != nil || strings.Contains(string(data), f.cfg.Host) {
		t.Fatal("unprotected backup")
	}
	if f.m.RestoreBackup() == nil {
		t.Fatal("restored during active lease")
	}
	cfg, grant, err := f.m.Selection()
	if err != nil || grant == "" || cfg.Network != f.nets[0].ID || cfg.Confirmation != "" || cfg.Adopt {
		t.Fatalf("invalid grant %v", err)
	}
	if err := p.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := p.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	var disconnected inetSetting
	if json.Unmarshal([]byte(fake.values["wininet"]), &disconnected) != nil || disconnected.Flags != inetDirect || disconnected.Server != "" || disconnected.Bypass != "private.example" || fake.values["HTTP_PROXY"] != "" {
		t.Fatal("same-address settings not released")
	}
	base := proxyJSON(fake.values)
	cfg.ReconnectGrant = grant
	f.cfg = cfg
	f.devices[0].ID = strings.Repeat("c", 64)
	if !errors.Is(f.start(), ErrReconnectWaiting) {
		t.Fatal("trusted another device")
	}
	f.devices[0].ID = cfg.DeviceID
	f.nets[0].ID = strings.Repeat("d", 64)
	if !errors.Is(f.start(), ErrReconnectWaiting) {
		t.Fatal("connected in another LAN")
	}
	f.nets[0].ID = cfg.Network
	f.cfg.Environment = false
	if !errors.Is(f.start(), ErrReconnectChanged) {
		t.Fatal("scope drift not detected")
	}
	f.cfg = cfg
	fake.values["HTTP_PROXY"] = proxyJSON(proxyEnvValue{registry.SZ, "http://127.0.0.1:8888"})
	if !errors.Is(f.start(), ErrReconnectChanged) || f.m.RestoreBackup() == nil {
		t.Fatal("silently overwrote an edit")
	}
	fake.values["HTTP_PROXY"] = ""
	if err := f.start(); err != nil {
		t.Fatal("automatic reconnect", err)
	}
	if !f.status().Online || f.status().Config.ReconnectGrant != "" || f.status().Verification != "ok" {
		t.Fatal("reconnect not verified or receipt exposed")
	}
	if !strings.Contains(fake.values["wininet"], "private.example") {
		t.Fatal("reconnect lost user's bypass rules")
	}
	if err := f.m.Stop(); err != nil || base != proxyJSON(fake.values) {
		t.Fatal("new baseline was lost", err)
	}
	if err := f.m.RestoreBackup(); err != nil || p.hasBackup() || before != proxyJSON(fake.values) {
		t.Fatal("restore did not exactly round-trip", err)
	}
}
func TestRelayAdoptionFailureAndRecovery(t *testing.T) {
	for _, which := range []string{"abort", "failure", "crash", "expired", "scope"} {
		t.Run(which, func(t *testing.T) {
			f, p, fake := takeoverFixture(t)
			before := proxyJSON(fake.values)
			var ask *ProxyConflict
			if err := f.start(); !errors.As(err, &ask) || !ask.Adoption {
				t.Fatal(err)
			}
			f.cfg.Confirmation = ask.Token
			switch which {
			case "abort":
				if err := f.start(); err != nil {
					t.Fatal(err)
				}
				if err := f.m.AbortStart(); err != nil {
					t.Fatal(err)
				}
			case "crash":
				if err := f.start(); err != nil {
					t.Fatal(err)
				}
				p.release()
				q := NewSystemProxy(p.dir)
				q.backend = p.backend
				if err := q.Recover(); err != nil {
					t.Fatal(err)
				}
				if fake.values["HTTP_PROXY"] != "" || !q.hasBackup() {
					t.Fatal("crash recovery revived retired proxy")
				}
				return
			case "failure":
				fake.onWrite = func(k, v string) error { return errors.New("denied") }
				if f.start() == nil {
					t.Fatal("write error ignored")
				}
			case "expired":
				p.pending = nil
				if f.start() == nil {
					t.Fatal("expired consent reused")
				}
			case "scope":
				f.cfg.Adopt = false
				if f.start() == nil {
					t.Fatal("consent reused across actions")
				}
			}
			if p.hasBackup() || before != proxyJSON(fake.values) {
				t.Fatal("failed activation changed settings")
			}
		})
	}
}

func TestRelayUserWinHTTPAndMachineBoundary(t *testing.T) {
	e := windowsProxyPlan(inetSetting{Flags: inetDirect}, testProxyEndpoint)
	cfg, err := userHTTPSettings(e, testProxyEndpoint)
	if err != nil || !strings.Contains(cfg, testProxyEndpoint) || strings.Contains(cfg, "machine") {
		t.Fatal("invalid user-only payload")
	}
	if _, err := userHTTPSettings(e, "127.0.0.1:7890"); err == nil {
		t.Fatal("invalid target")
	}
	f := newRelayManagerCase(t)
	addr := f.cfg.endpoint().String()
	if f.m.CheckMachineAction("sync", addr, f.cfg, f.nets) == nil {
		t.Fatal("inactive sync")
	}
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	if f.m.CheckMachineAction("sync", addr, f.cfg, f.nets) != nil || f.m.CheckMachineAction("sync", "192.168.13.71:7890", f.cfg, f.nets) == nil || f.m.CheckMachineAction("clear", "192.168.13.71:7890", f.cfg, f.nets) == nil {
		t.Fatal("machine action was not bound to the selection")
	}
	f.proxy.checkErr = errProxyChanged
	if f.m.CheckMachineAction("sync", addr, f.cfg, f.nets) == nil {
		t.Fatal("unverified sync")
	}
}
