package mcp

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"time"
)

// CaptureRegion describes a sub-rectangle of the remote screen to crop at full
// native sharpness before optional downscaling to max_width.
type CaptureRegion struct {
	X               float64 `json:"x"`
	Y               float64 `json:"y"`
	Width           float64 `json:"width"`
	Height          float64 `json:"height"`
	CoordinateSpace string  `json:"coordinate_space,omitempty"`
}

// CropMeta reports exact pixel and normalized bounds of a cropped capture
// relative to the full remote screen so callers can map coordinates accurately.
type CropMeta struct {
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	NormX  float64 `json:"norm_x"`
	NormY  float64 `json:"norm_y"`
	NormW  float64 `json:"norm_w"`
	NormH  float64 `json:"norm_h"`
}

// WaitForChangeOptions configures wait_for_change polling.
type WaitForChangeOptions struct {
	TimeoutMs      int
	PollIntervalMs int
	Threshold      float64
	Region         *CaptureRegion
	MaxWidth       int
	Format         string
}

// WaitForChangeResult holds the frame and change metrics returned by wait_for_change.
type WaitForChangeResult struct {
	Frame     CapturedFrame
	Changed   bool
	ElapsedMs int64
	DiffRatio float64
}

// DisplayInfo describes one remote monitor reported by the host.
type DisplayInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	X       int    `json:"x,omitempty"`
	Y       int    `json:"y,omitempty"`
	Primary bool   `json:"primary,omitempty"`
	Virtual bool   `json:"virtual,omitempty"`
}

// DisplayListResult describes all monitors on the connected remote device.
type DisplayListResult struct {
	Active           string        `json:"active"`
	CanSwitchDisplay bool          `json:"can_switch_display"`
	Displays         []DisplayInfo `json:"displays"`
}

// SwitchDisplayResult describes the result of switching active remote monitor.
type SwitchDisplayResult struct {
	Display  string        `json:"display"`
	Active   string        `json:"active"`
	Message  string        `json:"message,omitempty"`
	Displays []DisplayInfo `json:"displays,omitempty"`
}

