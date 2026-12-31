//go:build darwin && cgo

package kvm

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation

#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>
#include <math.h>
#include <stdint.h>

typedef struct {
	int32_t left;
	int32_t top;
	int32_t width;
	int32_t height;
} LinzhuoKVMDisplayRect;

static int linzhuoKVMGetActiveDisplayRects(LinzhuoKVMDisplayRect *outRects, int maxRects) {
	if (!outRects || maxRects <= 0) {
		return 0;
	}
	CGDirectDisplayID displays[32];
	uint32_t cap = (uint32_t)maxRects;
	if (cap > 32) {
		cap = 32;
	}
	uint32_t count = 0;
	CGError err = CGGetActiveDisplayList(cap, displays, &count);
	if (err != kCGErrorSuccess || count == 0) {
		CGDirectDisplayID mainID = CGMainDisplayID();
		if (mainID == 0) {
			return 0;
		}
		CGRect b = CGDisplayBounds(mainID);
		int32_t w = (int32_t)llround(b.size.width);
		int32_t h = (int32_t)llround(b.size.height);
		if (w <= 0 || h <= 0) {
			return 0;
		}
		outRects[0].left = (int32_t)llround(b.origin.x);
		outRects[0].top = (int32_t)llround(b.origin.y);
		outRects[0].width = w;
		outRects[0].height = h;
		return 1;
	}

	int n = 0;
	for (uint32_t i = 0; i < count && n < maxRects; i++) {
		CGRect b = CGDisplayBounds(displays[i]);
		int32_t w = (int32_t)llround(b.size.width);
		int32_t h = (int32_t)llround(b.size.height);
		if (w <= 0 || h <= 0) {
			continue;
		}
		outRects[n].left = (int32_t)llround(b.origin.x);
		outRects[n].top = (int32_t)llround(b.origin.y);
		outRects[n].width = w;
		outRects[n].height = h;
		n++;
	}
	return n;
}

static int linzhuoKVMGetCursorPosition(int32_t *outX, int32_t *outY) {
	if (!outX || !outY) {
		return 0;
	}
	CGEventRef ev = CGEventCreate(NULL);
	if (!ev) {
		return 0;
	}
	CGPoint loc = CGEventGetLocation(ev);
	CFRelease(ev);
	*outX = (int32_t)floor(loc.x);
	*outY = (int32_t)floor(loc.y);
	return 1;
}

static int linzhuoKVMSetCursorPosition(double x, double y) {
	return CGWarpMouseCursorPosition(CGPointMake(x, y)) == kCGErrorSuccess ? 1 : 0;
}
*/
import "C"

// VirtualScreenBounds queries the union bounding rectangle across all active
// macOS displays in CoreGraphics global point coordinates (matching CGEventGetLocation).
func VirtualScreenBounds() ScreenBounds {
	var raw [32]C.LinzhuoKVMDisplayRect
	n := int(C.linzhuoKVMGetActiveDisplayRects(&raw[0], 32))
	if n <= 0 {
		return ScreenBounds{Width: 1920, Height: 1080}
	}
	rects := make([]ScreenBounds, 0, n)
	for i := 0; i < n; i++ {
		rects = append(rects, ScreenBounds{
			Left:   int(raw[i].left),
			Top:    int(raw[i].top),
			Width:  int(raw[i].width),
			Height: int(raw[i].height),
		})
	}
	return MacUnionDisplayBounds(rects)
}

// CursorPosition returns the current global macOS cursor position in
// CoreGraphics display point coordinates.
func CursorPosition() (int, int, bool) {
	var x, y C.int32_t
	if C.linzhuoKVMGetCursorPosition(&x, &y) == 0 {
		return 0, 0, false
	}
	return int(x), int(y), true
}

// SetCursorPosition warps the local macOS cursor to (x, y) in CoreGraphics
// global display point coordinates.
func SetCursorPosition(x, y int) bool {
	return C.linzhuoKVMSetCursorPosition(C.double(x), C.double(y)) != 0
}
