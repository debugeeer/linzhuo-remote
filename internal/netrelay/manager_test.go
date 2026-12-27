package netrelay

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"lanremote/internal/discovery"
)

type managerProxyStub struct {
	applyErr, restoreErr, recoverErr, checkErr, resumeErr error
	applies, restores, suspends, resumes                  int
	address                                               string
}

func (s *managerProxyStub) applyForExit(address string, c Config, ready func()) error {
	s.applies++
	s.address = address
	if !c.System || address != c.endpoint().String() || c.Network == "" {
		return errors.New("wrong proxy request")
	}
	ready()
	return s.applyErr
}
func (s *managerProxyStub) Recover() error { return s.recoverErr }
func (s *managerProxyStub) Restore() error { s.restores++; return s.restoreErr }
func (s *managerProxyStub) Check() error   { return s.checkErr }
func (s *managerProxyStub) Suspend() error { s.suspends++; return nil }
func (s *managerProxyStub) Resume() error  { s.resumes++; return s.resumeErr }

type relayManagerCase struct {
	m          *Manager
	proxy      *managerProxyStub
	cfg        Config
	devices    []discovery.Device
	nets       []Network
	probeError error
	probes     int
	full       bool
}

func newRelayManagerCase(t *testing.T) *relayManagerCase {
	t.Helper()
	id := strings.Repeat("a", 64)
	f := &relayManagerCase{
		cfg:     Config{Mode: "client", DeviceID: id, System: true, Host: "192.168.13.23", Port: 7890},
		devices: []discovery.Device{{ID: id, Address: "192.168.13.23:48731", Name: "desktop"}},
		nets:    []Network{{ID: strings.Repeat("b", 64), Address: "192.168.13.10", Prefix: netip.MustParsePrefix("192.168.13.0/24")}},
		proxy:   &managerProxyStub{},
	}
	f.m = &Manager{proxy: f.proxy, networks: func() []Network { return f.nets }, probe: func(ctx context.Context, ep netip.AddrPort, local string, full bool) error {
		f.probes++
		f.full = full
		if ep != f.cfg.endpoint() || local != f.nets[0].Address {
			t.Errorf("unexpected probe %s from %s", ep, local)
		}
		return f.probeError
	}}
	t.Cleanup(func() { f.proxy.restoreErr = nil; _ = f.m.Close() })
	return f
}
func (f *relayManagerCase) start() error {
	return f.m.Start(context.Background(), f.cfg, f.devices, f.nets)
}
func (f *relayManagerCase) tick() {
	f.m.nextCheck = time.Time{}
	f.m.Tick(context.Background(), f.devices, f.nets)
}
func (f *relayManagerCase) status() Status { var s Status; f.m.Fill(&s); return s }

func TestRelayProxyChangeReceipts(t *testing.T) {
	for _, stage := range []string{"start", "tick", "verify"} {
		t.Run(stage, func(t *testing.T) {
			f := newRelayManagerCase(t)
			change := &proxyChangeError{"https", " HTTPS 代理"}
			if stage == "start" {
				f.proxy.applyErr = change
				if err := f.start(); !errors.Is(err, errProxyChanged) || f.m.Active() {
					t.Fatal("initial conflict was not rolled back", err)
				}
			} else {
				if err := f.start(); err != nil {
					t.Fatal(err)
				}
				f.proxy.checkErr = change
				if stage == "tick" {
					f.tick()
				} else if err := f.m.Verify(t.Context(), f.devices, f.nets); err != nil {
					t.Fatal(err)
				}
			}
			if s := f.status(); s.ProxyChange != "https" || !strings.Contains(s.Error, "HTTPS") || s.Online {
				t.Fatalf("missing change receipt: %+v", s)
			}
			if err := f.m.Stop(); err != nil || f.status().ProxyChange != "" {
				t.Fatal("disconnect retained old change", err)
			}
		})
	}
}

func TestRelayDirectSelection(t *testing.T) {
	f := newRelayManagerCase(t)
	f.devices = append(f.devices, discovery.Device{Address: "10.2.3.4:48731"}, discovery.Device{Address: "192.168.13.10:48731"})
	if len(LANDevices(f.devices, f.nets)) != 1 {
		t.Fatal("discovery did not filter the local and routed addresses")
	}
	s, err := f.m.Test(t.Context(), f.cfg, f.devices, f.nets)
	if err != nil || s.Endpoint != "192.168.13.23:7890" || !f.full || f.proxy.applies != 0 || f.m.Active() {
		t.Fatalf("test changed system proxy or reused control port: %+v %v", s, err)
	}
	if err := f.start(); err != nil || f.proxy.address != s.Endpoint || !f.status().Online || !f.full {
		t.Fatal("direct endpoint not applied", err)
	}
	f.devices = nil
	f.tick()
	if !f.status().Online || f.full {
		t.Fatal("a missed announcement should not disconnect or contact an external site")
	}
	if err := f.m.Stop(); err != nil || f.m.Active() || f.proxy.restores != 1 {
		t.Fatal("stop failed", err)
	}
	f.cfg.Host, f.cfg.Port, f.cfg.DeviceID = "192.168.13.42", 10809, ""
	if err := f.start(); err != nil || f.proxy.address != "192.168.13.42:10809" {
		t.Fatal("manual entry requires no installation on the proxy host", err)
	}
}

