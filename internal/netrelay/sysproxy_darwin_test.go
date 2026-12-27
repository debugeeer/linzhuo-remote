package netrelay

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Exercise the journal with synthetic SCPreferences read-backs only.
type macSnapshotProxy struct {
	nativeProxy
	current         string
	editBeforeWrite string
}

func (m *macSnapshotProxy) plan(r proxyRequest) ([]proxyEntry, error) {
	return macProxyPlan("test", m.current, r.Address)
}
func (m *macSnapshotProxy) read(string) (string, error) { return m.current, nil }
func (m *macSnapshotProxy) write(_, expected, raw string) error {
	if m.editBeforeWrite != "" {
		m.current, m.editBeforeWrite = m.editBeforeWrite, ""
	}
	if err := m.compare(expected, m.current); err != nil {
		return err
	}
	m.current = raw
	if raw == proxyJSON(macProxyValues(testProxyEndpoint)) {
		m.current = proxyJSON(macSerializedSettings())
	}
	return nil
}
func (*macSnapshotProxy) confirm(proxyRequest, []proxyEntry) error         { return nil }
func (*macSnapshotProxy) conflicts([]proxyEntry, string) ([]string, error) { return nil, nil }

func macSerializedSettings() map[string]any {
	got := macProxyValues(testProxyEndpoint)
	got["HTTPEnable"] = true
	got["HTTPSPort"] = "48745"
	got["ExcludeSimpleHostnames"] = "1"
	got["ProxyAutoDiscoveryEnable"] = false
	delete(got, "ProxyAutoConfigEnable")
	delete(got, "SOCKSEnable")
	slices.Reverse(got["ExceptionsList"].([]string))
	return got
}

func TestSystemProxyMacEquivalentReadBack(t *testing.T) {
	original := proxyJSON(map[string]any{"ProxyAutoConfigEnable": true, "HTTPEnable": false, "ExceptionsList": []string{"*.example.invalid"}})
	backend := &macSnapshotProxy{current: original}
	p := NewSystemProxy(t.TempDir())
	p.backend = backend
	t.Cleanup(p.release)
	if err := p.Apply(testProxyEndpoint, true, false, false); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(); err != nil {
		t.Fatal(err)
	}
	if err := p.Suspend(); err != nil || backend.current != original {
		t.Fatal("lost original snapshot", backend.current, err)
	}
	if err := p.Resume(); err != nil {
		t.Fatal(err)
	}
	user := macSerializedSettings()
	user["HTTPSProxy"] = "edited.invalid"
	backend.current = proxyJSON(user)
	if err := p.Check(); !errors.Is(err, errProxyChanged) {
		t.Fatal("missed external edit", err)
	}
	if err := p.Restore(); err != nil {
		t.Fatal(err)
	}
	want := proxyJSON(map[string]any{"ProxyAutoConfigEnable": true, "HTTPEnable": false, "ExceptionsList": []string{"*.example.invalid"},
		"HTTPSEnable": 1, "HTTPSPort": "48745", "HTTPSProxy": "edited.invalid"})
	if backend.current != want {
		t.Fatalf("restore changed user fields or kept owned fields: %s, want %s", backend.current, want)
	}
}

func TestSystemProxyMacChangeCategories(t *testing.T) {
	p := &nativeProxy{}
	want := proxyJSON(macProxyValues(testProxyEndpoint))
	for _, tt := range []struct {
		key, kind string
		value     any
	}{
		{"HTTPProxy", "http", "private.invalid"},
		{"HTTPPort", "http", "048745"},
		{"HTTPEnable", "http", false},
		{"HTTPSPort", "https", 8443},
		{"SOCKSEnable", "socks", true},
		{"ProxyAutoConfigEnable", "pac", 1},
		{"ProxyAutoDiscoveryEnable", "auto-detect", "invalid"},
		{"ExceptionsList", "bypass", []string{"*.private.invalid"}},
		{"ExcludeSimpleHostnames", "bypass", false},
	} {
		got := macSerializedSettings()
		got[tt.key] = tt.value
		err := p.compare(want, proxyJSON(got))
		var change *proxyChangeError
		if !errors.As(err, &change) || !errors.Is(err, errProxyChanged) || change.code != tt.kind || strings.Contains(err.Error(), "private.invalid") {
			t.Fatalf("%s: unexpected change receipt %v", tt.key, err)
		}
	}
	got := macSerializedSettings()
	got["FTPPassive"] = 1
	got["SomeOtherSetting"] = "private.invalid"
	subset, err := macProxySubset(got)
	if err != nil || p.compare(want, subset) != nil {
		t.Fatal("unrelated service metadata marked as an external edit")
	}
}

