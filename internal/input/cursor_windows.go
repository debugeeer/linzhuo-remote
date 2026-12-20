//go:build windows

package input

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	winCursorShowing = 0x00000001
	smCxCursor       = 13
	smMousePresent   = 19
	maxCustomCursor  = 64
	cursorCacheLimit = 64

	cursorKeyHidden  uint64 = 1
	cursorKeyDefault uint64 = 2
)

type winCursorPoint struct {
	x, y int32
}

type winCursorInfo struct {
	cbSize      uint32
	flags       uint32
	hCursor     uintptr
	ptScreenPos winCursorPoint
}

type winIconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

type winBitmap struct {
	bmType       int32
	bmWidth      int32
	bmHeight     int32
	bmWidthBytes int32
	bmPlanes     uint16
	bmBitsPixel  uint16
	bmBits       uintptr
}

type winBitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

var (
	cursorU32 = syscall.NewLazyDLL("user32.dll")
	cursorGDI = syscall.NewLazyDLL("gdi32.dll")

	procGetCursorInfo    = cursorU32.NewProc("GetCursorInfo")
	procLoadCursorW      = cursorU32.NewProc("LoadCursorW")
	procGetIconInfo      = cursorU32.NewProc("GetIconInfo")
	procGetSystemMetrics = cursorU32.NewProc("GetSystemMetrics")
	procGetDC            = cursorU32.NewProc("GetDC")
	procReleaseDC        = cursorU32.NewProc("ReleaseDC")

	procGetObjectW   = cursorGDI.NewProc("GetObjectW")
	procGetDIBits    = cursorGDI.NewProc("GetDIBits")
	procDeleteObject = cursorGDI.NewProc("DeleteObject")

	systemCursorsOnce sync.Once
	systemCursors     map[uintptr]string

	cursorCacheMu  sync.Mutex
	cursorCache    = map[uintptr]CursorState{}
	customKeySeq   atomic.Uint64
)

func loadSystemCursors() map[uintptr]string {
	systemCursorsOnce.Do(func() {
		systemCursors = make(map[uintptr]string, 16)
		if procLoadCursorW.Find() != nil {
			return
		}
		specs := []struct {
			id    uintptr
			shape string
		}{
			{32512, "default"},     // IDC_ARROW
			{32513, "text"},        // IDC_IBEAM
			{32514, "wait"},        // IDC_WAIT
			{32515, "crosshair"},   // IDC_CROSS
			{32516, "n-resize"},    // IDC_UPARROW
			{32642, "nwse-resize"}, // IDC_SIZENWSE
			{32643, "nesw-resize"}, // IDC_SIZENESW
			{32644, "ew-resize"},   // IDC_SIZEWE
			{32645, "ns-resize"},   // IDC_SIZENS
			{32646, "move"},        // IDC_SIZEALL
			{32648, "not-allowed"}, // IDC_NO
			{32649, "pointer"},     // IDC_HAND
			{32650, "progress"},    // IDC_APPSTARTING
			{32651, "help"},        // IDC_HELP
			{32671, "pointer"},     // IDC_PIN
			{32672, "pointer"},     // IDC_PERSON
		}
		for _, spec := range specs {
			h, _, _ := procLoadCursorW.Call(0, spec.id)
			if h != 0 {
				systemCursors[h] = spec.shape
			}
		}
	})
	return systemCursors
}

func (n *nativeInput) cursorSupported() bool {
	return procGetCursorInfo.Find() == nil
}

