//go:build windows

package capture

import (
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

func TestKeepDisplayAwakeNestedAndThreadAffinity(t *testing.T) {
	const (
		esContinuous      = 0x80000000
		esSystemRequired  = 0x00000001
		esDisplayRequired = 0x00000002
	)
	type call struct {
		flags uintptr
		tid   uint32
	}
	var (
		mu    sync.Mutex
		calls []call
	)
	orig := setThreadExecutionState
	t.Cleanup(func() { setThreadExecutionState = orig })
	setThreadExecutionState = func(flags uintptr) uintptr {
		mu.Lock()
		calls = append(calls, call{flags: flags, tid: windows.GetCurrentThreadId()})
		mu.Unlock()
		return esContinuous
	}

	releaseSession := KeepDisplayAwake()
	releaseCapture1 := KeepDisplayAwake()

	// Simulating a background capture pause must not release the OS power assertion.
	releaseCapture1()
	releaseCapture1() // idempotent

	mu.Lock()
	if len(calls) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 SetThreadExecutionState call while session remains active, got %d: %+v", len(calls), calls)
	}
	if calls[0].flags != esContinuous|esSystemRequired|esDisplayRequired {
		mu.Unlock()
		t.Fatalf("unexpected acquire flags: 0x%x", calls[0].flags)
	}
	mu.Unlock()

	// Resuming capture and pausing again still shares the single assertion.
	releaseCapture2 := KeepDisplayAwake()
	releaseCapture2()

	mu.Lock()
	if len(calls) != 1 {
		mu.Unlock()
		t.Fatalf("expected assertion to remain held across capture resume/pause, got %d calls", len(calls))
	}
	mu.Unlock()

	// Ending the session releases on the exact same locked OS thread.
	releaseSession()
	releaseSession() // idempotent

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("expected exactly 2 calls (acquire + release), got %d: %+v", len(calls), calls)
	}
	if calls[1].flags != esContinuous {
		t.Fatalf("unexpected release flags: 0x%x", calls[1].flags)
	}
	if calls[0].tid != calls[1].tid {
		t.Fatalf("acquire tid %d != release tid %d", calls[0].tid, calls[1].tid)
	}
}