func TestRelayRejectInvalidTarget(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:7890", "192.168.13.0:7890", "192.168.13.255:7890", "192.168.13.10:7890", "10.0.0.10:1234", "192.168.13.23:48731", "192.168.13.23:0", "8.8.8.8:443", "[::ffff:192.168.13.22]:7890", "[fd00::2]:7890"} {
		f := newRelayManagerCase(t)
		ep := netip.MustParseAddrPort(addr)
		f.cfg.Host, f.cfg.Port, f.cfg.DeviceID = ep.Addr().String(), ep.Port(), ""
		if err := f.start(); err == nil || f.probes != 0 || f.proxy.applies != 0 {
			t.Errorf("unexpectedly accepted %s", addr)
		}
	}
	for _, mode := range []string{"exit", "unknown"} {
		f := newRelayManagerCase(t)
		f.cfg.Mode = mode
		if err := f.start(); err == nil || f.probes != 0 {
			t.Errorf("unexpectedly accepted %s", mode)
		}
	}
}

func TestRelayManagerStartFailure(t *testing.T) {
	for _, stage := range []string{"recovery", "device", "network", "probe", "apply"} {
		t.Run(stage, func(t *testing.T) {
			f := newRelayManagerCase(t)
			fail := errors.New(stage)
			switch stage {
			case "recovery":
				f.proxy.recoverErr = fail
			case "device":
				f.devices[0].Address = "192.168.13.24:48731"
			case "network":
				f.m.networks = func() []Network { return nil }
			case "probe":
				f.probeError = fail
			case "apply":
				f.proxy.applyErr = fail
			}
			if err := f.start(); err == nil || f.m.Active() {
				t.Fatal("failed startup left proxy active")
			}
			if stage == "apply" {
				if f.proxy.restores != 1 {
					t.Fatal("no rollback")
				}
			} else if f.proxy.applies != 0 {
				t.Fatal("changed before validation")
			}
		})
	}
}

func TestRelayManagerConflictAndRestore(t *testing.T) {
	f := newRelayManagerCase(t)
	p, fake := proxyFixture(t)
	f.m.proxy = p
	fake.labels = []string{"手动代理"}
	fake.values["server"] = "127.0.0.1:8080"
	var conflict *ProxyConflict
	if err := f.start(); !errors.As(err, &conflict) || f.m.Active() {
		t.Fatal("missing confirmation", err)
	}
	f.cfg.Confirmation = conflict.Token
	f.cfg.Port = 10809
	if err := f.start(); !errors.As(err, &conflict) || f.m.Active() {
		t.Fatal("port change did not invalidate approval", err)
	}
	f.cfg.Confirmation = conflict.Token
	if err := f.start(); err != nil || f.status().Config.Confirmation != "" || !f.status().Online {
		t.Fatal("approved proxy was not applied", err)
	}
	if err := f.m.Stop(); err != nil || fake.values["server"] != "127.0.0.1:8080" {
		t.Fatal("original proxy lost", err)
	}
}

func TestRelayManagerOffline(t *testing.T) {
	for _, wait := range []bool{false, true} {
		f := newRelayManagerCase(t)
		f.cfg.Wait = wait
		if err := f.start(); err != nil {
			t.Fatal(err)
		}
		f.probeError = errors.New("offline")
		f.tick()
		if !f.status().Online {
			t.Fatal("transient timeout")
		}
		f.tick()
		if f.status().Online || (f.proxy.suspends == 1) == wait {
			t.Fatal("wrong offline mode")
		}
		f.probeError = nil
		f.tick()
		if !f.status().Online || (f.proxy.resumes == 1) == wait || f.full == wait {
			t.Fatal("wrong recovery mode")
		}
	}
}

func TestRelayManagerProtection(t *testing.T) {
	for _, stage := range []string{"external", "identity", "address", "network"} {
		t.Run(stage, func(t *testing.T) {
			f := newRelayManagerCase(t)
			f.cfg.Wait = true
			if err := f.start(); err != nil {
				t.Fatal(err)
			}
			switch stage {
			case "external":
				f.proxy.checkErr = errProxyChanged
			case "address":
				f.devices[0].Address = "192.168.13.24:48731"
			case "identity":
				f.devices[0].ID = strings.Repeat("c", 64)
			case "network":
				f.nets[0].ID = strings.Repeat("d", 64)
			}
			f.tick()
			f.tick()
			if !f.status().Paused || f.status().Online || f.proxy.suspends != 1 || f.proxy.resumes != 0 || f.probes != 1 {
				t.Fatal("unsafe automatic switch")
			}
		})
	}
	f := newRelayManagerCase(t)
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	f.proxy.restoreErr = errors.New("denied")
	if err := f.m.Stop(); err == nil || !f.status().Paused || !f.m.Active() {
		t.Fatal("lost retry state")
	}
	f.proxy.restoreErr = nil
	if err := f.m.Stop(); err != nil || f.m.Active() {
		t.Fatal("failed to retry")
	}
}
