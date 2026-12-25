package netrelay

import (
	"encoding/json"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

func TestSystemProxyNativeLayout(t *testing.T) {
	optionSize, listSize := uintptr(12), uintptr(20)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		optionSize, listSize = 16, 32
	}
	if unsafe.Sizeof(inetOption{}) != optionSize || unsafe.Sizeof(inetList{}) != listSize {
		t.Fatal("INTERNET_PER_CONN_OPTION or option list has wrong alignment")
	}
}
func TestSystemProxyWinHTTPVerification(t *testing.T) {
	good := []byte("当前设置：\r\n" + `{"ProxyIsEnabled":true,"PerUserProxySettings":true,"Proxy":"192.168.1.6:48745","AutoDetect":false}`)
	if err := verifyUserWinHTTP(good, testProxyEndpoint); err != nil {
		t.Fatal(err)
	}
	wide := []byte{0xff, 0xfe}
	for _, r := range string(good) {
		wide = append(wide, byte(r), byte(r>>8))
	}
	if err := verifyUserWinHTTP(wide, testProxyEndpoint); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"unsupported", `{"ProxyIsEnabled":true,"PerUserProxySettings":false,"Proxy":"127.0.0.1:48745"}`, `{"ProxyIsEnabled":true,"PerUserProxySettings":true,"Proxy":"127.0.0.1:12345"}`} {
		if err := verifyUserWinHTTP([]byte(bad), testProxyEndpoint); err == nil {
			t.Fatal("invalid WinHTTP state accepted")
		}
	}
}

func TestSystemProxyWinInetMerge(t *testing.T) {
	n := nativeProxy{}
	orig := inetSetting{Flags: 13, PAC: "https://pac.invalid/start", Bypass: "orig", Server: "original:8080"}
	after := inetSetting{Flags: 3, Bypass: proxyBypassWindows(), Server: testProxyEndpoint}
	e := proxyEntry{Key: "wininet", Before: proxyJSON(orig), After: proxyJSON(after)}
	current := after
	current.Bypass = "edited"
	out, err := n.mergeRestore(e, proxyJSON(current))
	if err != nil {
		t.Fatal(err)
	}
	var got inetSetting
	orig.Bypass = "edited"
	if json.Unmarshal([]byte(out), &got) != nil || got != orig {
		t.Fatalf("incorrect merge: %+v", got)
	}
	current.Server = "new:8080"
	if out, err = n.mergeRestore(e, proxyJSON(current)); err != nil || out != proxyJSON(current) {
		t.Fatal("external proxy overwritten")
	}
}

func TestSystemProxyWindowsConflicts(t *testing.T) {
	n := nativeProxy{}
	settings := func(v inetSetting) proxyEntry {
		return proxyEntry{Key: "wininet", Before: proxyJSON(v)}
	}
	env := func(k, value string) proxyEntry {
		return proxyEntry{Key: k, Before: proxyJSON(proxyEnvValue{registry.SZ, value})}
	}
	// Disabled entries are retained by WinINet and may name the gateway.
	stale := inetSetting{Flags: 1, Server: testProxyEndpoint, PAC: "http://localhost:48745/config.pac"}
	entries := []proxyEntry{settings(stale), {Key: "ALL_PROXY"}, env("HTTPS_PROXY", "")}
	if got, err := n.conflicts(entries, testProxyEndpoint); err != nil || len(got) != 0 {
		t.Fatalf("disabled settings reported as active: %v %v", got, err)
	}
	stale.Flags = 9
	if got, err := n.conflicts([]proxyEntry{settings(stale)}, testProxyEndpoint); err != nil || !slices.Equal(got, []string{"自动检测代理"}) {
		t.Fatalf("automatic detection: %v %v", got, err)
	}
	active := inetSetting{Flags: 15, Server: "http=corp.invalid:8080;https=localhost:7890", PAC: "https://pac.invalid/start?target=127.0.0.1:48745"}
	entries = []proxyEntry{
		settings(active), env("HTTP_PROXY", "http://user:pass@proxy.invalid:3128"),
		env("HTTPS_PROXY", "localhost:7890"), env("NO_PROXY", testProxyEndpoint),
	}
	want := []string{"手动代理", "自动配置脚本（PAC）", "自动检测代理", "代理环境变量"}
	if got, err := n.conflicts(entries, testProxyEndpoint); err != nil || !slices.Equal(got, want) {
		t.Fatalf("unexpected conflict labels: %q %v", got, err)
	}
	for _, e := range []proxyEntry{
		settings(inetSetting{Flags: 3, Server: testProxyEndpoint}),
		settings(inetSetting{Flags: 3, Server: "http=proxy.invalid:8080;https=LOCALHOST.:48745"}),
		settings(inetSetting{Flags: 3, Server: "socks=socks5://user:pass@[::1]:48745"}),
		settings(inetSetting{Flags: 5, PAC: stale.PAC}),
		env("HTTP_PROXY", "http://user:pass@localhost:48745/"),
		env("ALL_PROXY", "socks5://[::ffff:127.0.0.1]:48745"),
	} {
		if labels, err := n.conflicts([]proxyEntry{e}, testProxyEndpoint); err != nil || len(labels) == 0 {
			t.Fatalf("expected confirmation, not a port collision for %s: %v", e.Key, err)
		}
	}
	for _, key := range []string{"wininet", "HTTP_PROXY"} {
		if _, err := n.conflicts([]proxyEntry{{Key: key, Before: "{"}}, testProxyEndpoint); err != errProxySnapshot {
			t.Fatalf("accepted malformed %s setting", key)
		}
	}
}