// RemoteWindow describes one sanitized visible top-level window on the remote desktop.
type RemoteWindow struct {
	ID        string `json:"id"`
	App       string `json:"app"`
	Title     string `json:"title"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Active    bool   `json:"active"`
	Minimized bool   `json:"minimized"`
	Sensitive bool   `json:"sensitive"`
	Category  string `json:"category,omitempty"`
}

// FocusWindowRequest specifies how to locate a non-sensitive window to activate.
type FocusWindowRequest struct {
	WindowID      string `json:"windowId,omitempty"`
	App           string `json:"app,omitempty"`
	TitleContains string `json:"titleContains,omitempty"`
}

// RemoteFileEntry describes one non-sensitive file or folder returned by list_files.
type RemoteFileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

// FileListResult holds the entries returned by list_files.
type FileListResult struct {
	Dir       string            `json:"dir"`
	Entries   []RemoteFileEntry `json:"entries"`
	Truncated bool              `json:"truncated,omitempty"`
}

// ForegroundStatus holds the sanitized foreground sensitivity classification.
type ForegroundStatus struct {
	Supported bool   `json:"supported"`
	Sensitive bool   `json:"sensitive"`
	App       string `json:"app,omitempty"`
	Category  string `json:"category,omitempty"`
}

// Optional SessionBackend extension interfaces keep existing test fakes compatible
// while letting both HubSession and WebRTCSession expose enhanced capabilities.

type RegionCaptureBackend interface {
	CaptureRegion(ctx context.Context, maxWidth int, format string, region *CaptureRegion) (CapturedFrame, error)
}

type WaitForChangeBackend interface {
	WaitForChange(ctx context.Context, opts WaitForChangeOptions) (WaitForChangeResult, error)
}

type ClipboardWriteOnlyBackend interface {
	ClipboardWriteOnly(ctx context.Context, text string) error
}

type DisplayControlBackend interface {
	ListDisplays(ctx context.Context) (DisplayListResult, error)
	SwitchDisplay(ctx context.Context, displayID string) (SwitchDisplayResult, error)
}

type WindowControlBackend interface {
	ListWindows(ctx context.Context) ([]RemoteWindow, error)
	FocusWindow(ctx context.Context, req FocusWindowRequest) (*RemoteWindow, error)
}

type FileListBackend interface {
	ListFiles(ctx context.Context, dir string, limit int) (FileListResult, error)
}

type ForegroundGuardBackend interface {
	CheckForeground(ctx context.Context) (ForegroundStatus, error)
}

// ResolveRegionPixels converts a CaptureRegion (normalized or pixel coordinates)
// into clamped pixel bounds against frameW x frameH.
func ResolveRegionPixels(r *CaptureRegion, frameW, frameH int) (CropMeta, error) {
	if r == nil {
		return CropMeta{}, errors.New("region is nil")
	}
	if frameW <= 0 || frameH <= 0 {
		return CropMeta{}, errors.New("frame dimensions unavailable for region crop")
	}
	if math.IsNaN(r.X) || math.IsInf(r.X, 0) || math.IsNaN(r.Y) || math.IsInf(r.Y, 0) ||
		math.IsNaN(r.Width) || math.IsInf(r.Width, 0) || math.IsNaN(r.Height) || math.IsInf(r.Height, 0) {
		return CropMeta{}, errors.New("region coordinates must be finite numbers")
	}
	if r.Width <= 0 || r.Height <= 0 || r.X < 0 || r.Y < 0 {
		return CropMeta{}, errors.New("region requires x>=0, y>=0, width>0, height>0")
	}
	space := strings.ToLower(strings.TrimSpace(r.CoordinateSpace))
	if space == "" {
		space = "auto"
	}
	var isNorm bool
	switch space {
	case "normalized":
		if r.X > 1 || r.Y > 1 || r.Width > 1 || r.Height > 1 {
			return CropMeta{}, errors.New("normalized region values must be within [0, 1]")
		}
		isNorm = true
	case "pixels":
		isNorm = false
	case "auto":
		isNorm = r.X <= 1 && r.Y <= 1 && r.Width <= 1 && r.Height <= 1
	default:
		return CropMeta{}, errors.New("region coordinate_space must be auto, normalized, or pixels")
	}

	var sx, sy, sw, sh int
	if isNorm {
		sx = int(math.Round(r.X * float64(frameW)))
		sy = int(math.Round(r.Y * float64(frameH)))
		sw = int(math.Round(r.Width * float64(frameW)))
		sh = int(math.Round(r.Height * float64(frameH)))
	} else {
		sx = int(math.Round(r.X))
		sy = int(math.Round(r.Y))
		sw = int(math.Round(r.Width))
		sh = int(math.Round(r.Height))
	}
	if sx < 0 {
		sx = 0
	}
	if sy < 0 {
		sy = 0
	}
	if sx >= frameW {
		sx = frameW - 1
	}
	if sy >= frameH {
		sy = frameH - 1
	}
	if sw < 1 {
		sw = 1
	}
	if sh < 1 {
		sh = 1
	}
	if sx+sw > frameW {
		sw = frameW - sx
	}
	if sy+sh > frameH {
		sh = frameH - sy
	}
	return CropMeta{
		X:      sx,
		Y:      sy,
		Width:  sw,
		Height: sh,
		NormX:  float64(sx) / float64(frameW),
		NormY:  float64(sy) / float64(frameH),
		NormW:  float64(sw) / float64(frameW),
		NormH:  float64(sh) / float64(frameH),
	}, nil
}

// CropCapturedFrame crops an already-decoded JPEG/PNG frame in pure Go and
// optionally scales down to maxWidth. Used as universal fallback for Direct
// WebRTC sessions and test backends.
func CropCapturedFrame(frame CapturedFrame, region *CaptureRegion, maxWidth int, format string) (CapturedFrame, error) {
	if region == nil {
		return frame, nil
	}
	img, _, err := image.Decode(bytes.NewReader(frame.Data))
	if err != nil {
		return CapturedFrame{}, errors.New("failed to decode captured frame for cropping")
	}
	bounds := img.Bounds()
	fw, fh := bounds.Dx(), bounds.Dy()
	crop, err := ResolveRegionPixels(region, fw, fh)
	if err != nil {
		return CapturedFrame{}, err
	}

	dstRect := image.Rect(0, 0, crop.Width, crop.Height)
	cropped := image.NewRGBA(dstRect)
	draw.Draw(cropped, dstRect, img, image.Pt(bounds.Min.X+crop.X, bounds.Min.Y+crop.Y), draw.Src)

	outImg := image.Image(cropped)
	outW, outH := crop.Width, crop.Height
	maxWidth = clampCaptureWidth(maxWidth)
	if outW > maxWidth {
		scale := float64(maxWidth) / float64(outW)
		newW := maxWidth
		newH := max(1, int(math.Round(float64(outH)*scale)))
		scaled := image.NewRGBA(image.Rect(0, 0, newW, newH))
		for y := 0; y < newH; y++ {
			srcY := min(outH-1, int(float64(y)/scale))
			for x := 0; x < newW; x++ {
				srcX := min(outW-1, int(float64(x)/scale))
				scaled.SetRGBA(x, y, cropped.RGBAAt(srcX, srcY))
			}
		}
		outImg = scaled
		outW, outH = newW, newH
	}

	format = normalizeCaptureFormat(format)
	var buf bytes.Buffer
	mimeType := "image/jpeg"
	if format == "png" {
		mimeType = "image/png"
		if err := png.Encode(&buf, outImg); err != nil {
			return CapturedFrame{}, err
		}
	} else {
		if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: 85}); err != nil {
			return CapturedFrame{}, err
		}
	}
	ts := frame.Captured
	if ts.IsZero() {
		ts = time.Now()
	}
	return CapturedFrame{
		Data:        buf.Bytes(),
		MimeType:    mimeType,
		Width:       outW,
		Height:      outH,
		FrameWidth:  fw,
		FrameHeight: fh,
		Crop:        &crop,
		Captured:    ts,
	}, nil
}

// ComputeImageDiffRatio compares two encoded JPEG/PNG images by downsampling
// both onto a 64x36 grid and returning the mean normalized RGB difference [0..1].
func ComputeImageDiffRatio(dataA, dataB []byte) (float64, error) {
	imgA, _, err := image.Decode(bytes.NewReader(dataA))
	if err != nil {
		return 0, err
	}
	imgB, _, err := image.Decode(bytes.NewReader(dataB))
	if err != nil {
		return 0, err
	}
	const gw, gh = 64, 36
	bA, bB := imgA.Bounds(), imgB.Bounds()
	if bA.Dx() <= 0 || bA.Dy() <= 0 || bB.Dx() <= 0 || bB.Dy() <= 0 {
		return 0, nil
	}
	var sum float64
	for y := 0; y < gh; y++ {
		ay := bA.Min.Y + (y*bA.Dy())/gh
		by := bB.Min.Y + (y*bB.Dy())/gh
		for x := 0; x < gw; x++ {
			ax := bA.Min.X + (x*bA.Dx())/gw
			bx := bB.Min.X + (x*bB.Dx())/gw
			r1, g1, b1, _ := imgA.At(ax, ay).RGBA()
			r2, g2, b2, _ := imgB.At(bx, by).RGBA()
			dr := math.Abs(float64(r1>>8) - float64(r2>>8))
			dg := math.Abs(float64(g1>>8) - float64(g2>>8))
			db := math.Abs(float64(b1>>8) - float64(b2>>8))
			sum += (dr + dg + db) / (3 * 255)
		}
	}
	return sum / float64(gw*gh), nil
}
