package netrelay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// This backend is only connected to an in-memory map. The journal and
// exclusive lock use the real platform implementation in private temp dirs.
type fakeProxySettings struct {
	values      map[string]string
	onWrite     func(string, string) error
	failConfirm bool
	labels      []string
}

func (f *fakeProxySettings) conflicts([]proxyEntry, string) ([]string, error) {
	return f.labels, nil
}

func (f *fakeProxySettings) plan(r proxyRequest) ([]proxyEntry, error) {
	return []proxyEntry{{Key: "server", After: r.Address}, {Key: "environment", After: "http://" + r.Address}, {Key: "mode", After: "manual"}}, nil
}
func (f *fakeProxySettings) read(key string) (string, error) { return f.values[key], nil }
func (f *fakeProxySettings) write(key, expected, value string) error {
	if f.values[key] != expected {
		return errProxyChanged
	}
	if f.onWrite != nil {
		if err := f.onWrite(key, value); err != nil {
			return err
		}
	}
	f.values[key] = value
	return nil
}
func (f *fakeProxySettings) confirm(proxyRequest, []proxyEntry) error {
	if f.failConfirm {
		return errors.New("confirmation failed")
	}
	return nil
}
func proxyFixture(t *testing.T) (*SystemProxy, *fakeProxySettings) {
	t.Helper()
	fake := &fakeProxySettings{values: map[string]string{"mode": "pac", "server": "old:3128"}}
	p := NewSystemProxy(t.TempDir())
	p.backend = fake
	t.Cleanup(p.release)
	return p, fake
}

const testProxyEndpoint = "192.168.1.6:48745"

func assertProxyRestored(t *testing.T, p *SystemProxy, f *fakeProxySettings) {
	t.Helper()
	if f.values["server"] != "old:3128" || f.values["mode"] != "pac" || f.values["environment"] != "" {
		t.Fatalf("did not restore original values: %v", f.values)
	}
	if _, err := os.Stat(p.statePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected journal: %v", err)
	}
}

func TestSystemProxyRoundTrip(t *testing.T) {
	p, f := proxyFixture(t)
	for _, address := range []string{"0.0.0.0:49152", "127.0.0.1:48735", "127.0.0.1:7890", "1.1.1.1:7890", "192.168.1.6:0", "192.168.1.6:48731", "192.168.1.6:48735", "[fd00::1]:7890"} {
		if err := p.Apply(address, true, true, false); err == nil {
			t.Fatalf("accepted invalid proxy %s", address)
		}
	}
	if err := p.Apply(testProxyEndpoint, true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(); err != nil {
		t.Fatal(err)
	}
	if f.values["mode"] != "manual" || f.values["server"] != testProxyEndpoint {
		t.Fatal("not active")
	}
	if err := p.Suspend(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, f)
	if err := p.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(); err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(); err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, f)
}

func TestSystemProxyExternalChange(t *testing.T) {
	for _, suspended := range []bool{false, true} {
		t.Run(fmt.Sprintf("suspended=%v", suspended), func(t *testing.T) {
			p, f := proxyFixture(t)
			if err := p.Apply(testProxyEndpoint, true, true, false); err != nil {
				t.Fatal(err)
			}
			if suspended {
				if err := p.Suspend(); err != nil {
					t.Fatal(err)
				}
			}
			f.values["server"] = "another:8888"
			if !errors.Is(p.Check(), errProxyChanged) {
				t.Fatal("missed an external edit")
			}
			if suspended && !errors.Is(p.Resume(), errProxyChanged) {
				t.Fatal("resumed after edit")
			}
			if err := p.Restore(); err != nil {
				t.Fatal(err)
			}
			if f.values["server"] != "another:8888" || f.values["environment"] != "" {
				t.Fatal("overwrote external configuration or left owned fields")
			}
		})
	}
}

func TestSystemProxyCommitFailure(t *testing.T) {
	for _, failure := range []string{"server", "environment", "mode", "confirm"} {
		t.Run(failure, func(t *testing.T) {
			p, f := proxyFixture(t)
			f.failConfirm = failure == "confirm"
			f.onWrite = func(k, v string) error {
				if k == failure { // A native operation can report failure after writing.
					f.values[k] = v
					f.onWrite = nil
					return errors.New("interrupted")
				}
				return nil
			}
			if err := p.Apply(testProxyEndpoint, true, true, false); err == nil {
				t.Fatal("unexpected success")
			}
			assertProxyRestored(t, p, f)
		})
	}
}

func TestSystemProxyCrashRecoveryAndLock(t *testing.T) {
	p, f := proxyFixture(t)
	peer := NewSystemProxy(p.dir)
	peer.backend = f
	defer peer.release()
	if err := p.Apply(testProxyEndpoint, true, true, false); err != nil {
		t.Fatal(err)
	}
	if err := peer.Recover(); !errors.Is(err, errProxyBusy) {
		t.Fatalf("active owner not respected: %v", err)
	}
	if err := p.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := peer.Apply("192.168.1.8:50000", true, false, false); !errors.Is(err, errProxyBusy) {
		t.Fatalf("suspended owner not respected: %v", err)
	}
	if err := p.Resume(); err != nil {
		t.Fatal(err)
	}
	p.release() // Process died without calling Restore.
	f.onWrite = func(k, v string) error {
		if k == "server" {
			return errors.New("temporarily unavailable")
		}
		return nil
	}
	if err := peer.Recover(); !errors.Is(err, errProxyRestore) {
		t.Fatalf("unexpected recovery result: %v", err)
	}
	if _, err := os.Stat(p.statePath()); err != nil {
		t.Fatal("lost restore state")
	}
	f.onWrite = nil
	if err := peer.Recover(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, f)
}

