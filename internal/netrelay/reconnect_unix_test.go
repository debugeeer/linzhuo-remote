//go:build darwin || linux

package netrelay

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelayUnixGrantScopeAndRestore(t *testing.T) {
	f := newRelayManagerCase(t)
	p, fake := proxyFixture(t)
	f.m.proxy = p
	f.cfg.AutoReconnect = true
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	c, grant, err := f.m.Selection()
	if err != nil || grant == "" {
		t.Fatal("missing consent", err)
	}
	if err := f.m.Stop(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, fake)
	c.ReconnectGrant = grant
	f.cfg = c
	f.cfg.Port++
	if !errors.Is(f.start(), ErrReconnectChanged) || f.probes != 1 {
		t.Fatal("edited startup address was probed")
	}
	f.cfg = c
	f.nets[0].ID = strings.Repeat("d", 64)
	if !errors.Is(f.start(), ErrReconnectWaiting) || f.probes != 1 {
		t.Fatal("cross-network reconnect")
	}
	f.nets[0].ID = c.Network
	fake.values["mode"] = "other"
	if !errors.Is(f.start(), ErrReconnectChanged) || fake.values["mode"] != "other" {
		t.Fatal("overwrote system edit")
	}
	fake.values["mode"] = "pac"
	if err := f.start(); err != nil || f.status().Config.ReconnectGrant != "" {
		t.Fatal("valid reconnect failed", err)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, fake)
	path := filepath.Join(p.dir, "netrelay-reconnect.key")
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.start(), ErrReconnectChanged) {
		t.Fatal("insecure key accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.start(), ErrReconnectChanged) {
		t.Fatal("missing key accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("startup created key")
	}
}
