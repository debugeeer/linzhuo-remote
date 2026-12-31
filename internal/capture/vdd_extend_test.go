package capture

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeExtendedDisplayTarget(t *testing.T) {
	tests := []struct {
		name  string
		in    DisplayModeSpec
		wantW int
		wantH int
		wantZ int
	}{
		{name: "zero_defaults_1080p60", in: DisplayModeSpec{}, wantW: 1920, wantH: 1080, wantZ: 60},
		{name: "ipad_pro_landscape", in: DisplayModeSpec{Width: 2388, Height: 1668, Hz: 60}, wantW: 2388, wantH: 1668, wantZ: 60},
		{name: "odd_dimensions_evened", in: DisplayModeSpec{Width: 1921, Height: 1081, Hz: 59}, wantW: 1920, wantH: 1080, wantZ: 59},
		{name: "oversized_5k_scaled_down", in: DisplayModeSpec{Width: 5120, Height: 2880, Hz: 60}, wantW: 3840, wantH: 2160, wantZ: 60},
		{name: "small_tablet_scaled_up", in: DisplayModeSpec{Width: 1024, Height: 768, Hz: 60}, wantW: 1280, wantH: 960, wantZ: 60},
		{name: "hz_clamped_high", in: DisplayModeSpec{Width: 1920, Height: 1080, Hz: 240}, wantW: 1920, wantH: 1080, wantZ: 120},
		{name: "hz_clamped_low", in: DisplayModeSpec{Width: 1920, Height: 1080, Hz: 10}, wantW: 1920, wantH: 1080, wantZ: 30},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeExtendedDisplayTarget(tc.in)
			if got.Width != tc.wantW || got.Height != tc.wantH || got.Hz != tc.wantZ {
				t.Fatalf("NormalizeExtendedDisplayTarget(%+v) = %+v, want %dx%d@%d", tc.in, got, tc.wantW, tc.wantH, tc.wantZ)
			}
			if got.Width%2 != 0 || got.Height%2 != 0 {
				t.Fatalf("expected even dimensions, got %+v", got)
			}
		})
	}
}

func TestFindNewDisplayIndex(t *testing.T) {
	before := []DisplayInfo{
		{ID: "0", DeviceName: `\\.\DISPLAY1`, Primary: true, Width: 2560, Height: 1440},
	}
	after := []DisplayInfo{
		{ID: "0", DeviceName: `\\.\DISPLAY1`, Primary: true, Width: 2560, Height: 1440},
		{ID: "1", DeviceName: `\\.\DISPLAY2`, Primary: false, Width: 2388, Height: 1668},
	}
	if got := findNewDisplayIndex(before, after); got != 1 {
		t.Fatalf("findNewDisplayIndex = %d, want 1", got)
	}
	if got := findNewDisplayIndex(before, before); got != -1 {
		t.Fatalf("unchanged snapshot should return -1, got %d", got)
	}
	// Headless host before -> first virtual display appears at index 0.
	if got := findNewDisplayIndex(nil, before); got != 0 {
		t.Fatalf("headless before should return 0, got %d", got)
	}
	// Reordered secondary display with DisplayID (macOS style).
	macBefore := []DisplayInfo{{ID: "0", DisplayID: 1, Primary: true}}
	macAfter := []DisplayInfo{
		{ID: "0", DisplayID: 1, Primary: true},
		{ID: "1", DisplayID: 701, Primary: false},
	}
	if got := findNewDisplayIndex(macBefore, macAfter); got != 1 {
		t.Fatalf("mac diff findNewDisplayIndex = %d, want 1", got)
	}
	if got := findDisplayIndexByID(macAfter, 701); got != 1 {
		t.Fatalf("findDisplayIndexByID(701) = %d, want 1", got)
	}
	if got := findDisplayIndexByID(macAfter, 999); got != -1 {
		t.Fatalf("findDisplayIndexByID(999) = %d, want -1", got)
	}
}