func TestSystemProxyWindowsLegacyEditedGateway(t *testing.T) {
	const gateway = "127.0.0.1:48745"
	n := nativeProxy{}
	after := inetSetting{Flags: 3, Server: gateway}
	e := proxyEntry{Key: "wininet", Before: proxyJSON(inetSetting{Flags: 1}), After: proxyJSON(after)}
	for _, v := range []inetSetting{
		{Flags: 3, Server: "http=other.invalid:8080;https=localhost:48745"},
		{Flags: 5, Server: gateway, PAC: "http://127.0.0.1:48745/proxy.pac"},
	} {
		if _, err := n.mergeRestore(e, proxyJSON(v)); err != errProxyRestore {
			t.Fatalf("allowed a managed port to be abandoned: %v", err)
		}
	}
	for _, v := range []inetSetting{
		{Flags: 3, Server: "http=proxy.invalid:48745;https=localhost:7890"},
		{Flags: 1, Server: "localhost:48745"},
		{Flags: 3, Server: "127.0.0.1:48745@proxy.invalid:7890"},
	} {
		current := proxyJSON(v)
		if got, err := n.mergeRestore(e, current); err != nil || got != current {
			t.Fatalf("external proxy should be preserved: %v", err)
		}
	}
	env := func(value string) string { return proxyJSON(proxyEnvValue{registry.SZ, value}) }
	e = proxyEntry{Key: "HTTP_PROXY", After: env("http://" + gateway)}
	if _, err := n.mergeRestore(e, env("socks5://localhost:48745")); err != errProxyRestore {
		t.Fatalf("missed environment reference to gateway: %v", err)
	}
	for _, current := range []string{"", env("http://localhost:7890")} {
		if got, err := n.mergeRestore(e, current); err != nil || got != current {
			t.Fatalf("external environment value should be preserved: %v", err)
		}
	}
}

func TestSystemProxyWindowsCurrentLANProxy(t *testing.T) {
	for _, raw := range []string{testProxyEndpoint, "http://" + testProxyEndpoint, "http=" + testProxyEndpoint + ";https=" + testProxyEndpoint, "HTTPS=" + testProxyEndpoint + "; HTTP=" + testProxyEndpoint + ";"} {
		v := inetSetting{Flags: inetDirect | inetManual, Server: raw, Bypass: "custom", PAC: "https://disabled.invalid"}
		if ep := configuredLANProxy(v); ep.String() != testProxyEndpoint {
			t.Fatalf("LAN proxy was not detected for %s", raw)
		}
		entry := windowsProxyPlan(v, testProxyEndpoint)
		labels, err := (&nativeProxy{}).conflicts([]proxyEntry{entry}, testProxyEndpoint)
		if err != nil || len(labels) != 0 || entry.Before != entry.After {
			t.Fatal("matching proxy settings should be left intact")
		}
	}
	for _, raw := range []string{"", "http=" + testProxyEndpoint, "https=" + testProxyEndpoint + ";http=192.168.1.7:7890", "socks=" + testProxyEndpoint, "socks5://" + testProxyEndpoint, "https://" + testProxyEndpoint, "http://user:pass@" + testProxyEndpoint, testProxyEndpoint + "/script.pac", "192.168.1.6:48731", "127.0.0.1:7890", "8.8.8.8:7890", "proxy.example:7890"} {
		if configuredLANProxy(inetSetting{Flags: inetManual, Server: raw}).IsValid() {
			t.Fatal("accepted ambiguous, unsafe or non-LAN proxy")
		}
	}
	for _, flags := range []uint32{inetDirect, inetManual | inetPAC, inetManual | inetAutoDetect} {
		if configuredLANProxy(inetSetting{Flags: flags, Server: testProxyEndpoint}).IsValid() {
			t.Fatal("accepted disabled or automatic proxy")
		}
	}
}

func TestSystemProxyWindowsEditedLANPort(t *testing.T) {
	current := proxyJSON(inetSetting{Flags: inetManual, Server: "127.0.0.1:48745"})
	e := windowsProxyPlan(inetSetting{Flags: inetDirect}, testProxyEndpoint)
	if got, err := (&nativeProxy{}).mergeRestore(e, current); err != nil || got != current {
		t.Fatal("mistook an external loopback proxy for a managed LAN port")
	}
}
