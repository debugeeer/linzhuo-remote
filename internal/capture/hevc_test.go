package capture

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeCodecAndConfig120FPS(t *testing.T) {
	for raw, want := range map[string]string{
		"":           CodecH264,
		"h264":       CodecH264,
		"H264":       CodecH264,
		"video/h264": CodecH264,
		"h265":       CodecH265,
		"HEVC":       CodecH265,
		"video/H265": CodecH265,
		"video/hevc": CodecH265,
	} {
		got, err := NormalizeCodec(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeCodec(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	if _, err := NormalizeCodec("vp9"); err == nil {
		t.Fatal("expected unsupported codec to fail")
	}

	cfg := Config{Width: 1920, Height: 1080, FPS: 120, BitrateKbps: 20000, H264Level: 52}
	if err := cfg.normalize(); err != nil {
		t.Fatalf("120 FPS config rejected: %v", err)
	}
	if cfg.Codec != CodecH264 {
		t.Fatalf("default codec = %q, want %q", cfg.Codec, CodecH264)
	}

	hevcCfg := Config{Codec: "hevc", Width: 1920, Height: 1080, FPS: 120, BitrateKbps: 20000}
	if err := hevcCfg.normalize(); err != nil {
		t.Fatalf("HEVC 120 FPS config rejected: %v", err)
	}
	if hevcCfg.Codec != CodecH265 {
		t.Fatalf("normalized codec = %q, want %q", hevcCfg.Codec, CodecH265)
	}
}

func TestHardwareHEVCEncodersNeverUseSoftwareLibx265(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		candidates := hevcEncoderCandidates(platform)
		if _, hasSW := candidates["libx265"]; hasSW {
			t.Fatalf("%s HEVC candidates must never include libx265", platform)
		}
		order := hevcEncoderOrder(platform, "auto")
		if slices.Contains(order, "libx265") {
			t.Fatalf("%s HEVC order must never include libx265: %v", platform, order)
		}
	}

	// Even when FFmpeg lists libx265, hardware probe must return false without hardware GPU+encoder.
	swOnly := map[string]bool{"libx265": true, "libx264": true}
	if hasHardwareHEVC("windows", swOnly, []string{"nvidia"}, false) {
		t.Fatal("libx265 must not satisfy Windows hardware HEVC")
	}
	if hasHardwareHEVC("windows", map[string]bool{"hevc_nvenc": true, "hevc_qsv": true, "hevc_amf": true}, nil, false) {
		t.Fatal("Windows software-only GPU must not report hardware HEVC")
	}
	if got := hardwareHEVCEncodersForPlatform("windows", map[string]bool{"hevc_nvenc": true, "hevc_qsv": true}, []string{"nvidia"}, false); !slices.Equal(got, []string{"hevc_nvenc"}) {
		t.Fatalf("windows nvidia HEVC encoders = %v, want [hevc_nvenc]", got)
	}
	if got := hardwareHEVCEncodersForPlatform("windows", map[string]bool{"hevc_amf": true}, []string{"amd"}, false); !slices.Equal(got, []string{"hevc_amf"}) {
		t.Fatalf("windows amd HEVC encoders = %v, want [hevc_amf]", got)
	}
	if got := hardwareHEVCEncodersForPlatform("windows", map[string]bool{"hevc_qsv": true}, []string{"intel"}, false); !slices.Equal(got, []string{"hevc_qsv"}) {
		t.Fatalf("windows intel HEVC encoders = %v, want [hevc_qsv]", got)
	}

	if !hasHardwareHEVC("darwin", map[string]bool{"hevc_videotoolbox": true}, []string{"apple"}, false) {
		t.Fatal("Apple Silicon with hevc_videotoolbox should support hardware HEVC")
	}
	if hasHardwareHEVC("darwin", map[string]bool{"hevc_videotoolbox": true}, []string{"macos-low"}, false) {
		t.Fatal("legacy macos-low must not advertise hardware HEVC")
	}

	if !hasHardwareHEVC("linux", map[string]bool{"hevc_vaapi": true}, nil, true) {
		t.Fatal("Linux VAAPI with hevc_vaapi should support hardware HEVC")
	}
	if hasHardwareHEVC("linux", map[string]bool{"hevc_vaapi": true}, nil, false) {
		t.Fatal("Linux without /dev/dri render node must not advertise hevc_vaapi")
	}
	if !hasHardwareHEVC("linux", map[string]bool{"hevc_nvenc": true}, []string{"nvidia"}, false) {
		t.Fatal("Linux NVIDIA with hevc_nvenc should support hardware HEVC")
	}
}

func TestHardwareHighRefreshAvailability(t *testing.T) {
	if hasHardwareHighRefresh("windows", map[string]bool{"libx264": true}, []string{"nvidia"}, false, false) {
		t.Fatal("software-only FFmpeg should not advertise 120 FPS high-refresh")
	}
	if !hasHardwareHighRefresh("windows", map[string]bool{"h264_nvenc": true}, []string{"nvidia"}, false, false) {
		t.Fatal("Windows NVIDIA with h264_nvenc should support 120 FPS")
	}
	if !hasHardwareHighRefresh("darwin", nil, []string{"apple"}, false, true) {
		t.Fatal("Apple Silicon native VideoToolbox should support 120 FPS")
	}
	if hasHardwareHighRefresh("darwin", map[string]bool{"h264_videotoolbox": true}, []string{"macos-low"}, false, true) {
		t.Fatal("macos-low should not advertise 120 FPS")
	}
	if hasHardwareHighRefresh("linux", map[string]bool{"libx264": true}, nil, false, false) {
		t.Fatal("Linux software-only x264 should not advertise 120 FPS")
	}
	if !hasHardwareHighRefresh("linux", map[string]bool{"hevc_vaapi": true}, nil, true, false) {
		t.Fatal("Linux VAAPI hardware encoder should support 120 FPS")
	}
}

func TestFFmpegHEVCArgsLowLatencyAndKeyframeHeaders(t *testing.T) {
	cfg120 := Config{
		Codec:       CodecH265,
		Display:     "0",
		Width:       1920,
		Height:      1080,
		FPS:         120,
		BitrateKbps: 20000,
		H264Level:   52, // Must NOT be emitted as H.264 level on HEVC encoders
		H264Profile: "high",
		nativeSize:  true,
	}

	nvenc := hevcEncoderCandidates("windows")["hevc_nvenc"][0]
	rtpArgs := strings.Join(ffmpegArgs("windows", cfg120, nvenc, "127.0.0.1:50000"), " ")
	for _, want := range []string{
		"ddagrab=output_idx=0:framerate=120:draw_mouse=1,setsar=1",
		"-c:v hevc_nvenc",
		"-profile:v main",
		"-bf 0",
		"-g 240",
		"-rc vbr",
		"-b:v 15000k",
		"-maxrate 20000k",
		"-bufsize 5000k",
		"-bsf:v dump_extra=freq=keyframe",
		"-tune ull",
		"-zerolatency 1",
		"-forced-idr 1",
		"-f rtp",
	} {
		if !strings.Contains(rtpArgs, want) {
			t.Errorf("Windows hevc_nvenc 120fps RTP args missing %q:\n%s", want, rtpArgs)
		}
	}
	if strings.Contains(rtpArgs, "-level:v") {
		t.Errorf("HEVC args must not emit H.264 -level:v:\n%s", rtpArgs)
	}

	annexBArgs := strings.Join(ffmpegHEVCAnnexBArgs("windows", cfg120, nvenc), " ")
	for _, want := range []string{"-c:v hevc_nvenc", "-profile:v main", "-bf 0", "-bsf:v dump_extra=freq=keyframe", "-f hevc pipe:1"} {
		if !strings.Contains(annexBArgs, want) {
			t.Errorf("Annex-B HEVC args missing %q:\n%s", want, annexBArgs)
		}
	}

	amf := hevcEncoderCandidates("windows")["hevc_amf"][0]
	amfArgs := strings.Join(ffmpegArgs("windows", cfg120, amf, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-c:v hevc_amf", "-profile:v main", "-header_insertion_mode idr", "-gops_per_idr 1", "-forced_idr 1", "-bsf:v dump_extra=freq=keyframe"} {
		if !strings.Contains(amfArgs, want) {
			t.Errorf("Windows hevc_amf args missing %q:\n%s", want, amfArgs)
		}
	}

	qsv := hevcEncoderCandidates("windows")["hevc_qsv"][0]
	qsvArgs := strings.Join(ffmpegArgs("windows", cfg120, qsv, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-c:v hevc_qsv", "-profile:v main", "-idr_interval 0", "-forced_idr 1", "-bsf:v dump_extra=freq=keyframe"} {
		if !strings.Contains(qsvArgs, want) {
			t.Errorf("Windows hevc_qsv args missing %q:\n%s", want, qsvArgs)
		}
	}

	vt := hevcEncoderCandidates("darwin")["hevc_videotoolbox"][0]
	vtArgs := strings.Join(ffmpegArgs("darwin", cfg120, vt, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-c:v hevc_videotoolbox", "-profile:v main", "-allow_sw 0", "-realtime 1", "-prio_speed 1", "-bsf:v dump_extra=freq=keyframe"} {
		if !strings.Contains(vtArgs, want) {
			t.Errorf("macOS hevc_videotoolbox args missing %q:\n%s", want, vtArgs)
		}
	}

	vaapi := hevcEncoderCandidates("linux")["hevc_vaapi"][0]
	linuxCfg := Config{Codec: CodecH265, Display: ":0", x11Size: "1920x1080", Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 10000}
	vaapiArgs := strings.Join(ffmpegArgs("linux", linuxCfg, vaapi, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-vaapi_device", "hwupload", "-c:v hevc_vaapi", "-profile:v main", "-idr_interval 0", "-bsf:v dump_extra=freq=keyframe"} {
		if !strings.Contains(vaapiArgs, want) {
			t.Errorf("Linux hevc_vaapi args missing %q:\n%s", want, vaapiArgs)
		}
	}
}
