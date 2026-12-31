package capture

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

const (
	darwinVDDMinWidth       = 1280
	darwinVDDMaxWidth       = 3840
	darwinVDDMinHeight      = 720
	darwinVDDMaxHeight      = 2160
	darwinVDDDefaultWidth   = 1920
	darwinVDDDefaultHeight  = 1080
	darwinVDDDefaultHz      = 60
	darwinVDDMinHz          = 30
	darwinVDDMaxHz          = 120
	darwinVDDDiagonalInches = 24.0
	darwinVDDWaitTimeout    = 2500 * time.Millisecond
	darwinVDDPollInterval   = 50 * time.Millisecond

	darwinVDDDisplayName = "Linzhuo Virtual Display"
	darwinVDDVendorID    = 0x4C5A // 'LZ'
	darwinVDDProductID   = 0x0001
	darwinVDDSerialNum   = 0x0001
)

var errDarwinVirtualDisplayUnsupported = errors.New("当前 macOS 不支持内置免驱虚拟显示器（需要 macOS 12 及以上版本）")

// darwinVirtualDisplayPlan describes the planned geometry, HiDPI scaling,
// physical millimeter dimensions, and supported mode list for a macOS
// CGVirtualDisplay instance.
type darwinVirtualDisplayPlan struct {
	LogicalWidth  int               // Primary mode width in logical points (PixelWidth / Scale)
	LogicalHeight int               // Primary mode height in logical points (PixelHeight / Scale)
	PixelWidth    int               // Primary backing framebuffer pixel width
	PixelHeight   int               // Primary backing framebuffer pixel height
	Scale         int               // 1 (standard) or 2 (HiDPI / Retina)
	HiDPI         bool              // True when Scale == 2
	Hz            int               // Refresh rate in Hz (default 60)
	MaxPixelsWide int               // CGVirtualDisplayDescriptor.maxPixelsWide
	MaxPixelsHigh int               // CGVirtualDisplayDescriptor.maxPixelsHigh
	SizeMMWidth   float64           // Physical width in millimeters (~24" diagonal matching aspect ratio)
	SizeMMHeight  float64           // Physical height in millimeters (~24" diagonal matching aspect ratio)
	Modes         []DisplayModeSpec // Logical modes passed to CGVirtualDisplaySettings (primary first)
}

// planDarwinVirtualDisplay computes safe, aspect-preserving macOS virtual
// display geometry and fallback modes for a requested target display spec.
func planDarwinVirtualDisplay(target DisplayModeSpec) darwinVirtualDisplayPlan {
	hz := target.Hz
	if hz <= 0 {
		hz = darwinVDDDefaultHz
	} else if hz < darwinVDDMinHz {
		hz = darwinVDDMinHz
	} else if hz > darwinVDDMaxHz {
		hz = darwinVDDMaxHz
	}

	pixelW := darwinVDDDefaultWidth
	pixelH := darwinVDDDefaultHeight
	if target.Width >= 640 && target.Height >= 480 {
		w := float64(target.Width)
		h := float64(target.Height)
		if w > darwinVDDMaxWidth || h > darwinVDDMaxHeight {
			ratio := math.Min(float64(darwinVDDMaxWidth)/w, float64(darwinVDDMaxHeight)/h)
			w *= ratio
			h *= ratio
		} else if w < darwinVDDMinWidth || h < darwinVDDMinHeight {
			ratio := math.Max(float64(darwinVDDMinWidth)/w, float64(darwinVDDMinHeight)/h)
			w *= ratio
			h *= ratio
		}
		pixelW = clampEven(int(math.Round(w)), darwinVDDMinWidth, darwinVDDMaxWidth)
		pixelH = clampEven(int(math.Round(h)), darwinVDDMinHeight, darwinVDDMaxHeight)
	}

	// Enable 2x HiDPI (Retina) for 4K / high-density targets where half-resolution
	// logical points stay >= 1600x900 (e.g. 3840x2160 -> 1920x1080@2x), keeping
	// macOS UI comfortably readable while delivering crisp full-pixel frames.
	// Lower resolutions (1080p, 1440p, 3440x1440 ultrawide) use crisp 1x modes.
	scale := 1
	hiDPI := false
	if pixelW >= 3200 && pixelH >= 1800 {
		scale = 2
		hiDPI = true
		// Align pixel dimensions to multiples of 4 so LogicalWidth/LogicalHeight are even.
		pixelW = clampMultipleOf4(pixelW, 3200, darwinVDDMaxWidth)
		pixelH = clampMultipleOf4(pixelH, 1800, darwinVDDMaxHeight)
	}

	logicalW := pixelW / scale
	logicalH := pixelH / scale

	mmW, mmH := physicalSizeMM(pixelW, pixelH, darwinVDDDiagonalInches)
	modes := buildDarwinFallbackModes(logicalW, logicalH, pixelW, pixelH, scale, hz)

	return darwinVirtualDisplayPlan{
		LogicalWidth:  logicalW,
		LogicalHeight: logicalH,
		PixelWidth:    pixelW,
		PixelHeight:   pixelH,
		Scale:         scale,
		HiDPI:         hiDPI,
		Hz:            hz,
		MaxPixelsWide: pixelW,
		MaxPixelsHigh: pixelH,
		SizeMMWidth:   mmW,
		SizeMMHeight:  mmH,
		Modes:         modes,
	}
}

