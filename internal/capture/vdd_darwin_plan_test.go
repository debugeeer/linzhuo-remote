package capture

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlanDarwinVirtualDisplayGeometryAndHiDPI(t *testing.T) {
	tests := []struct {
		name           string
		target         DisplayModeSpec
		wantLogicalW   int
		wantLogicalH   int
		wantPixelW     int
		wantPixelH     int
		wantScale      int
		wantHiDPI      bool
		wantHz         int
		wantAspectDiff float64
	}{
		{
			name:           "default_zero_spec",
			target:         DisplayModeSpec{},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     1920,
			wantPixelH:     1080,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "viewer_1920x1080",
			target:         DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     1920,
			wantPixelH:     1080,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "viewer_2560x1440",
			target:         DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60},
			wantLogicalW:   2560,
			wantLogicalH:   1440,
			wantPixelW:     2560,
			wantPixelH:     1440,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "viewer_3840x2160_hidpi_2x",
			target:         DisplayModeSpec{Width: 3840, Height: 2160, Hz: 60},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     3840,
			wantPixelH:     2160,
			wantScale:      2,
			wantHiDPI:      true,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "ultrawide_3440x1440",
			target:         DisplayModeSpec{Width: 3440, Height: 1440, Hz: 60},
			wantLogicalW:   3440,
			wantLogicalH:   1440,
			wantPixelW:     3440,
			wantPixelH:     1440,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.02,
		},
		{
			name:           "oversized_5k_clamped_to_4k_hidpi",
			target:         DisplayModeSpec{Width: 5120, Height: 2880, Hz: 60},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     3840,
			wantPixelH:     2160,
			wantScale:      2,
			wantHiDPI:      true,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "oversized_5k_ultrawide_preserves_aspect",
			target:         DisplayModeSpec{Width: 5120, Height: 2160, Hz: 60},
			wantLogicalW:   3840,
			wantLogicalH:   1620,
			wantPixelW:     3840,
			wantPixelH:     1620,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.02,
		},
		{
			name:           "invalid_negative_falls_back_to_1080p",
			target:         DisplayModeSpec{Width: -1920, Height: 1080, Hz: 0},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     1920,
			wantPixelH:     1080,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "too_small_invalid_falls_back_to_1080p",
			target:         DisplayModeSpec{Width: 320, Height: 240, Hz: 60},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     1920,
			wantPixelH:     1080,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "small_800x600_clamped_up_within_bounds",
			target:         DisplayModeSpec{Width: 800, Height: 600, Hz: 60},
			wantLogicalW:   1280,
			wantLogicalH:   960,
			wantPixelW:     1280,
			wantPixelH:     960,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         60,
			wantAspectDiff: 0.01,
		},
		{
			name:           "odd_dimensions_and_hz_clamped",
			target:         DisplayModeSpec{Width: 1921, Height: 1081, Hz: 240},
			wantLogicalW:   1920,
			wantLogicalH:   1080,
			wantPixelW:     1920,
			wantPixelH:     1080,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         120,
			wantAspectDiff: 0.01,
		},
		{
			name:           "low_hz_clamped_to_30",
			target:         DisplayModeSpec{Width: 1600, Height: 900, Hz: 15},
			wantLogicalW:   1600,
			wantLogicalH:   900,
			wantPixelW:     1600,
			wantPixelH:     900,
			wantScale:      1,
			wantHiDPI:      false,
			wantHz:         30,
			wantAspectDiff: 0.01,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := planDarwinVirtualDisplay(tc.target)
			if plan.LogicalWidth != tc.wantLogicalW || plan.LogicalHeight != tc.wantLogicalH {
				t.Fatalf("logical = %dx%d, want %dx%d", plan.LogicalWidth, plan.LogicalHeight, tc.wantLogicalW, tc.wantLogicalH)
			}
			if plan.PixelWidth != tc.wantPixelW || plan.PixelHeight != tc.wantPixelH {
				t.Fatalf("pixel = %dx%d, want %dx%d", plan.PixelWidth, plan.PixelHeight, tc.wantPixelW, tc.wantPixelH)
			}
			if plan.Scale != tc.wantScale || plan.HiDPI != tc.wantHiDPI {
				t.Fatalf("scale=%d hiDPI=%v, want scale=%d hiDPI=%v", plan.Scale, plan.HiDPI, tc.wantScale, tc.wantHiDPI)
			}
			if plan.Hz != tc.wantHz {
				t.Fatalf("hz = %d, want %d", plan.Hz, tc.wantHz)
			}
			if plan.MaxPixelsWide != plan.PixelWidth || plan.MaxPixelsHigh != plan.PixelHeight {
				t.Fatalf("maxPixels = %dx%d, want %dx%d", plan.MaxPixelsWide, plan.MaxPixelsHigh, plan.PixelWidth, plan.PixelHeight)
			}
			if plan.PixelWidth < darwinVDDMinWidth || plan.PixelWidth > darwinVDDMaxWidth ||
				plan.PixelHeight < darwinVDDMinHeight || plan.PixelHeight > darwinVDDMaxHeight {
				t.Fatalf("pixel bounds out of safe range: %dx%d", plan.PixelWidth, plan.PixelHeight)
			}
			if plan.LogicalWidth%2 != 0 || plan.LogicalHeight%2 != 0 || plan.PixelWidth%2 != 0 || plan.PixelHeight%2 != 0 {
				t.Fatalf("dimensions must be even: logical=%dx%d pixel=%dx%d", plan.LogicalWidth, plan.LogicalHeight, plan.PixelWidth, plan.PixelHeight)
			}

			// Verify ~24" diagonal physical size and matching aspect ratio.
			diagInches := math.Hypot(plan.SizeMMWidth, plan.SizeMMHeight) / 25.4
			if math.Abs(diagInches-darwinVDDDiagonalInches) > 0.25 {
				t.Fatalf("physical diagonal = %.2f in (%.0fx%.0fmm), want ~%.1f in", diagInches, plan.SizeMMWidth, plan.SizeMMHeight, darwinVDDDiagonalInches)
			}
			wantRatio := float64(plan.PixelWidth) / float64(plan.PixelHeight)
			mmRatio := plan.SizeMMWidth / plan.SizeMMHeight
			if math.Abs(mmRatio-wantRatio) > tc.wantAspectDiff {
				t.Fatalf("physical aspect ratio = %.4f (%.0fx%.0fmm), want %.4f", mmRatio, plan.SizeMMWidth, plan.SizeMMHeight, wantRatio)
			}

			// Verify fallback mode list invariants.
			if len(plan.Modes) == 0 {
				t.Fatal("expected at least one display mode")
			}
			wantPrimary := DisplayModeSpec{Width: plan.LogicalWidth, Height: plan.LogicalHeight, Hz: plan.Hz}
			if plan.Modes[0] != wantPrimary {
				t.Fatalf("primary mode = %+v, want %+v", plan.Modes[0], wantPrimary)
			}
			seen := make(map[[2]int]bool, len(plan.Modes))
			for _, m := range plan.Modes {
				key := [2]int{m.Width, m.Height}
				if seen[key] {
					t.Fatalf("duplicate mode in plan: %+v", m)
				}
				seen[key] = true
				if m.Width%2 != 0 || m.Height%2 != 0 {
					t.Fatalf("odd fallback mode: %+v", m)
				}
				if m.Width*plan.Scale > plan.MaxPixelsWide || m.Height*plan.Scale > plan.MaxPixelsHigh {
					t.Fatalf("mode %+v at %dx exceeds maxPixels %dx%d", m, plan.Scale, plan.MaxPixelsWide, plan.MaxPixelsHigh)
				}
			}
		})
	}
}

