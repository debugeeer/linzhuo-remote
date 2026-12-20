//go:build windows

package input

import (
	"strings"
	"testing"
)

func TestWindowsSystemCursorsAndLiveRead(t *testing.T) {
	table := loadSystemCursors()
	if len(table) < 10 {
		t.Fatalf("expected standard Windows system cursors to load, got %d", len(table))
	}
	wantShapes := map[string]bool{"default": false, "text": false, "pointer": false, "ew-resize": false}
	for _, shape := range table {
		if _, ok := wantShapes[shape]; ok {
			wantShapes[shape] = true
		}
	}
	for shape, found := range wantShapes {
		if !found {
			t.Errorf("missing standard Windows cursor mapping for %q", shape)
		}
	}

	ctrl, err := New()
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	defer ctrl.Close()
	if !ctrl.CursorSupported() {
		t.Fatal("expected CursorSupported() == true on Windows")
	}
	if state, ok := ctrl.ReadCursor(); ok {
		if state.Shape == "" || state.Key == 0 {
			t.Fatalf("unexpected empty CursorState: %+v", state)
		}
		if state.Shape == "custom" && !strings.HasPrefix(state.Data, "data:image/png;base64,") {
			t.Fatalf("expected PNG data URL for custom cursor, got %q", state.Data)
		}
	}
}

func TestDecodeMonochromeAndXorCursor(t *testing.T) {
	const w, h = 8, 8
	buf := make([]byte, w*h*2*4)
	// Initialize AND mask (top half) to all-1 (transparent), XOR mask (bottom half) to 0.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (y*w + x) * 4
			buf[idx], buf[idx+1], buf[idx+2], buf[idx+3] = 255, 255, 255, 255
		}
	}
	// Pixel (1,1): AND=0, XOR=0 -> opaque black
	pBlack := (1*w + 1) * 4
	buf[pBlack], buf[pBlack+1], buf[pBlack+2] = 0, 0, 0
	// Pixel (2,2): AND=0, XOR=1 -> opaque white
	pWhiteAnd := (2*w + 2) * 4
	pWhiteXor := ((2+h)*w + 2) * 4
	buf[pWhiteAnd], buf[pWhiteAnd+1], buf[pWhiteAnd+2] = 0, 0, 0
	buf[pWhiteXor], buf[pWhiteXor+1], buf[pWhiteXor+2] = 255, 255, 255
	// Pixel (5,5): AND=1, XOR=1 -> inverted pixel with halo
	pInvXor := ((5+h)*w + 5) * 4
	buf[pInvXor], buf[pInvXor+1], buf[pInvXor+2] = 255, 255, 255

	img := decodeAndXorMask(w, h, buf)
	if img == nil {
		t.Fatal("decodeAndXorMask returned nil")
	}
	if got := img.NRGBAAt(0, 0); got.A != 0 {
		t.Errorf("expected transparent pixel at (0,0), got %+v", got)
	}
	if got := img.NRGBAAt(1, 1); got.A != 255 || got.R != 0 {
		t.Errorf("expected black pixel at (1,1), got %+v", got)
	}
	if got := img.NRGBAAt(2, 2); got.A != 255 || got.R != 255 {
		t.Errorf("expected white pixel at (2,2), got %+v", got)
	}
	if got := img.NRGBAAt(5, 5); got.A < 200 {
		t.Errorf("expected visible core for inverted pixel at (5,5), got %+v", got)
	}
	if got := img.NRGBAAt(5, 4); got.A == 0 {
		t.Errorf("expected contrast halo around inverted pixel at (5,4), got %+v", got)
	}
}