func (n *nativeInput) readCursor() (CursorState, bool) {
	if procGetCursorInfo.Find() != nil {
		return CursorState{}, false
	}
	var ci winCursorInfo
	ci.cbSize = uint32(unsafe.Sizeof(ci))
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 && n.openInputDesktop != nil && n.setThreadDesktop != nil && n.getThreadDesktop != nil && n.getCurrentThread != nil {
		// Under LocalSystem (LinzhuoService), attach temporarily to the active
		// input desktop so cursor changes remain readable across desktop switches.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		const desktopAllAccess = 0x000F01FF
		if h, _, _ := n.openInputDesktop.Call(0, 0, desktopAllAccess); h != 0 {
			tid, _, _ := n.getCurrentThread.Call()
			orig, _, _ := n.getThreadDesktop.Call(tid)
			if orig != 0 && orig != h {
				if ok, _, _ := n.setThreadDesktop.Call(h); ok != 0 {
					defer n.setThreadDesktop.Call(orig)
					defer n.closeDesktop.Call(h)
					ci = winCursorInfo{cbSize: uint32(unsafe.Sizeof(ci))}
					r, _, _ = procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
				} else {
					_, _, _ = n.closeDesktop.Call(h)
				}
			} else {
				_, _, _ = n.closeDesktop.Call(h)
			}
		}
	}
	if r == 0 {
		return CursorState{}, false
	}

	if ci.flags&winCursorShowing == 0 {
		mousePresent := uintptr(1)
		if procGetSystemMetrics.Find() == nil {
			mousePresent, _, _ = procGetSystemMetrics.Call(smMousePresent)
		}
		// Headless PCs without a physical USB mouse report flags=0 even when
		// the desktop is active; only report "none" when a physical mouse is
		// present and an application explicitly hid the cursor (hCursor == 0).
		if mousePresent != 0 && ci.flags == 0 && ci.hCursor == 0 {
			return CursorState{Key: cursorKeyHidden, Shape: "none"}, true
		}
		if ci.hCursor == 0 {
			return CursorState{Key: cursorKeyDefault, Shape: "default"}, true
		}
	}

	if ci.hCursor == 0 {
		return CursorState{Key: cursorKeyDefault, Shape: "default"}, true
	}

	if shape, ok := loadSystemCursors()[ci.hCursor]; ok {
		return CursorState{Key: (uint64(ci.hCursor) << 2) | 3, Shape: shape}, true
	}

	cursorCacheMu.Lock()
	if cached, ok := cursorCache[ci.hCursor]; ok {
		cursorCacheMu.Unlock()
		return cached, true
	}
	cursorCacheMu.Unlock()

	custom, ok := extractCustomCursor(ci.hCursor)
	if !ok {
		custom = CursorState{Key: (uint64(ci.hCursor) << 2) | 3, Shape: "default"}
	}

	cursorCacheMu.Lock()
	if len(cursorCache) >= cursorCacheLimit {
		clear(cursorCache)
	}
	cursorCache[ci.hCursor] = custom
	cursorCacheMu.Unlock()
	return custom, true
}

func extractCustomCursor(hCursor uintptr) (CursorState, bool) {
	if procGetIconInfo.Find() != nil || procGetObjectW.Find() != nil || procGetDIBits.Find() != nil || procDeleteObject.Find() != nil {
		return CursorState{}, false
	}
	var ii winIconInfo
	ok, _, _ := procGetIconInfo.Call(hCursor, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		return CursorState{}, false
	}
	if ii.hbmMask != 0 {
		defer procDeleteObject.Call(ii.hbmMask)
	}
	if ii.hbmColor != 0 {
		defer procDeleteObject.Call(ii.hbmColor)
	}

	hdc := uintptr(0)
	if procGetDC.Find() == nil && procReleaseDC.Find() == nil {
		hdc, _, _ = procGetDC.Call(0)
		if hdc != 0 {
			defer procReleaseDC.Call(0, hdc)
		}
	}
	if hdc == 0 {
		return CursorState{}, false
	}

	var img *image.NRGBA
	if ii.hbmColor != 0 {
		img = decodeColorCursorBitmap(hdc, ii.hbmColor, ii.hbmMask)
	} else if ii.hbmMask != 0 {
		img = decodeMonochromeCursorBitmap(hdc, ii.hbmMask)
	}
	if img == nil {
		return CursorState{}, false
	}

	hotX := int(ii.xHotspot)
	hotY := int(ii.yHotspot)
	img, hotX, hotY = normalizeCursorImage(img, hotX, hotY)
	if !hasVisiblePixels(img) {
		return CursorState{}, false
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil || buf.Len() == 0 || buf.Len() > 24*1024 {
		return CursorState{}, false
	}
	seq := customKeySeq.Add(1)
	return CursorState{
		Key:   (seq << 3) | 4,
		Shape: "custom",
		Data:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
		HotX:  hotX,
		HotY:  hotY,
	}, true
}

func readBitmapBGRA(hdc, hbm uintptr) (width, height int, pixels []byte, ok bool) {
	var bm winBitmap
	r, _, _ := procGetObjectW.Call(hbm, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
	if r == 0 || bm.bmWidth <= 0 || bm.bmHeight <= 0 || bm.bmWidth > 256 || bm.bmHeight > 512 {
		return 0, 0, nil, false
	}
	w, h := int(bm.bmWidth), int(bm.bmHeight)
	hdr := winBitmapInfoHeader{
		biSize:     uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		biWidth:    int32(w),
		biHeight:   -int32(h), // top-down DIB
		biPlanes:   1,
		biBitCount: 32,
	}
	buf := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(
		hdc,
		hbm,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&hdr)),
		0, // DIB_RGB_COLORS
	)
	if lines == 0 {
		return 0, 0, nil, false
	}
	return w, h, buf, true
}