func clampMultipleOf4(v, lo, hi int) int {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	aligned := (v + 2) &^ 3
	if aligned > hi {
		aligned = hi &^ 3
	}
	if aligned < lo {
		aligned = (lo + 3) &^ 3
	}
	return aligned
}

func physicalSizeMM(pixelW, pixelH int, diagonalInches float64) (float64, float64) {
	if pixelW <= 0 || pixelH <= 0 || diagonalInches <= 0 {
		return 531, 299
	}
	diagMM := diagonalInches * 25.4
	diagPx := math.Hypot(float64(pixelW), float64(pixelH))
	mmW := math.Round(diagMM * float64(pixelW) / diagPx)
	mmH := math.Round(diagMM * float64(pixelH) / diagPx)
	if mmW < 100 {
		mmW = 100
	}
	if mmH < 100 {
		mmH = 100
	}
	return mmW, mmH
}

func buildDarwinFallbackModes(logicalW, logicalH, maxPixelW, maxPixelH, scale, hz int) []DisplayModeSpec {
	if scale < 1 {
		scale = 1
	}
	primary := DisplayModeSpec{Width: logicalW, Height: logicalH, Hz: hz}
	modes := []DisplayModeSpec{primary}
	seen := map[[2]int]bool{{logicalW, logicalH}: true}

	targetRatio := float64(logicalW) / float64(max(logicalH, 1))
	candidates := []struct{ w, h int }{
		{2560, 1600},
		{2560, 1440},
		{2560, 1080},
		{1920, 1200},
		{1920, 1080},
		{1600, 900},
		{1440, 900},
		{1280, 800},
		{1280, 720},
	}

	for _, c := range candidates {
		if seen[[2]int{c.w, c.h}] {
			continue
		}
		if c.w*scale > maxPixelW || c.h*scale > maxPixelH {
			continue
		}
		// Keep universal 16:9 fallbacks (1920x1080, 1600x900, 1280x720) plus
		// modes whose aspect ratio closely matches the target display.
		cRatio := float64(c.w) / float64(c.h)
		universal16x9 := (c.w == 1920 && c.h == 1080) || (c.w == 1600 && c.h == 900) || (c.w == 1280 && c.h == 720)
		if !universal16x9 && math.Abs(cRatio-targetRatio) > 0.12 {
			continue
		}
		seen[[2]int{c.w, c.h}] = true
		modes = append(modes, DisplayModeSpec{Width: c.w, Height: c.h, Hz: hz})
	}
	return modes
}

// darwinVirtualDisplayHandle represents one active native CGVirtualDisplay allocation.
type darwinVirtualDisplayHandle struct {
	Handle    uintptr
	DisplayID uint32
}

