package netrelay

import (
	"encoding/json"
	"strings"
	"testing"
)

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
