package netrelay

import (
	"os"
	"strings"
	"testing"
)

func TestSystemProxyEnvironmentFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := NewSystemProxy(t.TempDir())
	defer p.release()
	if err := p.Apply(testProxyEndpoint, false, true, false); err != nil {
		t.Fatal(err)
	}
	path, err := linuxEnvPath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "http_proxy=http://"+testProxyEndpoint+"\n") {
		t.Fatal("missing lower-case HTTP proxy")
	}
	if err = p.Suspend(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owned file was not removed")
	}
	if err = p.Resume(); err != nil {
		t.Fatal(err)
	}
	// A user-supplied replacement must survive shutdown and block a new lease.
	if err = os.WriteFile(path, []byte("HTTPS_PROXY=http://unrelated:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = p.Restore(); err != nil {
		t.Fatal(err)
	}
	if err = p.Apply(testProxyEndpoint, false, true, false); err == nil {
		t.Fatal("accepted an existing file")
	}
	if data, err = os.ReadFile(path); err != nil || string(data) != "HTTPS_PROXY=http://unrelated:8080\n" {
		t.Fatal("modified a user file")
	}
}
func TestSystemProxyLinuxUntrustedKey(t *testing.T) {
	for _, bad := range []string{"gnome:unknown", "kde6:unknown", "other:mode", "gnome:http.host\n"} {
		if _, err := desktopProxyOption(bad, nil); err == nil {
			t.Fatal("accepted unknown key")
		}
	}
}

func TestSystemProxyLinuxConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, modeKey, mode, serverKey, server, label string
		err                                           error
	}{
		{"gnome manual", "gnome:mode", "'manual'", "gnome:socks.host", "'private.invalid'", "手动代理", nil},
		{"gnome auto", "gnome:mode", "unset:'auto'", "gnome:socks.host", "'127.0.0.1'", "自动代理", nil},
		{"gnome disabled", "gnome:mode", "unset:'none'", "gnome:socks.host", "'localhost'", "", nil},
		{"gnome port", "gnome:mode", "'manual'", "gnome:socks.host", "unset:'LOCALHOST.'", "手动代理", nil},
		{"kde manual", "kde5:ProxyType", "1", "kde5:httpProxy", "http://127.0.0.1 9999", "手动代理", nil},
		{"kde port", "kde6:ProxyType", "1", "kde6:httpsProxy", "http://localhost 48745", "手动代理", nil},
		{"kde url", "kde5:ProxyType", "1", "kde5:socksProxy", "socks://127.0.0.1:48745", "手动代理", nil},
		{"kde pac", "kde6:ProxyType", "2", "kde6:httpProxy", "localhost:48745", "自动配置脚本（PAC）", nil},
		{"kde wpad", "kde6:ProxyType", "3", "kde6:httpProxy", "", "自动检测代理", nil},
		{"kde env", "kde6:ProxyType", "4", "kde6:httpProxy", "", "代理环境变量", nil},
		{"kde missing", "kde6:ProxyType", kdeMissing, "kde6:httpProxy", "http://localhost 48745", "", nil},
		{"kde unknown", "kde6:ProxyType", "99", "kde6:httpProxy", "", "", errProxyUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := []proxyEntry{{Key: tc.modeKey, Before: tc.mode}, {Key: tc.serverKey, Before: tc.server}}
			if strings.HasPrefix(tc.modeKey, "gnome:") {
				entries = append(entries, proxyEntry{Key: "gnome:socks.port", Before: "unset:48745"})
			}
			got, err := (&nativeProxy{}).conflicts(entries, testProxyEndpoint)
			if err != tc.err || strings.Join(got, "、") != tc.label {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestSystemProxyLinuxHTTPOnly(t *testing.T) {
	for _, desktop := range []string{"gnome", "kde5", "kde6"} {
		entries := linuxDesktopEntries(desktop, testProxyEndpoint)
		for i, e := range entries {
			if strings.Contains(e.Key, "socks") && e.After != "" && e.After != "''" {
				t.Fatal("HTTP proxy used as a SOCKS server")
			}
			entries[i].Before = e.After
		}
		if labels, err := (&nativeProxy{}).conflicts(entries, testProxyEndpoint); err != nil || len(labels) != 0 {
			t.Fatal("reported unchanged settings as a conflict")
		}
	}
}
