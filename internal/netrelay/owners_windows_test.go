package netrelay

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestParseLocalProxy(t *testing.T) {
	for raw, want := range map[string]localProxyTarget{
		"LOCALHOST:7890": {port: 7890},
		"http=127.0.0.1:8080;https=127.0.0.1:8080;": {netip.MustParseAddr("127.0.0.1"), 8080},
		"http://[::1]:45678":                        {netip.IPv6Loopback(), 45678},
		"192.168.1.6:7890":                          {},
		"eagle:7890":                                {},
		"localhost.example.com:1080":                {},
		"http=localhost:8080;https=localhost:8989":  {},
		"127.0.0.1:0":                               {},
		"127.0.0.1:65536":                           {},
		"http://user:password@127.0.0.1:7890":       {},
	} {
		if got := parseLocalProxy(raw); got != want {
			t.Errorf("%q: got %v, want %v", raw, got, want)
		}
	}
}

func TestProxyListenerPID(t *testing.T) {
	v4 := make([]byte, 4+2*24)
	binary.LittleEndian.PutUint32(v4, 2)
	for i, addr := range [][4]byte{{192, 168, 1, 6}, {127, 0, 0, 1}} {
		row := v4[4+24*i:]
		binary.LittleEndian.PutUint32(row, 2)
		copy(row[4:], addr[:])
		binary.BigEndian.PutUint16(row[8:], 7890)
		binary.LittleEndian.PutUint32(row[20:], uint32(41+i))
	}
	v6 := make([]byte, 4+56)
	v6[0], v6[4+15], v6[4+48], v6[4+52] = 1, 1, 2, 42
	binary.BigEndian.PutUint16(v6[4+20:], 7890)
	lookup := func(server string) uint32 {
		return proxyListenerPID(parseLocalProxy(server), func(family uint32) []byte {
			if family == windows.AF_INET {
				return v4
			}
			return v6
		})
	}
	for _, raw := range []string{"localhost:7890", "127.0.0.1:7890", "[::1]:7890"} {
		if lookup(raw) != 42 {
			t.Errorf("missing match for %s", raw)
		}
	}
	if lookup("localhost:7891") != 0 || lookup("192.168.1.6:7890") != 0 {
		t.Fatal("unrelated endpoint matched")
	}
	v6[4+52] = 43
	if lookup("localhost:7890") != 0 || lookup("[::1]:7890") != 43 {
		t.Fatal("ambiguous localhost owner")
	}
	clear(v4[4+24+4 : 4+24+8])
	if lookup("127.0.0.1:7890") != 42 {
		t.Fatal("missed wildcard listener")
	}
	v4[4+24] = 5
	if lookup("127.0.0.1:7890") != 0 {
		t.Fatal("accepted non-listening socket")
	}
	v6 = v6[:len(v6)-1]
	if lookup("[::1]:7890") != 0 {
		t.Fatal("accepted truncated table")
	}
}

func TestProxyOwnerCache(t *testing.T) {
	var cache proxyOwnerCache
	calls := 0
	load := func(localProxyTarget) string {
		calls++
		return "自写代理.exe"
	}
	now := time.Unix(100, 0)
	target := parseLocalProxy("localhost:5001")
	cache.lookup(target, now, load)
	if cache.lookup(target, now.Add(5*time.Second), load) != "自写代理.exe" || calls != 1 {
		t.Fatal("cache miss")
	}
	cache.lookup(target, now.Add(7*time.Second), load)
	cache.lookup(parseLocalProxy("localhost:5002"), now.Add(8*time.Second), load)
	if calls != 3 {
		t.Fatal("stale result after expiry or endpoint change")
	}
}

func TestProxyDisplayName(t *testing.T) {
	for _, name := range []string{"自写代理.exe", "0dcloud.EXE", "Proxy App (x64).exe"} {
		if proxyDisplayName(name) != name {
			t.Errorf("rejected %q", name)
		}
	}
	for _, raw := range []string{"", "C:\\Private\\proxy.exe", "foo/bar.exe", "proxy.exe --key=secret", "proxy\u202e.exe", "proxy\n.exe"} {
		if proxyDisplayName(raw) != "" {
			t.Fatalf("unsafe name returned for %q", raw)
		}
	}
}
