//go:build windows

package diag

import (
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestConsoleRelayReport(t *testing.T) {
	pid := uint32(os.Getpid())
	const v, b = "1.0.69", "test"
	r := NewRelayReport(v, b)
	defer r.Close()
	r.Record(false)
	if !reported(pid, v, b, 0) || reported(pid, v, b, 1) || reported(pid, "1.0.68", b, 0) || reported(pid, v, "other", 0) || reported(pid+1, v, b, 0) {
		t.Fatal("desktop advertisement must be bound to this process and build")
	}
	r.Record(true)
	r.Record(true)
	if !reported(pid, v, b, 1) {
		t.Fatal("missing successful settings read")
	}
	r.Close()
	if reported(pid, v, b, 1) || reported(pid, v, b, 0) {
		t.Fatal("receipt outlived the desktop")
	}
}

func TestConsoleRelayCurrent(t *testing.T) {
	const version, build = "test", "current"
	r := NewRelayReport(version, build)
	defer r.Close()
	c := ConsoleReport{PID: uint32(os.Getpid())}
	r.Record(false)
	for _, tc := range []struct {
		state, verification string
		app                 bool
	}{
		{"online", "ok", true},
		{"paused", "failed", false},
		{"offline", "failed", true},
		{"off", "untested", false},
	} {
		r.Record(true)
		r.RecordState(tc.state, tc.verification, tc.app)
		handle := r.detail.handle
		r.RecordState(tc.state, tc.verification, tc.app)
		c.readRelay(version, build, windows.DurationSinceBoot())
		if !c.RelayAdvertised || !c.RelayStatusRead || c.RelayState != tc.state ||
			c.RelayVerification != tc.verification || c.ProxyAppRunning == nil || *c.ProxyAppRunning != tc.app ||
			handle == 0 || r.detail.handle != handle {
			t.Fatalf("expected %+v, got %+v", tc, c)
		}
	}
	for _, tc := range []struct {
		build string
		delay time.Duration
	}{
		{"different", 0}, {build, 20 * time.Second},
	} {
		c.readRelay(version, tc.build, windows.DurationSinceBoot()+tc.delay)
		if c.RelayStatusRead || c.RelayState != "unknown" || c.RelayVerification != "unknown" || c.ProxyAppRunning != nil {
			t.Fatalf("wrong build or stale report leaked data: %+v", c)
		}
	}
	r.RecordState("online", "unrecognized", true)
	c.readRelay(version, build, windows.DurationSinceBoot())
	if !c.RelayAdvertised || c.RelayStatusRead || c.RelayState != "unknown" || c.RelayVerification != "unknown" || c.ProxyAppRunning != nil {
		t.Fatalf("invalid result retained the old state: %+v", c)
	}
}

func TestConsoleRelayConcurrentClose(t *testing.T) {
	const version, build = "test", "close"
	r := NewRelayReport(version, build)
	r.Record(false)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			r.Record(true)
			r.RecordState("online", "ok", i%2 == 0)
			if i == 3 {
				r.Close()
			}
		})
	}
	wg.Wait()
	r.Record(false)
	r.RecordState("online", "ok", true)
	r.Close()
	if r.advertised.handle != 0 || r.read.handle != 0 || r.freshness.handle != 0 || r.detail.handle != 0 {
		t.Fatal("diagnostic event survived concurrent close")
	}
}

func TestConsoleSelection(t *testing.T) {
	old := ConsoleReport{PID: 1, State: imageState(`C:\app\Linzhuo.exe.old`)}
	launch := ConsoleReport{PID: 2, State: imageState(`C:\app\LINZHUO.EXE`)}
	if old.State != "replaced" || launch.State != "candidate" || imageState(`C:\app\fakeLinzhuo.exe`) != "unknown-image" {
		t.Fatal("wrong classification")
	}
	if selectConsole(nil).State != "not-running" || selectConsole([]ConsoleReport{old}).State != "replaced" || selectConsole([]ConsoleReport{old, launch}).State != "multiple" {
		t.Fatal("must not mistake a newly launched file for a live updated window")
	}
	launch.RelayAdvertised = true
	if c := selectConsole([]ConsoleReport{launch, old}); c.PID != 2 || c.RelayStatusRead {
		t.Fatalf("advertisement alone is not a read: %+v", c)
	}
	old.RelayAdvertised = true
	if selectConsole([]ConsoleReport{launch, old}).State != "multiple" {
		t.Fatal("ambiguous evidence must remain ambiguous")
	}
}