// darwinVirtualDisplayDriver abstracts macOS CoreGraphics runtime operations so
// darwinVirtualDisplayManager can be unit-tested cleanly on any platform.
type darwinVirtualDisplayDriver interface {
	Supported() (bool, string)
	ListDisplayIDs() ([]uint32, error)
	Create(plan darwinVirtualDisplayPlan) (darwinVirtualDisplayHandle, error)
	Destroy(handle uintptr) error
	WaitForDisplay(ctx context.Context, displayID uint32) (uint32, error)
}

// darwinVirtualDisplayLease represents one caller's reference-counted claim on
// the macOS virtual display. Close and Release are idempotent.
type darwinVirtualDisplayLease struct {
	Width         int
	Height        int
	LogicalWidth  int
	LogicalHeight int
	Scale         int
	Hz            int
	DisplayID     uint32
	releaseOnce   sync.Once
	releaseFn     func()
}

// Release decrements the virtual display's reference count and destroys the
// underlying CGVirtualDisplay when the last lease is released. Safe to call
// multiple times or on a nil receiver.
func (l *darwinVirtualDisplayLease) Release() {
	if l == nil {
		return
	}
	l.releaseOnce.Do(func() {
		if l.releaseFn != nil {
			l.releaseFn()
		}
	})
}

// Close releases the virtual display lease (alias for Release).
func (l *darwinVirtualDisplayLease) Close() {
	l.Release()
}