type fakeDarwinVDDDriver struct {
	mu           sync.Mutex
	supported    bool
	statusDetail string

	activeIDs       []uint32
	listErr         error
	nextHandle      uintptr
	nextDisplayID   uint32
	createErr       error
	createCalls     int
	destroyCalls    int
	destroyedHandle []uintptr
	lastPlan        darwinVirtualDisplayPlan

	// waitDelay controls how many ListDisplayIDs polls happen before the newly
	// created virtual display becomes visible in CGGetActiveDisplayList.
	appearAfterPolls int
	pollCount        int
	neverAppear      bool
	waitTimeout      time.Duration
	pollInterval     time.Duration
}

func newFakeDarwinVDDDriver(supported bool) *fakeDarwinVDDDriver {
	detail := ""
	if supported {
		detail = "macOS CGVirtualDisplay (内置免驱)"
	}
	return &fakeDarwinVDDDriver{
		supported:     supported,
		statusDetail:  detail,
		nextHandle:    0x1000,
		nextDisplayID: 700,
		waitTimeout:   80 * time.Millisecond,
		pollInterval:  2 * time.Millisecond,
	}
}

func (f *fakeDarwinVDDDriver) Supported() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.supported, f.statusDetail
}

func (f *fakeDarwinVDDDriver) ListDisplayIDs() ([]uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]uint32, len(f.activeIDs))
	copy(out, f.activeIDs)
	return out, nil
}

