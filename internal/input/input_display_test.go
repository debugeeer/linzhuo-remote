//go:build windows

package input

import "testing"

func TestWinPointerForBounds(t *testing.T) {
	// Default (empty bounds): standard primary-only mapping without VIRTUALDESK.
	p0 := winPointerForBounds(Event{X: 0.5, Y: 0.25}, DisplayBounds{})
	if p0.flags&winVirtualDesk != 0 {
		t.Fatalf("expected no VIRTUALDESK for empty bounds, flags=%#x", p0.flags)
	}
	if p0.x != 32768 || p0.y != 16384 {
		t.Fatalf("unexpected primary coords: (%d, %d)", p0.x, p0.y)
	}

	// Dual 1920x1080 side by side: Monitor 2 on the right [1920..3840, 0..1080].
	rightBounds := DisplayBounds{
		Left: 1920, Top: 0, Width: 1920, Height: 1080,
		VirtualLeft: 0, VirtualTop: 0, VirtualWidth: 3840, VirtualHeight: 1080,
	}
	prStart := winPointerForBounds(Event{X: 0, Y: 0.5}, rightBounds)
	if prStart.flags&winVirtualDesk == 0 {
		t.Fatalf("expected VIRTUALDESK flag, got %#x", prStart.flags)
	}
	// Left edge of right monitor is ~50% of virtual width.
	if prStart.x < 32750 || prStart.x > 32790 {
		t.Fatalf("expected right-monitor X=0 near midpoint (~32776), got %d", prStart.x)
	}
	prEnd := winPointerForBounds(Event{X: 1, Y: 1}, rightBounds)
	if prEnd.x != 65535 || prEnd.y != 65535 {
		t.Fatalf("expected right-monitor bottom-right at (65535, 65535), got (%d, %d)", prEnd.x, prEnd.y)
	}

	// Secondary monitor placed to the LEFT of primary (negative coordinates): [-1920..0, 0..1080].
	leftBounds := DisplayBounds{
		Left: -1920, Top: 0, Width: 1920, Height: 1080,
		VirtualLeft: -1920, VirtualTop: 0, VirtualWidth: 3840, VirtualHeight: 1080,
	}
	plStart := winPointerForBounds(Event{X: 0, Y: 0}, leftBounds)
	if plStart.x != 0 || plStart.y != 0 {
		t.Fatalf("expected left-monitor top-left at (0, 0), got (%d, %d)", plStart.x, plStart.y)
	}
	plEnd := winPointerForBounds(Event{X: 1, Y: 0.5}, leftBounds)
	if plEnd.x < 32740 || plEnd.x > 32785 {
		t.Fatalf("expected left-monitor X=1 near midpoint (~32759), got %d", plEnd.x)
	}
}
