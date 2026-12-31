package capture

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestChroma444BitrateBudgetBoostAndCap(t *testing.T) {
	if got := Chroma444BitrateKbps(10_000); got != 13_500 {
		t.Fatalf("Chroma444BitrateKbps(10000) = %d, want 13500", got)
	}
	if got := Chroma444BitrateKbps(14_000); got != 18_900 {
		t.Fatalf("Chroma444BitrateKbps(14000) = %d, want 18900", got)
	}
	if got := Chroma444BitrateKbps(40_000); got != 45_000 {
		t.Fatalf("Chroma444BitrateKbps(40000) = %d, want 45000 cap", got)
	}
	if got := Chroma444BitrateKbps(50_000); got != 50_000 {
		t.Fatalf("Chroma444BitrateKbps(50000) = %d, want 50000 preserved", got)
	}
}

func TestFFmpegArgsUnchangedWhenChroma444Disabled(t *testing.T) {
	cfg := Config{
		Codec:       CodecH265,
		Chroma444:   false,
		Display:     "0",
		Width:       2560,
		Height:      1440,
		FPS:         60,
		BitrateKbps: 14_000,
		nativeSize:  true,
	}
	nvencGPU := hevcEncoderCandidates("windows")["hevc_nvenc"][0]
	args := ffmpegArgs("windows", cfg, nvencGPU, "127.0.0.1:50000")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"ddagrab=output_idx=0:framerate=60:draw_mouse=1,setsar=1",
		"-c:v hevc_nvenc",
		"-profile:v main",
		"-maxrate 14000k",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("4:2:0 default pipeline missing %q:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"yuv444p", "rext", "high444p", "hwdownload"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("4:2:0 default pipeline unexpectedly contains %q:\n%s", forbidden, joined)
		}
	}
	// ApplyChroma444Args must be an exact no-op when Chroma444 is false.
	unchanged := ApplyChroma444Args(args, cfg, "hevc_nvenc")
	if !slices.Equal(args, unchanged) {
		t.Fatalf("ApplyChroma444Args modified args when Chroma444=false")
	}
}