func (f *fakeDarwinVDDDriver) Create(plan darwinVirtualDisplayPlan) (darwinVirtualDisplayHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	f.lastPlan = plan
	if f.createErr != nil {
		return darwinVirtualDisplayHandle{}, f.createErr
	}
	f.nextHandle++
	f.nextDisplayID++
	h := f.nextHandle
	did := f.nextDisplayID
	f.pollCount = 0
	if !f.neverAppear && f.appearAfterPolls == 0 {
		f.activeIDs = append(f.activeIDs, did)
	}
	return darwinVirtualDisplayHandle{Handle: h, DisplayID: did}, nil
}

func (f *fakeDarwinVDDDriver) Destroy(handle uintptr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyCalls++
	f.destroyedHandle = append(f.destroyedHandle, handle)
	// Remove our synthetic virtual display IDs (>= 700) from activeIDs.
	kept := f.activeIDs[:0]
	for _, id := range f.activeIDs {
		if id < 700 {
			kept = append(kept, id)
		}
	}
	f.activeIDs = kept
	return nil
}

func (f *fakeDarwinVDDDriver) WaitForDisplay(ctx context.Context, displayID uint32) (uint32, error) {
	listWithDelay := func() ([]uint32, error) {
		f.mu.Lock()
		f.pollCount++
		if !f.neverAppear && f.appearAfterPolls > 0 && f.pollCount >= f.appearAfterPolls && !containsDisplayID(f.activeIDs, displayID) {
			f.activeIDs = append(f.activeIDs, displayID)
		}
		f.mu.Unlock()
		return f.ListDisplayIDs()
	}
	return waitForDarwinDisplayID(ctx, listWithDelay, displayID, f.waitTimeout, f.pollInterval)
}

func TestDarwinVDDHeadlessActivationAndRelease(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	drv.appearAfterPolls = 3 // simulate WindowServer taking a few polls to expose displayID
	mgr := newDarwinVirtualDisplayManager(drv)

	if ok, detail := mgr.Status(); !ok || detail == "" {
		t.Fatalf("expected supported status, got ok=%v detail=%q", ok, detail)
	}
	if !mgr.NeedsVirtualDisplay() {
		t.Fatal("expected NeedsVirtualDisplay=true when 0 active displays exist")
	}

	lease, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
	if err != nil {
		t.Fatalf("Ensure failed: %v", err)
	}
	if lease == nil {
		t.Fatal("expected non-nil lease on headless host")
	}
	if lease.DisplayID == 0 {
		t.Fatal("expected non-zero DisplayID")
	}
	if lease.Width != 2560 || lease.Height != 1440 || lease.Hz != 60 || lease.Scale != 1 {
		t.Fatalf("unexpected lease geometry: %+v", lease)
	}
	if drv.createCalls != 1 || drv.destroyCalls != 0 {
		t.Fatalf("createCalls=%d destroyCalls=%d, want 1/0", drv.createCalls, drv.destroyCalls)
	}
	// While only our managed virtual display is active, NeedsVirtualDisplay remains true
	// so reconnecting/concurrent sessions still join the refcounted lease.
	if !mgr.NeedsVirtualDisplay() {
		t.Fatal("expected NeedsVirtualDisplay=true while only managed virtual display is active")
	}

	lease.Release()
	if drv.destroyCalls != 1 {
		t.Fatalf("destroyCalls=%d after Release, want 1", drv.destroyCalls)
	}
	if !mgr.NeedsVirtualDisplay() {
		t.Fatal("expected NeedsVirtualDisplay=true after virtual display teardown")
	}
}

