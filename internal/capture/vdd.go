package capture

import (
	"math"
	"strings"
)

// DisplayModeSpec describes one display resolution and refresh rate mode.
type DisplayModeSpec struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	Hz     int `json:"hz"`
}

// DefaultVirtualDisplayModes lists the 5 optimal custom modes seeded into the
// Parsec Virtual Display Driver registry during elevated setup.
var DefaultVirtualDisplayModes = []DisplayModeSpec{
	{Width: 1920, Height: 1080, Hz: 60},
	{Width: 2560, Height: 1440, Hz: 60},
	{Width: 3840, Height: 2160, Hz: 60},
	{Width: 2560, Height: 1600, Hz: 60},
	{Width: 1920, Height: 1200, Hz: 60},
}

// ChooseVirtualDisplayTarget picks the optimal virtual monitor resolution and
// refresh rate for a headless host based on the connecting controller's screen
// geometry, both ends' network links, and the host's GPU vendor.
func ChooseVirtualDisplayTarget(viewerW, viewerH int, hostLink, viewerLink, gpuVendor string) DisplayModeSpec {
	anyWiFi := strings.EqualFold(hostLink, "wifi") || strings.EqualFold(viewerLink, "wifi")
	isSoftware := strings.EqualFold(gpuVendor, "software")

	if isSoftware {
		if anyWiFi {
			return DisplayModeSpec{Width: 1280, Height: 720, Hz: 30}
		}
		return DisplayModeSpec{Width: 1920, Height: 1080, Hz: 30}
	}

	if viewerW < 640 || viewerH < 480 {
		// Controller did not report its screen size: choose universal 1080p60.
		return DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}
	}

	w := clampEven(viewerW, 1280, 3840)
	h := clampEven(viewerH, 720, 2160)
	is16x10 := float64(w)/float64(h) < 1.68 && float64(w)/float64(h) > 1.50

	if anyWiFi {
		if strings.EqualFold(gpuVendor, "nvidia") {
			// NVIDIA zero-copy NVENC handles 2K60 smoothly over Wi-Fi; cap 4K down to 2K.
			if w > 2560 || h > 1600 {
				if is16x10 {
					return DisplayModeSpec{Width: 2560, Height: 1600, Hz: 60}
				}
				return DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60}
			}
			return DisplayModeSpec{Width: w, Height: h, Hz: 60}
		}
		// Non-NVIDIA over Wi-Fi: cap at 1080p60 / 1920x1200@60 to avoid Wi-Fi bursts.
		if w > 1920 || h > 1200 {
			if is16x10 {
				return DisplayModeSpec{Width: 1920, Height: 1200, Hz: 60}
			}
			return DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}
		}
		return DisplayModeSpec{Width: w, Height: h, Hz: 60}
	}

	// Wired LAN with hardware GPU: match the controller monitor natively up to 4K60.
	return DisplayModeSpec{Width: w, Height: h, Hz: 60}
}

// ChooseBestDisplayMode picks the closest supported mode from the virtual
// monitor's enumerated mode list for the requested target resolution & Hz.
func ChooseBestDisplayMode(supported []DisplayModeSpec, want DisplayModeSpec) (DisplayModeSpec, bool) {
	if len(supported) == 0 {
		return DisplayModeSpec{}, false
	}
	wantRatio := float64(want.Width) / float64(max(want.Height, 1))
	wantArea := float64(want.Width * want.Height)

	best := supported[0]
	bestScore := math.MaxFloat64
	for _, m := range supported {
		if m.Width < 800 || m.Height < 600 || m.Hz <= 0 {
			continue
		}
		var score float64
		if m.Width == want.Width && m.Height == want.Height {
			// Exact resolution match always beats any different resolution.
			score = math.Abs(float64(m.Hz-want.Hz)) * 0.01
		} else {
			ratio := float64(m.Width) / float64(m.Height)
			ratioDiff := math.Abs(ratio - wantRatio)
			area := float64(m.Width * m.Height)
			areaPenalty := math.Abs(area-wantArea) / max(wantArea, 1)
			// Slightly prefer not exceeding the requested dimensions.
			overPenalty := 0.0
			if m.Width > want.Width || m.Height > want.Height {
				overPenalty = 0.35
			}
			hzPenalty := math.Abs(float64(m.Hz-want.Hz)) * 0.005
			score = 10.0 + ratioDiff*25.0 + areaPenalty*5.0 + overPenalty + hzPenalty
		}
		if score < bestScore {
			bestScore = score
			best = m
		}
	}
	return best, true
}

func clampEven(v, lo, hi int) int {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	return v &^ 1
}

// encodeVDDRemoveIndex encodes a Parsec VDD display index in big-endian uint16
// layout as expected by VDD_IOCTL_REMOVE.
func encodeVDDRemoveIndex(index int) [2]byte {
	return [2]byte{byte((index >> 8) & 0xff), byte(index & 0xff)}
}

// SupportsVirtualDisplay reports whether the current host can attach an
// on-demand virtual display (Parsec VDD on Windows, driverless CGVirtualDisplay
// on macOS 12+).
func SupportsVirtualDisplay() bool {
	ok, _ := VDDStatus()
	return ok
}

// VirtualDisplayStatus reports whether the host's virtual display backend is
// ready along with a human-readable backend description.
func VirtualDisplayStatus() (bool, string) {
	return VDDStatus()
}