func TestFFmpegArgsChroma444Pipelines(t *testing.T) {
	t.Run("Windows HEVC NVENC disables NV12 zero-copy and enables rext yuv444p", func(t *testing.T) {
		cfg := Config{
			Codec:       CodecH265,
			Chroma444:   true,
			Display:     "0",
			Width:       2560,
			Height:      1440,
			FPS:         60,
			BitrateKbps: 10_000,
			nativeSize:  false,
		}
		// Even when passed a gpuFrames candidate directly, ffmpegBaseArgs
		// disables NV12-only scale_d3d11 and downloads BGRA -> yuv444p.
		nvencGPU := hevcEncoderCandidates("windows")["hevc_nvenc"][0]
		joined := strings.Join(ffmpegArgs("windows", cfg, nvencGPU, "127.0.0.1:50000"), " ")
		for _, want := range []string{
			"hwdownload,format=bgra,",
			"format=yuv444p,setsar=1",
			"-c:v hevc_nvenc",
			"-profile:v rext",
			"-pix_fmt yuv444p",
			"-maxrate 13500k",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("HEVC 4:4:4 args missing %q:\n%s", want, joined)
			}
		}
		for _, forbidden := range []string{"scale_d3d11", "format=nv12", "-profile:v main"} {
			if strings.Contains(joined, forbidden) {
				t.Errorf("HEVC 4:4:4 args unexpectedly contain %q:\n%s", forbidden, joined)
			}
		}
	})

	t.Run("Windows H264 NVENC uses high444p and yuv444p", func(t *testing.T) {
		cfg := Config{
			Codec:       CodecH264,
			Chroma444:   true,
			Display:     "0",
			Width:       1920,
			Height:      1080,
			FPS:         60,
			BitrateKbps: 10_000,
			H264Profile: "high",
			H264Level:   42,
			nativeSize:  true,
		}
		nvenc := encoderCandidates("windows")["h264_nvenc"][2]
		joined := strings.Join(ffmpegArgs("windows", cfg, nvenc, "127.0.0.1:50000"), " ")
		for _, want := range []string{
			"hwdownload,format=bgra,format=yuv444p,setsar=1",
			"-c:v h264_nvenc",
			"-profile:v high444p",
			"-pix_fmt yuv444p",
			"-maxrate 13500k",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("H264 4:4:4 args missing %q:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "format=nv12") || strings.Contains(joined, "-profile:v high ") {
			t.Errorf("H264 4:4:4 args kept 4:2:0 format/profile:\n%s", joined)
		}
	})

	t.Run("macOS VideoToolbox enforces hardware-only -allow_sw 0 in 4:4:4 mode", func(t *testing.T) {
		cfg := Config{
			Codec:       CodecH264,
			Chroma444:   true,
			Display:     "0",
			Width:       1920,
			Height:      1080,
			FPS:         60,
			BitrateKbps: 10_000,
		}
		vt := encoderCandidates("darwin")["h264_videotoolbox"][2]
		joined := strings.Join(ffmpegArgs("darwin", cfg, vt, "127.0.0.1:50000"), " ")
		for _, want := range []string{
			"-c:v h264_videotoolbox",
			"-profile:v high444p",
			"-pix_fmt yuv444p",
			"-allow_sw 0",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("darwin VideoToolbox 4:4:4 args missing %q:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "-allow_sw 1") {
			t.Errorf("darwin VideoToolbox 4:4:4 must never allow software fallback:\n%s", joined)
		}
	})
}

func TestChroma444CandidatesNeverUseSoftwareOrZeroCopyNV12(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		for _, codec := range []string{CodecH264, CodecH265} {
			cands := chroma444EncoderCandidates(platform, codec)
			if _, hasX264 := cands["libx264"]; hasX264 {
				t.Fatalf("%s/%s 4:4:4 candidates must never include libx264", platform, codec)
			}
			if _, hasX265 := cands["libx265"]; hasX265 {
				t.Fatalf("%s/%s 4:4:4 candidates must never include libx265", platform, codec)
			}
			for name, list := range cands {
				if !isHardwareEncoderName(name) {
					t.Fatalf("%s/%s 4:4:4 candidate %q is not a hardware encoder", platform, codec, name)
				}
				for _, c := range list {
					if c.gpuFrames || c.cudaScale || c.useSCK || c.useCGDS {
						t.Fatalf("%s/%s 4:4:4 candidate %+v must not use NV12-only zero-copy/native paths", platform, codec, c)
					}
				}
			}
			order := chroma444EncoderOrder(platform, codec, "auto")
			if slices.Contains(order, "libx264") || slices.Contains(order, "libx265") {
				t.Fatalf("%s/%s 4:4:4 order must never include software encoders: %v", platform, codec, order)
			}
		}
	}
	if got := chroma444EncoderOrder("windows", CodecH264, "libx264"); len(got) != 0 {
		t.Fatalf("explicit software encoder in 4:4:4 mode = %v, want empty", got)
	}
}