func TestDarwinVDDNonHeadlessSkip(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	drv.activeIDs = []uint32{1} // physical monitor present
	mgr := newDarwinVirtualDisplayManager(drv)

	if mgr.NeedsVirtualDisplay() {
		t.Fatal("expected NeedsVirtualDisplay=false when a physical display exists")
	}
	lease, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil {
		t.Fatalf("Ensure with physical display returned error: %v", err)
	}
	if lease != nil {
		t.Fatalf("expected nil lease when physical display exists, got %+v", lease)
	}
	if drv.createCalls != 0 || drv.destroyCalls != 0 {
		t.Fatalf("must not create or destroy virtual display when physical monitor exists (create=%d destroy=%d)", drv.createCalls, drv.destroyCalls)
	}
	if _, err := mgr.Attach(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}); err == nil {
		t.Fatal("expected strict Attach to refuse creating redundant display when physical monitor exists")
	}
}

func TestDarwinVDDConcurrentReuseAndTeardown(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	mgr := newDarwinVirtualDisplayManager(drv)

	const callers = 6
	leases := make([]*darwinVirtualDisplayLease, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			leases[idx], errs[idx] = mgr.Ensure(context.Background(), DisplayModeSpec{Width: 3840, Height: 2160, Hz: 60})
		}(i)
	}
	wg.Wait()

	var firstID uint32
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d Ensure error: %v", i, errs[i])
		}
		if leases[i] == nil {
			t.Fatalf("caller %d got nil lease", i)
		}
		if i == 0 {
			firstID = leases[i].DisplayID
			if leases[i].Scale != 2 || leases[i].LogicalWidth != 1920 || leases[i].LogicalHeight != 1080 || leases[i].Width != 3840 || leases[i].Height != 2160 {
				t.Fatalf("expected 4K HiDPI lease, got %+v", leases[i])
			}
		} else if leases[i].DisplayID != firstID {
			t.Fatalf("caller %d got displayID %d, want shared %d", i, leases[i].DisplayID, firstID)
		}
	}
	if drv.createCalls != 1 {
		t.Fatalf("expected exactly 1 virtual display creation across %d concurrent sessions, got %d", callers, drv.createCalls)
	}

	// Releasing all but the last lease must keep the virtual display alive.
	for i := 0; i < callers-1; i++ {
		leases[i].Release()
		if drv.destroyCalls != 0 {
			t.Fatalf("virtual display destroyed early after %d/%d releases", i+1, callers)
		}
	}
	// Releasing the final lease tears down the virtual display cleanly.
	leases[callers-1].Release()
	if drv.destroyCalls != 1 {
		t.Fatalf("expected destroyCalls=1 after final release, got %d", drv.destroyCalls)
	}
}

func TestDarwinVDDIdempotentReleaseAndGenerationGuard(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	mgr := newDarwinVirtualDisplayManager(drv)

	lease1, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || lease1 == nil {
		t.Fatalf("Ensure 1 failed: lease=%v err=%v", lease1, err)
	}
	lease2, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || lease2 == nil {
		t.Fatalf("Ensure 2 failed: lease=%v err=%v", lease2, err)
	}

	// Double/concurrent release of lease1 must only decrement refcount once,
	// keeping lease2 alive.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease1.Release()
			lease1.Close()
		}()
	}
	wg.Wait()
	if drv.destroyCalls != 0 {
		t.Fatalf("idempotent double-release of lease1 prematurely destroyed display (destroyCalls=%d)", drv.destroyCalls)
	}

	// Simulate WindowServer externally dropping the virtual display while lease2 is held.
	drv.mu.Lock()
	drv.activeIDs = nil
	drv.mu.Unlock()

	// Next session detects stale handle, cleans it up, and creates generation 2.
	lease3, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
	if err != nil || lease3 == nil {
		t.Fatalf("Ensure 3 after external reset failed: lease=%v err=%v", lease3, err)
	}
	if lease3.DisplayID == lease2.DisplayID {
		t.Fatalf("expected fresh DisplayID after external loss, still got %d", lease3.DisplayID)
	}
	if drv.createCalls != 2 || drv.destroyCalls != 1 {
		t.Fatalf("expected createCalls=2 destroyCalls=1 after stale cleanup, got %d/%d", drv.createCalls, drv.destroyCalls)
	}

	// Late release of stale lease2 must NOT tear down active generation 2 (lease3).
	lease2.Release()
	if drv.destroyCalls != 1 {
		t.Fatalf("stale lease2 release must not destroy generation 2 (destroyCalls=%d)", drv.destroyCalls)
	}

	// Releasing lease3 destroys generation 2 cleanly, and nil lease Release is safe.
	lease3.Close()
	lease3.Release()
	var nilLease *darwinVirtualDisplayLease
	nilLease.Release()
	nilLease.Close()
	if drv.destroyCalls != 2 {
		t.Fatalf("expected destroyCalls=2 after lease3 release, got %d", drv.destroyCalls)
	}
}

