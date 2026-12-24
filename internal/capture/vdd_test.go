package capture

import (
	"errors"
	"testing"
)

func TestMissingDXGIStillTriesGDI(t *testing.T) {
	missing := isNoDXGIOutputError(errors.New("FFmpeg: Failed to enumerate DXGI output 0"))
	if !skipMissingOutput("windows", missing, false) || skipMissingOutput("windows", missing, true) {
		t.Fatal("missing output must skip repeated ddagrab attempts and keep gdigrab")
	}
	if skipMissingOutput("windows", false, false) || skipMissingOutput("linux", missing, false) {
		t.Fatal("other capture paths must remain available")
	}
}

func TestChooseVirtualDisplayTarget(t *testing.T) {
	// Wired + HW GPU + 2K controller -> native 2560x1440@60
	got := ChooseVirtualDisplayTarget(2560, 1440, "wired", "wired", "nvidia")
	if got != (DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60}) {
		t.Fatalf("wired 2K nvidia = %+v", got)
	}
	// Wired + HW GPU + 4K controller -> native 3840x2160@60
	got = ChooseVirtualDisplayTarget(3840, 2160, "wired", "wired", "amd")
	if got != (DisplayModeSpec{Width: 3840, Height: 2160, Hz: 60}) {
		t.Fatalf("wired 4K amd = %+v", got)
	}
	// Wi-Fi + NVIDIA + 4K controller -> capped at 2K60
	got = ChooseVirtualDisplayTarget(3840, 2160, "wired", "wifi", "nvidia")
	if got != (DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60}) {
		t.Fatalf("wifi 4K nvidia = %+v", got)
	}
	// Wi-Fi + Intel + 2K 16:10 controller -> capped at 1920x1200@60
	got = ChooseVirtualDisplayTarget(2560, 1600, "wifi", "wired", "intel")
	if got != (DisplayModeSpec{Width: 1920, Height: 1200, Hz: 60}) {
		t.Fatalf("wifi 16:10 intel = %+v", got)
	}
	// Software GPU -> 1080p30 wired / 720p30 wifi
	got = ChooseVirtualDisplayTarget(2560, 1440, "wired", "wired", "software")
	if got != (DisplayModeSpec{Width: 1920, Height: 1080, Hz: 30}) {
		t.Fatalf("wired software = %+v", got)
	}
	got = ChooseVirtualDisplayTarget(2560, 1440, "wifi", "wired", "software")
	if got != (DisplayModeSpec{Width: 1280, Height: 720, Hz: 30}) {
		t.Fatalf("wifi software = %+v", got)
	}
	// Missing viewer dimensions -> universal 1080p60
	got = ChooseVirtualDisplayTarget(0, 0, "wired", "unknown", "nvidia")
	if got != (DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}) {
		t.Fatalf("unknown viewer = %+v", got)
	}
}

func TestChooseBestDisplayMode(t *testing.T) {
	modes := []DisplayModeSpec{
		{1280, 720, 60},
		{1920, 1080, 60},
		{1920, 1080, 120},
		{2560, 1440, 60},
		{2560, 1600, 60},
		{3840, 2160, 60},
	}
	// Exact match prefers requested 60Hz over 120Hz.
	got, ok := ChooseBestDisplayMode(modes, DisplayModeSpec{1920, 1080, 60})
	if !ok || got != (DisplayModeSpec{1920, 1080, 60}) {
		t.Fatalf("exact 1080p60 = %+v ok=%v", got, ok)
	}
	// Exact 2K match.
	got, ok = ChooseBestDisplayMode(modes, DisplayModeSpec{2560, 1440, 60})
	if !ok || got != (DisplayModeSpec{2560, 1440, 60}) {
		t.Fatalf("exact 2K = %+v ok=%v", got, ok)
	}
	// Non-standard 16:10 laptop resolution (2880x1800) picks 2560x1600 (same 16:10 ratio, <= target).
	got, ok = ChooseBestDisplayMode(modes, DisplayModeSpec{2880, 1800, 60})
	if !ok || got != (DisplayModeSpec{2560, 1600, 60}) {
		t.Fatalf("2880x1800 -> %+v, want 2560x1600@60", got)
	}
}

func TestEncodeVDDRemoveIndex(t *testing.T) {
	if got := encodeVDDRemoveIndex(0); got != [2]byte{0x00, 0x00} {
		t.Fatalf("index 0 = %x", got)
	}
	if got := encodeVDDRemoveIndex(1); got != [2]byte{0x00, 0x01} {
		t.Fatalf("index 1 = %x", got)
	}
	if got := encodeVDDRemoveIndex(0x0102); got != [2]byte{0x01, 0x02} {
		t.Fatalf("index 0x0102 = %x", got)
	}
}

func TestIsNoRTPTimeoutError(t *testing.T) {
	if !isNoRTPTimeoutError(errors.New("FFmpeg (h264_nvenc): no RTP packets within 6s: i/o timeout")) {
		t.Fatalf("expected timeout error to match")
	}
	if isNoRTPTimeoutError(errors.New("FFmpeg (h264_nvenc): failed to enumerate DXGI output")) {
		t.Fatalf("did not expect DXGI error to match")
	}
	if isNoRTPTimeoutError(nil) {
		t.Fatalf("did not expect nil to match")
	}
}