func TestSystemProxyIncompleteWrite(t *testing.T) {
	p, f := proxyFixture(t)
	if err := p.Apply(testProxyEndpoint, true, true, false); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after recording intent but before the native write.
	f.values["mode"] = "pac"
	p.release()
	if err := p.Recover(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, f)
	// A corrupt file may not be interpreted as a request to reset to DIRECT.
	if err := os.WriteFile(p.statePath(), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(p.Recover(), errProxySnapshot) {
		t.Fatal("accepted a corrupt journal")
	}
	if err := p.Apply(testProxyEndpoint, true, true, false); !errors.Is(err, errProxySnapshot) {
		t.Fatal("replaced corrupt journal")
	}
	if f.values["mode"] != "pac" {
		t.Fatal("changed live settings")
	}
}

func TestSystemProxyWindowsBypass(t *testing.T) {
	value := ";" + proxyBypassWindows() + ";"
	for i := 0; i < 256; i++ {
		if strings.Contains(value, fmt.Sprintf(";172.%d.*;", i)) != (i >= 16 && i <= 31) {
			t.Fatalf("incorrect prefix %d", i)
		}
	}
	if strings.Contains(value, "172.2*") {
		t.Fatal("public range included in bypass")
	}
}

func TestSystemProxyConflictConsent(t *testing.T) {
	p, fake := proxyFixture(t)
	fake.labels = []string{"自动配置脚本（PAC）"}
	c := Config{Mode: "client", DeviceID: strings.Repeat("a", 64), System: true}
	address := testProxyEndpoint
	check := func() {
		t.Helper()
		var prompt *ProxyConflict
		err := p.applyForExit(address, c, func() { t.Fatal("started before user consent") })
		if !errors.As(err, &prompt) || prompt.Token == "" || prompt.Token == c.Confirmation || strings.Contains(err.Error(), "3128") || p.lock != nil {
			t.Fatal("missing, stale or unsafe proxy prompt", err)
		}
		if _, err := os.Stat(p.statePath()); !errors.Is(err, os.ErrNotExist) || fake.values["mode"] != "pac" {
			t.Fatal("changed proxy while waiting for consent")
		}
		c.Confirmation = prompt.Token
	}
	check()
	address = "192.168.1.6:7890"
	check()
	address = "192.168.1.7:7890"
	check()
	c.DeviceID = strings.Repeat("b", 64)
	check()
	c.Environment = true
	check()
	fake.values["server"] = "other:3128"
	check()
	p.pending.until = time.Now().Add(-time.Minute)
	check()
	data, err := json.Marshal(c)
	if err != nil || strings.Contains(string(data), c.Confirmation) {
		t.Fatal("one-use consent was persisted")
	}
	if err := p.applyForExit(address, c, nil); err != nil {
		t.Fatal(err)
	}
	if fake.values["server"] != address {
		t.Fatal("did not take over after consent")
	}
	if err := p.Restore(); err != nil || fake.values["server"] != "other:3128" {
		t.Fatal("restored stale settings", err)
	}
	check() // replay
	fake.labels = nil
	if err := p.applyForExit(testProxyEndpoint, c, nil); err == nil {
		t.Fatal("accepted stale approval after proxy was disabled")
	}
}

func TestSystemProxyUnchangedLANSettings(t *testing.T) {
	p, fake := proxyFixture(t)
	fake.values["server"] = testProxyEndpoint
	fake.values["mode"] = "manual"
	fake.values["environment"] = "http://" + testProxyEndpoint
	fake.onWrite = func(string, string) error { t.Fatal("rewrote an existing LAN proxy"); return nil }
	if err := p.Apply(testProxyEndpoint, true, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.statePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("journal created for unchanged settings")
	}
	if err := p.Restore(); err != nil || fake.values["server"] != testProxyEndpoint {
		t.Fatal("lost existing LAN proxy", err)
	}
}

func TestSystemProxyLegacyJournal(t *testing.T) {
	p, fake := proxyFixture(t)
	const gateway = "127.0.0.1:48735"
	p.journal = &proxyJournal{Version: 1, OS: runtime.GOOS, Session: "legacy", Request: proxyRequest{Address: gateway, System: true}, Entries: []proxyEntry{{Key: "server", Before: fake.values["server"], After: gateway, Pending: true}}}
	if err := p.save(); err != nil {
		t.Fatal(err)
	}
	fake.values["server"] = gateway
	p.release()
	if err := p.Recover(); err != nil {
		t.Fatal(err)
	}
	assertProxyRestored(t, p, fake)
}