func TestDarwinVDDUnavailableGracefulFallback(t *testing.T) {
	drv := newFakeDarwinVDDDriver(false)
	mgr := newDarwinVirtualDisplayManager(drv)

	if ok, detail := mgr.Status(); ok || detail != "" {
		t.Fatalf("expected unsupported status, got ok=%v detail=%q", ok, detail)
	}
	// Headless host without CGVirtualDisplay: Ensure gracefully no-ops with (nil, nil).
	lease, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || lease != nil {
		t.Fatalf("expected graceful (nil, nil) fallback when unsupported, got lease=%v err=%v", lease, err)
	}
	if drv.createCalls != 0 {
		t.Fatalf("Create must not be called when unsupported, got %d", drv.createCalls)
	}
	// Strict Attach reports unsupported error cleanly.
	if _, err := mgr.Attach(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}); !errors.Is(err, errDarwinVirtualDisplayUnsupported) {
		t.Fatalf("expected errDarwinVirtualDisplayUnsupported from Attach, got %v", err)
	}
}

func TestDarwinVDDWaitTimeoutAndCancelCleanUpHandle(t *testing.T) {
	t.Run("timeout_destroys_leaked_handle", func(t *testing.T) {
		drv := newFakeDarwinVDDDriver(true)
		drv.neverAppear = true
		drv.waitTimeout = 15 * time.Millisecond
		drv.pollInterval = 2 * time.Millisecond
		mgr := newDarwinVirtualDisplayManager(drv)

		lease, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
		if err == nil || lease != nil {
			t.Fatalf("expected timeout error and nil lease, got lease=%v err=%v", lease, err)
		}
		if drv.createCalls != 1 || drv.destroyCalls != 1 {
			t.Fatalf("expected orphaned handle to be destroyed on wait timeout (create=%d destroy=%d)", drv.createCalls, drv.destroyCalls)
		}
	})

	t.Run("cancel_destroys_leaked_handle", func(t *testing.T) {
		drv := newFakeDarwinVDDDriver(true)
		drv.neverAppear = true
		drv.waitTimeout = 2 * time.Second
		drv.pollInterval = 5 * time.Millisecond
		mgr := newDarwinVirtualDisplayManager(drv)

		ctx, cancel := context.WithCancel(context.Background())
		var canceled atomic.Bool
		go func() {
			time.Sleep(15 * time.Millisecond)
			canceled.Store(true)
			cancel()
		}()

		lease, err := mgr.Ensure(ctx, DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
		if !errors.Is(err, context.Canceled) || lease != nil {
			t.Fatalf("expected context.Canceled and nil lease, got lease=%v err=%v", lease, err)
		}
		if !canceled.Load() {
			t.Fatal("expected cancellation to trigger before wait returned")
		}
		if drv.createCalls != 1 || drv.destroyCalls != 1 {
			t.Fatalf("expected handle cleanup on cancel (create=%d destroy=%d)", drv.createCalls, drv.destroyCalls)
		}
	})
}

func TestDarwinVDDResetAndAttach(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	mgr := newDarwinVirtualDisplayManager(drv)

	lease1, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || lease1 == nil {
		t.Fatalf("initial Ensure failed: %v", err)
	}
	lease2, err := mgr.ResetAndAttach(context.Background(), DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
	if err != nil || lease2 == nil {
		t.Fatalf("ResetAndAttach failed: %v", err)
	}
	if lease2.DisplayID == lease1.DisplayID || lease2.Width != 2560 || lease2.Height != 1440 {
		t.Fatalf("expected fresh 2560x1440 display after reset, got %+v (old id=%d)", lease2, lease1.DisplayID)
	}
	if drv.createCalls != 2 || drv.destroyCalls != 1 {
		t.Fatalf("expected create=2 destroy=1, got %d/%d", drv.createCalls, drv.destroyCalls)
	}

	// Plugging in a physical display makes ResetAndAttach refuse without destroying anything.
	drv.mu.Lock()
	drv.activeIDs = append(drv.activeIDs, 1)
	drv.mu.Unlock()
	if _, err := mgr.ResetAndAttach(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}); err == nil {
		t.Fatal("expected ResetAndAttach to fail when a physical display is attached")
	}
	if drv.destroyCalls != 1 {
		t.Fatalf("ResetAndAttach with physical display must not destroy active display (destroyCalls=%d)", drv.destroyCalls)
	}
	lease2.Release()
	if drv.destroyCalls != 2 {
		t.Fatalf("expected lease2 release to destroy virtual display (destroyCalls=%d)", drv.destroyCalls)
	}
}

func TestDarwinVDDReconnectAndPhysicalHotplug(t *testing.T) {
	drv := newFakeDarwinVDDDriver(true)
	mgr := newDarwinVirtualDisplayManager(drv)

	// Session 1 connects and disconnects cleanly.
	s1, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || s1 == nil {
		t.Fatalf("session 1 Ensure failed: %v", err)
	}
	s1.Release()
	if drv.createCalls != 1 || drv.destroyCalls != 1 {
		t.Fatalf("after session 1 disconnect: create=%d destroy=%d, want 1/1", drv.createCalls, drv.destroyCalls)
	}

	// Session 2 reconnects -> creates fresh virtual display; Session 3 overlaps -> reuses it.
	s2, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
	if err != nil || s2 == nil {
		t.Fatalf("session 2 Ensure failed: %v", err)
	}
	s3, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
	if err != nil || s3 == nil || s3.DisplayID != s2.DisplayID {
		t.Fatalf("session 3 should reuse display %d, got %+v err=%v", s2.DisplayID, s3, err)
	}
	s2.Release()
	if drv.destroyCalls != 1 {
		t.Fatalf("display should stay alive while session 3 holds lease (destroyCalls=%d)", drv.destroyCalls)
	}

	// A physical display is plugged in while session 3 is active.
	drv.mu.Lock()
	drv.activeIDs = append([]uint32{1}, drv.activeIDs...)
	drv.mu.Unlock()

	if mgr.NeedsVirtualDisplay() {
		t.Fatal("expected NeedsVirtualDisplay=false once physical monitor is plugged in")
	}
	s4, err := mgr.Ensure(context.Background(), DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60})
	if err != nil || s4 != nil {
		t.Fatalf("expected nil lease for session 4 after physical monitor hotplug, got lease=%v err=%v", s4, err)
	}

	// Session 3 exits -> virtual display is torn down, leaving physical monitor 1 active.
	s3.Release()
	if drv.destroyCalls != 2 {
		t.Fatalf("expected virtual display teardown after session 3 release (destroyCalls=%d)", drv.destroyCalls)
	}
	ids, err := drv.ListDisplayIDs()
	if err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("expected only physical display 1 to remain active, got %v err=%v", ids, err)
	}
}

func TestVirtualDisplayStatusWrappers(t *testing.T) {
	vddOK, vddDetail := VDDStatus()
	statusOK, statusDetail := VirtualDisplayStatus()
	if statusOK != vddOK || statusDetail != vddDetail {
		t.Fatalf("VirtualDisplayStatus()=(%v,%q), want VDDStatus()=(%v,%q)", statusOK, statusDetail, vddOK, vddDetail)
	}
	if SupportsVirtualDisplay() != vddOK {
		t.Fatalf("SupportsVirtualDisplay()=%v, want %v", SupportsVirtualDisplay(), vddOK)
	}
}