func TestChroma444ProbeArgsAndHardwareProbing(t *testing.T) {
	hevcProbe := strings.Join(chroma444ProbeArgs("windows", "hevc_nvenc"), " ")
	for _, want := range []string{"-f lavfi", "-frames:v 1", "-vf format=yuv444p", "-c:v hevc_nvenc", "-profile:v rext", "-pix_fmt yuv444p", "-f null -"} {
		if !strings.Contains(hevcProbe, want) {
			t.Errorf("hevc_nvenc probe args missing %q:\n%s", want, hevcProbe)
		}
	}
	vtProbe := strings.Join(chroma444ProbeArgs("darwin", "hevc_videotoolbox"), " ")
	if !strings.Contains(vtProbe, "-allow_sw 0") || !strings.Contains(vtProbe, "-pix_fmt yuv444p") {
		t.Errorf("darwin hevc_videotoolbox probe args missing -allow_sw 0 / yuv444p:\n%s", vtProbe)
	}
	vaapiProbe := strings.Join(chroma444ProbeArgs("linux", "hevc_vaapi"), " ")
	if !strings.Contains(vaapiProbe, "-vaapi_device") || !strings.Contains(vaapiProbe, "format=yuv444p,hwupload") {
		t.Errorf("linux vaapi probe args missing device/hwupload:\n%s", vaapiProbe)
	}

	// Verify software-only FFmpeg encoder maps never yield hardware 4:4:4 candidates.
	swOnly := map[string]bool{"libx264": true, "libx265": true}
	if got := hardware444EncodersForPlatform("windows", CodecH265, swOnly, []string{"nvidia"}, false); len(got) != 0 {
		t.Fatalf("libx265 must never be probed for 4:4:4: %v", got)
	}
	if got := hardware444EncodersForPlatform("windows", CodecH264, swOnly, []string{"nvidia"}, false); len(got) != 0 {
		t.Fatalf("libx264 must never be probed for 4:4:4: %v", got)
	}

	// Test thread-safe memoization and runtime broken-marking without breaking HEVC 4:2:0.
	const fakeFFmpeg = "__test_ffmpeg_444_probe__"
	encoderCacheMu.Lock()
	encoderCache[fakeFFmpeg] = map[string]bool{
		"hevc_nvenc": true, "h264_nvenc": true,
		"hevc_videotoolbox": true, "h264_videotoolbox": true,
		"hevc_vaapi": true, "h264_vaapi": true,
	}
	encoderCacheMu.Unlock()
	t.Cleanup(func() {
		encoderCacheMu.Lock()
		delete(encoderCache, fakeFFmpeg)
		encoderCacheMu.Unlock()
		resetChroma444CacheForTest()
	})

	origProbe := probe444EncoderFunc
	origDetect := chroma444DetectGPUFn
	t.Cleanup(func() {
		probe444EncoderFunc = origProbe
		chroma444DetectGPUFn = origDetect
		hevcHardwareBroken.Store(false)
	})
	resetChroma444CacheForTest()

	chroma444DetectGPUFn = func() ([]string, bool) {
		return []string{"nvidia", "apple"}, true
	}

	var calls atomic.Int32
	probe444EncoderFunc = func(_ context.Context, _ string, _ string, encoderName string) bool {
		calls.Add(1)
		return strings.HasPrefix(encoderName, "hevc_")
	}

	if !Hardware444AvailableFor(fakeFFmpeg, CodecH265) {
		t.Fatal("expected mocked H.265 hardware 4:4:4 probe to succeed")
	}
	afterFirst := calls.Load()
	if afterFirst == 0 {
		t.Fatal("expected dry-run probe to be executed on first call")
	}
	if !Hardware444AvailableFor(fakeFFmpeg, CodecH265) {
		t.Fatal("expected cached H.265 4:4:4 probe to stay true")
	}
	if calls.Load() != afterFirst {
		t.Fatalf("expected memoized probe (calls=%d, want %d)", calls.Load(), afterFirst)
	}

	if Hardware444AvailableFor(fakeFFmpeg, CodecH264) {
		t.Fatal("expected mocked H.264 4:4:4 probe to return false when dry-run fails")
	}

	// Marking 4:4:4 broken must disable future 4:4:4 without setting hevcHardwareBroken.
	hevcHardwareBroken.Store(false)
	markChroma444Broken(fakeFFmpeg, CodecH265)
	if Hardware444AvailableFor(fakeFFmpeg, CodecH265) {
		t.Fatal("expected broken 4:4:4 cache entry to return false")
	}
	if hevcHardwareBroken.Load() {
		t.Fatal("marking 4:4:4 broken must NOT mark H.265 4:2:0 hardware broken")
	}
}
