package netrelay

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

const legacyTestAddress = "192.168.1.6:7890"

func TestLegacyWindowsManualBaseline(t *testing.T) {
	const addr = legacyTestAddress
	direct := inetSetting{Flags: inetDirect, Bypass: "intra;*.example;<local>", PAC: "https://disabled.invalid/pac"}
	for _, server := range []string{addr, "http://" + addr, "HTTPS=" + addr + "; HTTP=" + addr + ";"} {
		manual := direct
		manual.Flags |= inetManual
		manual.Server = server
		entry := windowsProxyPlan(manual, addr)
		value, ok := legacyBaseline(entry, addr)
		if !ok || value != proxyJSON(direct) || entry.Before != entry.After {
			t.Errorf("matching manual endpoint should retain disabled PAC and exceptions: %q", server)
		}
		// A third-party change to the exceptions during the lease survives
		// release even when the original server used a protocol list.
		entry.Before = value
		manual.Bypass = "edited"
		want := direct
		want.Bypass = manual.Bypass
		merged, err := (&nativeProxy{}).mergeRestore(entry, proxyJSON(manual))
		if err != nil || merged != proxyJSON(want) {
			t.Errorf("failed to preserve a later edit for %q: %v", server, err)
		}
	}
	for _, v := range []inetSetting{
		{Flags: inetDirect, Server: addr},
		{Flags: inetManual | inetPAC, Server: addr, PAC: "http://pac.invalid"},
		{Flags: inetManual | inetAutoDetect, Server: addr},
		{Flags: inetManual | 0x80, Server: addr},
		{Flags: inetManual, Server: "http=" + addr + ";https=192.168.1.7:7890"},
		{Flags: inetManual, Server: "http=" + addr},
		{Flags: inetManual, Server: "http://test:secret@" + addr},
		{Flags: inetManual, Server: "192.168.1.6:7891"},
	} {
		entry := windowsProxyPlan(v, addr)
		if value, ok := legacyBaseline(entry, addr); ok || value != entry.Before {
			t.Error("nonmatching or automatic WinINet configuration would be cleared")
		}
	}
}

func TestLegacyWindowsEnvironmentBaseline(t *testing.T) {
	const addr = legacyTestAddress
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		for _, raw := range []string{addr, "http://" + addr, " HTTP://" + addr + "/ "} {
			entry := proxyEntry{Key: key, Before: proxyJSON(proxyEnvValue{registry.EXPAND_SZ, raw})}
			if value, ok := legacyBaseline(entry, addr); !ok || value != "" {
				t.Errorf("expected %s to be removed after explicit takeover", key)
			}
		}
	}
	env := func(value string) string { return proxyJSON(proxyEnvValue{registry.SZ, value}) }
	for _, entry := range []proxyEntry{
		{Key: "NO_PROXY", Before: env(addr)},
		{Key: "PATH", Before: env(addr)},
		{Key: "wininet", Before: "{"},
		{Key: "ALL_PROXY", Before: ""},
		{Key: "ALL_PROXY", Before: proxyJSON(proxyEnvValue{registry.DWORD, addr})},
		{Key: "ALL_PROXY", Before: env("socks5://" + addr)},
		{Key: "HTTPS_PROXY", Before: env("https://" + addr)},
		{Key: "HTTP_PROXY", Before: env("http://test:secret@" + addr)},
		{Key: "HTTP_PROXY", Before: env("http://" + addr + "/path")},
		{Key: "HTTP_PROXY", Before: env("http://" + addr + "?query")},
		{Key: "HTTP_PROXY", Before: env("http://" + addr + ";http://other:7890")},
		{Key: "HTTP_PROXY", Before: env("http://192.168.1.6:7891")},
		{Key: "HTTP_PROXY", Before: env("%PROXY%")},
	} {
		if value, ok := legacyBaseline(entry, addr); ok || value != entry.Before {
			t.Errorf("unexpected takeover of %s", entry.Key)
		}
	}
	for _, endpoint := range []string{"", "127.0.0.1:7890", "8.8.8.8:7890", "192.168.1.6:48731"} {
		entry := proxyEntry{Key: "HTTP_PROXY", Before: env(endpoint)}
		if value, ok := legacyBaseline(entry, endpoint); ok || value != entry.Before {
			t.Error("invalid target was accepted")
		}
	}
}

func TestWindowsNoProxyPlan(t *testing.T) {
	env := func(kind uint32, value string) string { return proxyJSON(proxyEnvValue{kind, value}) }
	for _, tc := range []struct{ before, after string }{
		{"", env(registry.SZ, proxyNoProxy)},
		{env(registry.SZ, ""), env(registry.SZ, proxyNoProxy)},
		{env(registry.SZ, "*"), env(registry.SZ, "*")},
		{env(registry.SZ, "custom,"), env(registry.SZ, "custom,"+proxyNoProxy)},
		{env(registry.EXPAND_SZ, "%INTRANET%, LOCALHOST, .LOCAL"),
			env(registry.EXPAND_SZ, "%INTRANET%, LOCALHOST, .LOCAL,127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16")},
	} {
		got, err := windowsNoProxyPlan(tc.before)
		if err != nil || got.Key != "NO_PROXY" || got.Before != tc.before || got.After != tc.after {
			t.Errorf("incorrect NO_PROXY merge: %+v, %v", got, err)
		}
		again, err := windowsNoProxyPlan(got.After)
		if err != nil || again.After != got.After {
			t.Fatal("repeated merge changed NO_PROXY")
		}
	}
	for _, invalid := range []string{"{", "null", env(registry.DWORD, "custom")} {
		if _, err := windowsNoProxyPlan(invalid); err != errProxySnapshot {
			t.Error("invalid registry value was accepted")
		}
	}
}