func decodeColorCursorBitmap(hdc, hbmColor, hbmMask uintptr) *image.NRGBA {
	w, h, colorBGRA, ok := readBitmapBGRA(hdc, hbmColor)
	if !ok {
		return nil
	}
	hasAlpha := false
	for i := 3; i < len(colorBGRA); i += 4 {
		if colorBGRA[i] != 0 {
			hasAlpha = true
			break
		}
	}
	var maskBGRA []byte
	if !hasAlpha && hbmMask != 0 {
		mw, mh, m, mok := readBitmapBGRA(hdc, hbmMask)
		if mok && mw == w && mh >= h {
			maskBGRA = m
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (y*w + x) * 4
			b, g, r, a := colorBGRA[idx], colorBGRA[idx+1], colorBGRA[idx+2], colorBGRA[idx+3]
			if hasAlpha {
				// Windows 32-bpp ARGB cursor bitmaps may store premultiplied or straight alpha;
				// un-premultiply safely when RGB <= A and A < 255.
				if a > 0 && a < 255 && r <= a && g <= a && b <= a {
					r = uint8(min(255, int(r)*255/int(a)))
					g = uint8(min(255, int(g)*255/int(a)))
					b = uint8(min(255, int(b)*255/int(a)))
				}
			} else if maskBGRA != nil {
				if maskBGRA[idx] == 0 && maskBGRA[idx+1] == 0 && maskBGRA[idx+2] == 0 {
					a = 255
				} else {
					a = 0
				}
			} else {
				a = 255
			}
			out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}
	return out
}

func decodeMonochromeCursorBitmap(hdc, hbmMask uintptr) *image.NRGBA {
	w, totalH, maskBGRA, ok := readBitmapBGRA(hdc, hbmMask)
	if !ok || totalH < 2 || totalH%2 != 0 {
		return nil
	}
	h := totalH / 2
	return decodeAndXorMask(w, h, maskBGRA)
}

func decodeAndXorMask(w, h int, maskBGRA []byte) *image.NRGBA {
	if w <= 0 || h <= 0 || len(maskBGRA) < w*h*2*4 {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	type pt struct{ x, y int }
	var inverted []pt
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			andIdx := (y*w + x) * 4
			xorIdx := ((y+h)*w + x) * 4
			andOn := maskBGRA[andIdx] != 0 || maskBGRA[andIdx+1] != 0 || maskBGRA[andIdx+2] != 0
			xorOn := maskBGRA[xorIdx] != 0 || maskBGRA[xorIdx+1] != 0 || maskBGRA[xorIdx+2] != 0
			switch {
			case !andOn && !xorOn:
				out.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			case !andOn && xorOn:
				out.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			case andOn && xorOn:
				// Inverted screen pixel (classic monochrome I-beam / crosshair):
				// draw crisp dark core and add a subtle white halo around transparent neighbors.
				out.SetNRGBA(x, y, color.NRGBA{R: 16, G: 16, B: 16, A: 245})
				inverted = append(inverted, pt{x, y})
			default:
				out.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
	for _, p := range inverted {
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if dx == 0 && dy == 0 {
					continue
				}
				nx, ny := p.x+dx, p.y+dy
				if nx >= 0 && nx < w && ny >= 0 && ny < h && out.NRGBAAt(nx, ny).A == 0 {
					out.SetNRGBA(nx, ny, color.NRGBA{R: 255, G: 255, B: 255, A: 190})
				}
			}
		}
	}
	return out
}

func normalizeCursorImage(src *image.NRGBA, hotX, hotY int) (*image.NRGBA, int, int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := 1.0
	if procGetSystemMetrics.Find() == nil {
		if sysW, _, _ := procGetSystemMetrics.Call(smCxCursor); sysW > 32 && sysW <= 256 {
			scale = 32.0 / float64(sysW)
		}
	}
	targetW := int(math.Round(float64(w) * scale))
	targetH := int(math.Round(float64(h) * scale))
	if targetW > maxCustomCursor || targetH > maxCustomCursor {
		fit := math.Min(float64(maxCustomCursor)/float64(targetW), float64(maxCustomCursor)/float64(targetH))
		scale *= fit
		targetW = int(math.Round(float64(w) * scale))
		targetH = int(math.Round(float64(h) * scale))
	}
	targetW = max(1, targetW)
	targetH = max(1, targetH)
	if targetW == w && targetH == h {
		return src, clampInt(hotX, 0, w-1), clampInt(hotY, 0, h-1)
	}
	dst := resizeNRGBABilinear(src, targetW, targetH)
	nx := clampInt(int(math.Round(float64(hotX)*float64(targetW)/float64(w))), 0, targetW-1)
	ny := clampInt(int(math.Round(float64(hotY)*float64(targetH)/float64(h))), 0, targetH-1)
	return dst, nx, ny
}

func resizeNRGBABilinear(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		y0 := clampInt(int(math.Floor(sy)), 0, srcH-1)
		y1 := clampInt(y0+1, 0, srcH-1)
		fy := sy - math.Floor(sy)
		if sy < 0 {
			fy = 0
		}
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			x0 := clampInt(int(math.Floor(sx)), 0, srcW-1)
			x1 := clampInt(x0+1, 0, srcW-1)
			fx := sx - math.Floor(sx)
			if sx < 0 {
				fx = 0
			}
			c00 := src.NRGBAAt(x0, y0)
			c10 := src.NRGBAAt(x1, y0)
			c01 := src.NRGBAAt(x0, y1)
			c11 := src.NRGBAAt(x1, y1)

			// Interpolate in premultiplied alpha space so dark cursor edges do not fringe.
			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy
			a00, a10, a01, a11 := float64(c00.A)/255, float64(c10.A)/255, float64(c01.A)/255, float64(c11.A)/255
			a := w00*a00 + w10*a10 + w01*a01 + w11*a11
			if a <= 1.0/512.0 {
				continue
			}
			pr := w00*float64(c00.R)*a00 + w10*float64(c10.R)*a10 + w01*float64(c01.R)*a01 + w11*float64(c11.R)*a11
			pg := w00*float64(c00.G)*a00 + w10*float64(c10.G)*a10 + w01*float64(c01.G)*a01 + w11*float64(c11.G)*a11
			pb := w00*float64(c00.B)*a00 + w10*float64(c10.B)*a10 + w01*float64(c01.B)*a01 + w11*float64(c11.B)*a11
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(clampInt(int(math.Round(pr/a)), 0, 255)),
				G: uint8(clampInt(int(math.Round(pg/a)), 0, 255)),
				B: uint8(clampInt(int(math.Round(pb/a)), 0, 255)),
				A: uint8(clampInt(int(math.Round(a*255)), 0, 255)),
			})
		}
	}
	return dst
}

func hasVisiblePixels(img *image.NRGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] >= 16 {
			return true
		}
	}
	return false
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