// waitForDarwinDisplayID polls listIDs until wantID (or any non-zero display ID
// when wantID == 0) appears in CoreGraphics's active display list, or until
// ctx/timeout expires.
func waitForDarwinDisplayID(
	ctx context.Context,
	listIDs func() ([]uint32, error),
	wantID uint32,
	timeout time.Duration,
	pollInterval time.Duration,
) (uint32, error) {
	if listIDs == nil {
		return 0, errors.New("display list callback is nil")
	}
	if timeout <= 0 {
		timeout = darwinVDDWaitTimeout
	}
	if pollInterval <= 0 {
		pollInterval = darwinVDDPollInterval
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		ids, err := listIDs()
		if err == nil {
			if wantID != 0 {
				if containsDisplayID(ids, wantID) {
					return wantID, nil
				}
			} else {
				for _, id := range ids {
					if id != 0 {
						return id, nil
					}
				}
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if wantID != 0 {
				return 0, fmt.Errorf("等待 macOS 虚拟显示器上线超时 (displayID=%d)", wantID)
			}
			return 0, errors.New("等待 macOS 虚拟显示器上线超时")
		}
		sleepDur := pollInterval
		if remaining < sleepDur {
			sleepDur = remaining
		}
		timer := time.NewTimer(sleepDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, ctx.Err()
		case <-timer.C:
		}
	}
}

// darwinVirtualDisplayManager coordinates headless detection, single-display
// reference counting across concurrent/reconnecting sessions, and clean
// teardown on last lease release.
type darwinVirtualDisplayManager struct {
	mu              sync.Mutex
	driver          darwinVirtualDisplayDriver
	active          bool
	handle          uintptr
	displayID       uint32
	plan            darwinVirtualDisplayPlan
	refCount        int
	generation      uint64
	extendedSeq     uint64
	extendedHandles map[uint64]uintptr
	onEvent         func(event string, displayID uint32, plan darwinVirtualDisplayPlan, refCount int)
}

func newDarwinVirtualDisplayManager(driver darwinVirtualDisplayDriver) *darwinVirtualDisplayManager {
	return &darwinVirtualDisplayManager{driver: driver}
}

func (m *darwinVirtualDisplayManager) Status() (bool, string) {
	if m == nil || m.driver == nil {
		return false, ""
	}
	return m.driver.Supported()
}

// NeedsVirtualDisplay reports whether the Mac currently has zero physical/non-managed
// active displays (either 0 active displays total, or only our own active managed
// virtual display so a concurrent/reconnecting session will join its lease).
func (m *darwinVirtualDisplayManager) NeedsVirtualDisplay() bool {
	if m == nil || m.driver == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ids, err := m.driver.ListDisplayIDs()
	if err != nil {
		return false
	}
	if len(ids) == 0 {
		return true
	}
	return m.active && m.displayID != 0 && onlyContainsDisplayID(ids, m.displayID)
}

// Ensure guarantees an active virtual display on a headless Mac, reusing any
// already-managed virtual display via reference counting. When a physical
// display is present or CGVirtualDisplay is unavailable on older macOS, it
// returns (nil, nil) as a graceful no-op fallback.
func (m *darwinVirtualDisplayManager) Ensure(ctx context.Context, target DisplayModeSpec) (*darwinVirtualDisplayLease, error) {
	return m.acquire(ctx, target, false, false)
}

// Attach explicitly attaches a virtual display when headless and fails with an
// error if CGVirtualDisplay is unavailable or a physical display is present.
func (m *darwinVirtualDisplayManager) Attach(ctx context.Context, target DisplayModeSpec) (*darwinVirtualDisplayLease, error) {
	return m.acquire(ctx, target, true, false)
}

// ResetAndAttach tears down any existing managed virtual display on a headless
// host (never when a physical display exists) and creates a fresh one.
func (m *darwinVirtualDisplayManager) ResetAndAttach(ctx context.Context, target DisplayModeSpec) (*darwinVirtualDisplayLease, error) {
	return m.acquire(ctx, target, true, true)
}

// AttachExtended creates an independent CGVirtualDisplay even when one or more
// physical displays are already attached, returning a dedicated lease that
// destroys that display cleanly on Release or Close.
func (m *darwinVirtualDisplayManager) AttachExtended(ctx context.Context, target DisplayModeSpec) (*darwinVirtualDisplayLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m == nil || m.driver == nil {
		return nil, errDarwinVirtualDisplayUnsupported
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	supported, _ := m.driver.Supported()
	if !supported {
		return nil, errDarwinVirtualDisplayUnsupported
	}

	plan := planDarwinVirtualDisplay(NormalizeExtendedDisplayTarget(target))
	created, err := m.driver.Create(plan)
	if err != nil {
		return nil, err
	}
	if created.Handle == 0 {
		return nil, errors.New("创建 macOS 扩展虚拟显示器未返回有效句柄")
	}

	observedID, err := m.driver.WaitForDisplay(ctx, created.DisplayID)
	if err != nil {
		_ = m.driver.Destroy(created.Handle)
		return nil, err
	}
	if observedID == 0 {
		observedID = created.DisplayID
	}

	if m.extendedHandles == nil {
		m.extendedHandles = make(map[uint64]uintptr)
	}
	m.extendedSeq++
	extID := m.extendedSeq
	m.extendedHandles[extID] = created.Handle
	m.emitLocked("create-extended", observedID, plan, len(m.extendedHandles))

	return &darwinVirtualDisplayLease{
		Width:         plan.PixelWidth,
		Height:        plan.PixelHeight,
		LogicalWidth:  plan.LogicalWidth,
		LogicalHeight: plan.LogicalHeight,
		Scale:         plan.Scale,
		Hz:            plan.Hz,
		DisplayID:     observedID,
		releaseFn: func() {
			m.releaseExtended(extID, observedID, plan)
		},
	}, nil
}

func (m *darwinVirtualDisplayManager) releaseExtended(extID uint64, displayID uint32, plan darwinVirtualDisplayPlan) {
	m.mu.Lock()
	defer m.mu.Unlock()
	handle, ok := m.extendedHandles[extID]
	if !ok {
		return
	}
	delete(m.extendedHandles, extID)
	if handle != 0 && m.driver != nil {
		_ = m.driver.Destroy(handle)
	}
	m.emitLocked("destroy-extended", displayID, plan, len(m.extendedHandles))
}

func (m *darwinVirtualDisplayManager) acquire(ctx context.Context, target DisplayModeSpec, strict bool, reset bool) (*darwinVirtualDisplayLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m == nil || m.driver == nil {
		if strict {
			return nil, errDarwinVirtualDisplayUnsupported
		}
		return nil, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ids, err := m.driver.ListDisplayIDs()
	if err != nil {
		return nil, fmt.Errorf("枚举 macOS 活跃显示器失败: %w", err)
	}

	if len(ids) > 0 {
		if m.active && m.displayID != 0 && onlyContainsDisplayID(ids, m.displayID) {
			if !reset {
				m.refCount++
				gen := m.generation
				lease := m.newLeaseLocked(gen)
				m.emitLocked("reuse", m.displayID, m.plan, m.refCount)
				return lease, nil
			}
			// Headless reset: tear down existing managed display before creating a fresh one.
			m.destroyActiveLocked()
		} else {
			// At least one physical / external display is active; never create a redundant one.
			if strict {
				return nil, errors.New("当前存在物理显示器，不创建冗余虚拟显示器")
			}
			return nil, nil
		}
	} else if m.active {
		// Previously managed virtual display disappeared externally (e.g. WindowServer reset).
		m.destroyActiveLocked()
	}

	supported, _ := m.driver.Supported()
	if !supported {
		if strict {
			return nil, errDarwinVirtualDisplayUnsupported
		}
		return nil, nil
	}

	plan := planDarwinVirtualDisplay(target)
	created, err := m.driver.Create(plan)
	if err != nil {
		return nil, err
	}
	if created.Handle == 0 {
		return nil, errors.New("创建 macOS 虚拟显示器未返回有效句柄")
	}

	observedID, err := m.driver.WaitForDisplay(ctx, created.DisplayID)
	if err != nil {
		_ = m.driver.Destroy(created.Handle)
		return nil, err
	}
	if observedID == 0 {
		observedID = created.DisplayID
	}

	m.generation++
	m.active = true
	m.handle = created.Handle
	m.displayID = observedID
	m.plan = plan
	m.refCount = 1

	lease := m.newLeaseLocked(m.generation)
	m.emitLocked("create", m.displayID, m.plan, m.refCount)
	return lease, nil
}

func (m *darwinVirtualDisplayManager) newLeaseLocked(gen uint64) *darwinVirtualDisplayLease {
	plan := m.plan
	did := m.displayID
	return &darwinVirtualDisplayLease{
		Width:         plan.PixelWidth,
		Height:        plan.PixelHeight,
		LogicalWidth:  plan.LogicalWidth,
		LogicalHeight: plan.LogicalHeight,
		Scale:         plan.Scale,
		Hz:            plan.Hz,
		DisplayID:     did,
		releaseFn: func() {
			m.releaseGeneration(gen)
		},
	}
}

func (m *darwinVirtualDisplayManager) releaseGeneration(gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || m.generation != gen {
		return
	}
	if m.refCount > 0 {
		m.refCount--
	}
	if m.refCount > 0 {
		m.emitLocked("release-keep", m.displayID, m.plan, m.refCount)
		return
	}
	did := m.displayID
	plan := m.plan
	m.destroyActiveLocked()
	m.emitLocked("destroy", did, plan, 0)
}

func (m *darwinVirtualDisplayManager) destroyActiveLocked() {
	handle := m.handle
	m.generation++
	m.active = false
	m.handle = 0
	m.displayID = 0
	m.plan = darwinVirtualDisplayPlan{}
	m.refCount = 0
	if handle != 0 && m.driver != nil {
		_ = m.driver.Destroy(handle)
	}
}

func (m *darwinVirtualDisplayManager) emitLocked(event string, displayID uint32, plan darwinVirtualDisplayPlan, refCount int) {
	if m.onEvent != nil {
		m.onEvent(event, displayID, plan, refCount)
	}
}

func containsDisplayID(ids []uint32, target uint32) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

func onlyContainsDisplayID(ids []uint32, target uint32) bool {
	if len(ids) == 0 || target == 0 {
		return false
	}
	found := false
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if id != target {
			return false
		}
		found = true
	}
	return found
}