func TestWaitForNewDisplayIndexPollsAndNudges(t *testing.T) {
	before := []DisplayInfo{{ID: "0", DeviceName: `\\.\DISPLAY1`, Primary: true}}
	var calls atomic.Int32
	listFn := func() []DisplayInfo {
		if calls.Add(1) < 3 {
			return before
		}
		return []DisplayInfo{
			before[0],
			{ID: "1", DeviceName: `\\.\DISPLAY2`, Primary: false},
		}
	}
	idx := waitForNewDisplayIndex(context.Background(), before, listFn, 300*time.Millisecond, 5*time.Millisecond, nil)
	if idx != 1 {
		t.Fatalf("waitForNewDisplayIndex = %d, want 1", idx)
	}
}

func TestDarwinVDDAttachExtendedWithPhysicalDisplayPresent(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	drv.activeIDs = []uint32{1} // Physical Retina display present.
	mgr := newDarwinVirtualDisplayManager(drv)

	// Headless Ensure must remain a no-op when a physical display exists.
	if headlessLease, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}); err != nil || headlessLease != nil {
		t.Fatalf("Ensure with physical monitor = (%v, %v), want (nil, nil)", headlessLease, err)
	}

	// AttachExtended MUST create a CGVirtualDisplay even when physical display 1 is active.
	lease, err := mgr.AttachExtended(context.Background(), DisplayModeSpec{Width: 2388, Height: 1668, Hz: 60})
	if err != nil {
		t.Fatalf("AttachExtended failed: %v", err)
	}
	if lease == nil || lease.DisplayID == 0 || lease.DisplayID == 1 {
		t.Fatalf("expected dedicated extended display ID != 1, got %+v", lease)
	}
	if lease.Width != 2388 || lease.Height != 1668 {
		t.Fatalf("expected 2388x1668 extended geometry, got %dx%d", lease.Width, lease.Height)
	}
	if drv.createCalls != 1 || drv.destroyCalls != 0 {
		t.Fatalf("createCalls=%d destroyCalls=%d, want 1/0", drv.createCalls, drv.destroyCalls)
	}

	// Verify display index lookup locates the new CGDirectDisplayID.
	displays := []DisplayInfo{
		{ID: "0", DisplayID: 1, Primary: true},
		{ID: "1", DisplayID: lease.DisplayID, Primary: false},
	}
	if idx := findDisplayIndexByID(displays, lease.DisplayID); idx != 1 {
		t.Fatalf("findDisplayIndexByID(%d) = %d, want 1", lease.DisplayID, idx)
	}

	// Releasing twice must destroy the extended display exactly once and keep physical display 1 intact.
	lease.Release()
	lease.Close()
	if drv.destroyCalls != 1 {
		t.Fatalf("destroyCalls=%d after idempotent release, want 1", drv.destroyCalls)
	}
	ids, err := drv.ListDisplayIDs()
	if err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("expected only physical display 1 to remain, got %v err=%v", ids, err)
	}
}

func TestDarwinVDDAttachExtendedUnsupportedAndWaitFailure(t *testing.T) {
	t.Run("unsupported", func(t *testing.T) {
		drv := newFakeDarwinVDDDriver(false)
		mgr := newDarwinVirtualDisplayManager(drv)
		lease, err := mgr.AttachExtended(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
		if !errors.Is(err, errDarwinVirtualDisplayUnsupported) || lease != nil {
			t.Fatalf("expected unsupported error and nil lease, got lease=%v err=%v", lease, err)
		}
	})

	t.Run("wait_timeout_cleans_up_handle", func(t *testing.T) {
		drv := newFakeDarwinVDDDriver(true)
		drv.activeIDs = []uint32{1}
		drv.neverAppear = true
		drv.waitTimeout = 15 * time.Millisecond
		drv.pollInterval = 2 * time.Millisecond
		mgr := newDarwinVirtualDisplayManager(drv)

		lease, err := mgr.AttachExtended(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
		if err == nil || lease != nil {
			t.Fatalf("expected timeout error and nil lease, got lease=%v err=%v", lease, err)
		}
		if drv.createCalls != 1 || drv.destroyCalls != 1 {
			t.Fatalf("expected leaked handle cleanup (create=%d destroy=%d)", drv.createCalls, drv.destroyCalls)
		}
	})
}