func TestSystemProxyMacEditDuringAuthorization(t *testing.T) {
	external := proxyJSON(macProxyValues(testProxyEndpoint))
	backend := &macSnapshotProxy{current: "{}", editBeforeWrite: external}
	p := NewSystemProxy(t.TempDir())
	p.backend = backend
	t.Cleanup(p.release)
	if err := p.Apply(testProxyEndpoint, true, false, false); !errors.Is(err, errProxyChanged) {
		t.Fatal("expected conflict under preference lock", err)
	}
	if backend.current != external {
		t.Fatal("rolled back a setting written by another app")
	}
}

func TestSystemProxyMacInactiveSOCKS(t *testing.T) {
	backend := &macSnapshotProxy{current: `{"SOCKSEnable":1,"SOCKSProxy":"old.invalid","SOCKSPort":1000}`}
	p := NewSystemProxy(t.TempDir())
	p.backend = backend
	t.Cleanup(p.release)
	if err := p.Apply(testProxyEndpoint, true, false, false); err != nil {
		t.Fatal(err)
	}
	managed := backend.current
	now := macSerializedSettings()
	now["SOCKSProxy"], now["SOCKSPort"] = "new.invalid", 2000
	backend.current = proxyJSON(now)
	if err := p.Check(); err != nil {
		t.Fatalf("dormant SOCKS stopped HTTP(S): %v", err)
	}
	if !errors.Is(p.compare(managed, backend.current), errProxyChanged) {
		t.Fatal("write-time comparison ignored a SOCKS edit")
	}
	now["SOCKSEnable"] = true
	backend.current = proxyJSON(now)
	if !errors.Is(p.Check(), errProxyChanged) {
		t.Fatal("enabled SOCKS was ignored")
	}
	delete(now, "SOCKSEnable")
	backend.current = proxyJSON(now)
	if err := p.Restore(); err != nil || backend.current != `{"SOCKSPort":2000,"SOCKSProxy":"new.invalid"}` {
		t.Fatalf("external SOCKS endpoint overwritten or enabled: %s, %v", backend.current, err)
	}
}

func TestSystemProxyMacPACRestoreGuard(t *testing.T) {
	for _, mode := range []string{"unchanged", "url", "script", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			const url = "https://private.invalid/test.pac?secret"
			const script = "private-script"
			config := map[string]any{"ProxyAutoConfigEnable": 1, "ProxyAutoConfigURLString": url, "ProxyAutoConfigJavaScript": script}
			before, err := macProxySubset(config)
			if err != nil || strings.Contains(before, "private") || strings.Contains(before, "secret") {
				t.Fatal("invalid or unredacted PAC snapshot")
			}
			if mode == "legacy" {
				before = `{"ProxyAutoConfigEnable":1}`
			}
			backend := &macSnapshotProxy{current: before}
			p := NewSystemProxy(t.TempDir())
			p.backend = backend
			t.Cleanup(p.release)
			if err := p.Apply(testProxyEndpoint, true, false, false); err != nil {
				t.Fatal(err)
			}
			for k, v := range macProxyValues(testProxyEndpoint) {
				config[k] = v
			}
			switch mode {
			case "url", "legacy":
				config["ProxyAutoConfigURLString"] = "https://changed.invalid/other.pac"
			case "script":
				config["ProxyAutoConfigJavaScript"] = "changed-script"
			}
			backend.current, err = macProxySubset(config)
			if err != nil {
				t.Fatal(err)
			}
			err = p.Check()
			var change *proxyChangeError
			if mode == "unchanged" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.As(err, &change) || change.code != "pac" || strings.Contains(err.Error(), "private") {
				t.Fatal("missing or unredacted PAC change")
			}
			// Recover from the on-disk journal, as after an interruption.
			p.release()
			if err := p.Recover(); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"ProxyAutoConfigEnable": 0, "ProxyAutoConfigURLString": config["ProxyAutoConfigURLString"], "ProxyAutoConfigJavaScript": config["ProxyAutoConfigJavaScript"]}
			if mode == "unchanged" {
				want["ProxyAutoConfigEnable"] = 1
			}
			expected, err := macProxySubset(want)
			if err != nil || backend.current != expected {
				t.Fatal("incorrect PAC switch or target after recovery")
			}
		})
	}
}

