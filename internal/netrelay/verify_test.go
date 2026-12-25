package netrelay

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestRelayVerifyAndExternalChange(t *testing.T) {
	f := newRelayManagerCase(t)
	verify := func() error { return f.m.Verify(t.Context(), f.devices, f.nets) }
	if verify() == nil || f.probes != 0 {
		t.Fatal("inactive verification")
	}
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil || !f.full || f.probes != 2 || f.status().Verification != "ok" || f.status().VerifiedAt == 0 {
		t.Fatalf("verify: %+v %v", f.status(), err)
	}
	f.probeError = errors.New("HTTPS test failed")
	if err := verify(); err != nil || f.status().Verification != "failed" || f.status().VerificationError == "" || !f.m.Active() {
		t.Fatal("probe error lost")
	}
	f.m.probe = func(_ context.Context, _ netip.AddrPort, _ string, full bool) error {
		f.proxy.checkErr = errProxyChanged
		return nil
	}
	if err := verify(); err != nil || !f.status().CanReclaim || f.status().Online || !f.status().Paused || f.status().Verification != "failed" {
		t.Fatal("missed change during verification")
	}
	if f.proxy.applies != 1 || f.proxy.restores != 0 || f.proxy.suspends != 0 {
		t.Fatal("verification wrote settings")
	}
	if verify() == nil {
		t.Fatal("frozen settings must require a deliberate action")
	}
}

func TestRelayReclaimBoundToCurrentSettings(t *testing.T) {
	f := newRelayManagerCase(t)
	p, fake := proxyFixture(t)
	f.m.proxy = p
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	f.cfg.Reclaim = true
	if err := f.start(); err == nil {
		t.Fatal("reclaimed healthy lease")
	}
	fake.values["server"] = "127.0.0.1:7777"
	f.tick()
	if !f.status().CanReclaim || fake.values["server"] != "127.0.0.1:7777" {
		t.Fatal("overwrote external change")
	}
	f.cfg.Port++
	if err := f.start(); err == nil {
		t.Fatal("retry changed endpoint")
	}
	f.cfg.Port--
	savedID := f.nets[0].ID
	f.nets[0].ID = "other"
	if err := f.start(); err == nil {
		t.Fatal("retry on another LAN")
	}
	f.nets[0].ID = savedID
	f.probeError = errors.New("unreachable")
	if err := f.start(); err == nil || !f.status().CanReclaim {
		t.Fatal("lost retry on failed preflight")
	}
	f.probeError = nil
	fake.labels = []string{"手动代理"}
	var conflict *ProxyConflict
	if err := f.start(); !errors.As(err, &conflict) || f.m.Active() || fake.values["server"] != "127.0.0.1:7777" {
		t.Fatalf("expected new confirmation: %v", err)
	}
	f.cfg.Reclaim = false
	f.cfg.Confirmation = conflict.Token
	if err := f.start(); err != nil || !f.status().Online || f.status().CanReclaim {
		t.Fatalf("reclaim: %v", err)
	}
	if err := f.m.Stop(); err != nil || fake.values["server"] != "127.0.0.1:7777" || f.status().Verification != "" {
		t.Fatal("must recover the new baseline")
	}
}

func TestRelaySourceDistinguishesPreservedWindowsSettings(t *testing.T) {
	p, _ := proxyFixture(t)
	p.journal = &proxyJournal{Entries: []proxyEntry{{Key: "wininet", Before: "same", After: "same"}, {Key: "environment", After: "new"}}}
	if p.systemSource() != "existing" {
		t.Fatal("environment changes must not claim ownership of the system proxy")
	}
	p.journal.Entries[0].Before = "other"
	if p.systemSource() != "managed" {
		t.Fatal("new system settings not identified")
	}
	p.suspended = true
	if p.systemSource() != "" {
		t.Fatal("released settings still claimed")
	}
}