func TestSystemProxyMacMerge(t *testing.T) {
	old := map[string]any{"ProxyAutoConfigEnable": 1, "HTTPEnable": 0}
	managed := macProxyValues(testProxyEndpoint)
	if managed["SOCKSEnable"] != 0 || managed["SOCKSProxy"] != nil || managed["SOCKSPort"] != nil {
		t.Fatal("HTTP proxy used as SOCKS")
	}
	now := macProxyValues(testProxyEndpoint)
	now["HTTPProxy"] = "example.invalid"
	entry := proxyEntry{Before: proxyJSON(old), After: proxyJSON(managed)}
	result, err := (&nativeProxy{}).mergeRestore(entry, proxyJSON(now))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if json.Unmarshal([]byte(result), &fields) != nil || fields["HTTPProxy"] != "example.invalid" || fields["HTTPEnable"] != float64(1) || fields["HTTPPort"] != float64(48745) {
		t.Fatal("edited HTTP proxy was not preserved")
	}
	if fields["ProxyAutoConfigEnable"] != float64(1) || fields["SOCKSProxy"] != nil || fields["HTTPSProxy"] != nil {
		t.Fatal("prior PAC configuration was not restored")
	}
}

func TestSystemProxyMacRestoreProtocolGroups(t *testing.T) {
	old := map[string]any{"HTTPEnable": 0, "HTTPProxy": "old.invalid", "HTTPPort": 7777, "ProxyAutoConfigEnable": 1}
	for _, changed := range []string{"", "HTTPProxy", "HTTPPort", "HTTPEnable", "SOCKSProxy"} {
		t.Run("edit-"+changed, func(t *testing.T) {
			for i := 0; i < 64; i++ {
				managed := macProxyValues(testProxyEndpoint)
				current := macProxyValues(testProxyEndpoint)
				want := map[string]any{"HTTPEnable": 0, "HTTPProxy": "old.invalid", "HTTPPort": 7777, "ProxyAutoConfigEnable": 1}
				if changed != "" {
					current[changed] = map[string]any{"HTTPProxy": "custom.invalid", "HTTPPort": 5678, "HTTPEnable": 0, "SOCKSProxy": "changed.invalid"}[changed]
					prefix := "HTTP"
					if changed == "SOCKSProxy" {
						prefix = "SOCKS"
					}
					for _, suffix := range []string{"Enable", "Proxy", "Port"} {
						if v, ok := current[prefix+suffix]; ok {
							want[prefix+suffix] = v
						}
					}
				}
				got, err := (&nativeProxy{}).mergeRestore(proxyEntry{Before: proxyJSON(old), After: proxyJSON(managed)}, proxyJSON(current))
				if err != nil || got != proxyJSON(want) {
					t.Fatalf("restore = %s, %v, want %s", got, err, proxyJSON(want))
				}
			}
		})
	}
}

func TestSystemProxyMacRejectCredentials(t *testing.T) {
	if _, err := macProxySubset(map[string]any{"HTTPUser": "someone"}); err == nil {
		t.Fatal("accepted credentials")
	}
}

func TestSystemProxyMacConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, before, label string
		err                 error
	}{
		{"inactive", `{"HTTPEnable":0,"HTTPProxy":"127.0.0.1","HTTPPort":48745}`, "", nil},
		{"all modes", `{"HTTPEnable":1,"HTTPProxy":"private.invalid","HTTPPort":48745,"SOCKSEnable":true,"ProxyAutoConfigEnable":1,"ProxyAutoDiscoveryEnable":true}`, "手动代理、自动配置脚本（PAC）、自动检测代理", nil},
		{"PAC", `{"ProxyAutoConfigEnable":1,"HTTPSProxy":"localhost","HTTPSPort":48745}`, "自动配置脚本（PAC）", nil},
		{"different port", `{"HTTPEnable":1,"HTTPProxy":"127.0.0.1","HTTPPort":7890}`, "手动代理", nil},
		{"same port", `{"HTTPEnable":1,"SOCKSEnable":1,"SOCKSProxy":"127.0.0.1","SOCKSPort":48745}`, "手动代理", nil},
		{"localhost", `{"HTTPSEnable":true,"HTTPSProxy":"LocalHost.","HTTPSPort":"48745"}`, "手动代理", nil},
		{"invalid", "null", "", errProxySnapshot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (&nativeProxy{}).conflicts([]proxyEntry{{Before: tc.before}}, testProxyEndpoint)
			if err != tc.err || strings.Join(got, "、") != tc.label {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}
