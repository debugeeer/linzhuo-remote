package capture

import (
	"errors"
	"strings"
	"testing"
)

func TestWindowsGraphicsCaptureFallback(t *testing.T) {
	cfg := Config{Display: "0", Width: 2560, Height: 1600, FPS: 60, BitrateKbps: 14000, nativeSize: true, HideCursor: true}
	e := encoderSettings{name: "h264_nvenc", gpuFrames: true, useWGC: true}
	if !isGraphicsCapture(ffmpegArgs("windows", cfg, e, "127.0.0.1:1234")) || isGraphicsCapture([]string{"-i", "gfxcapture=monitor_idx=0"}) || isGraphicsCapture([]string{"-filter_complex", "ddagrab=output_idx=0"}) {
		t.Fatal("wrong capture backend")
	}
	args := strings.Join(ffmpegArgs("windows", cfg, e, "127.0.0.1:1234"), " ")
	if !strings.Contains(args, "gfxcapture=monitor_idx=0:max_framerate=60:capture_cursor=0,setsar=1") || !strings.Contains(args, "-fps_mode passthrough") || strings.Contains(args, "ddagrab") || strings.Contains(args, "hwdownload") {
		t.Fatal(args)
	}
}

func TestGraphicsCaptureOrderAndScaling(t *testing.T) {
	for _, first := range []bool{true, false} {
		for _, native := range []bool{true, false} {
			dda := encoderSettings{name: "h264_nvenc", gpuFrames: native, cudaScale: !native}
			order := withGraphicsCapture([]encoderSettings{dda, {useGDI: true}}, first)
			if len(order) != 3 || order[0].useWGC != first || order[1].useWGC == first || !order[2].useGDI {
				t.Fatalf("invalid order: %+v", order)
			}
			wgc, orig := order[0], order[1]
			if !first {
				wgc, orig = orig, wgc
			}
			if orig.cudaScale != dda.cudaScale || wgc.gpuFrames != native || wgc.cudaScale {
				t.Fatalf("incompatible frame paths: %+v", order)
			}
			cfg := Config{Display: "0", Width: 1920, Height: 1080, FPS: 60, nativeSize: native}
			args := strings.Join(ffmpegArgs("windows", cfg, wgc, "127.0.0.1:1234"), " ")
			if !strings.Contains(args, "gfxcapture=") || strings.Contains(args, "min(1920/iw,1080/ih)") == native {
				t.Fatal(args)
			}
		}
	}
}

func TestLinuxCaptureUsesWholeXScreen(t *testing.T) {
	cfg := Config{Display: ":7.1", x11Size: "2560x1440", Width: 1280, Height: 720, FPS: 30, BitrateKbps: 2000}
	names := encoderOrder("linux", "auto")
	if len(names) != 1 || names[0] != "libx264" {
		t.Fatalf("unexpected Linux encoder order: %v", names)
	}
	encoder := encoderCandidates("linux")[names[0]][0]
	args := strings.Join(ffmpegArgs("linux", cfg, encoder, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-f x11grab", "-video_size 2560x1440", "-i :7.1", "min(1280/iw,720/ih)", "-c:v libx264", "-f rtp"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
}

func TestNativeHardwareCaptureKeepsFullDisplay(t *testing.T) {
	config := Config{Display: "0", Width: 3840, Height: 2160, FPS: 60, BitrateKbps: 32000, H264Level: 52, H264Profile: "high", nativeSize: true}
	nvenc := encoderSettings{name: "h264_nvenc", gpuFrames: true}
	native := strings.Join(ffmpegArgs("windows", config, nvenc, "127.0.0.1:50000"), " ")
	for _, option := range []string{"ddagrab=output_idx=0:framerate=60:draw_mouse=1,setsar=1", "-profile:v high", "-bf 0", "-g 120", "-rc vbr", "-qmin 18", "-b:v 24000k", "-maxrate 32000k", "-bufsize 8000k", "-level:v 52"} {
		if !strings.Contains(native, option) {
			t.Errorf("native 4K capture is missing %q", option)
		}
	}
	// Empty H264Profile falls back to baseline (constrained_baseline on AMF).
	defaultCfg := Config{Display: "0", Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 10000, H264Level: 42}
	if got := strings.Join(ffmpegArgs("windows", defaultCfg, encoderSettings{name: "h264_amf"}, "127.0.0.1:50000"), " "); !strings.Contains(got, "-profile:v constrained_baseline") {
		t.Errorf("AMF baseline fallback missing constrained_baseline: %s", got)
	}
	if strings.Contains(native, "scale_d3d11") || strings.Contains(native, "hwdownload") || strings.Contains(native, "video_size") {
		t.Error("native hardware capture unexpectedly scales, downloads, or crops the display")
	}
	config.nativeSize = false
	bounded := strings.Join(ffmpegArgs("windows", config, nvenc, "127.0.0.1:50000"), " ")
	if !strings.Contains(bounded, "scale_d3d11=width=") || !strings.Contains(bounded, "min(1,min(3840/iw,2160/ih))") {
		t.Error("bounded hardware capture did not preserve aspect without upscaling")
	}
	nvencCUDA := encoderSettings{name: "h264_nvenc", cudaScale: true}
	cudaScaled := strings.Join(ffmpegArgs("windows", config, nvencCUDA, "127.0.0.1:50000"), " ")
	for _, option := range []string{"hwupload_cuda=device=0,scale_cuda=w=", "interp_algo=bilinear"} {
		if !strings.Contains(cudaScaled, option) {
			t.Errorf("CUDA scaled capture is missing %q", option)
		}
	}
	if strings.Contains(cudaScaled, "-filter_hw_device") {
		t.Error("CUDA scaled capture must not override ddagrab's D3D11VA filter_hw_device")
	}

	lowCfg := Config{Display: "0", Width: 1280, Height: 720, FPS: 30, BitrateKbps: 500, H264Level: 31, H264Profile: "main", nativeSize: true}
	lowNVENC := strings.Join(ffmpegArgs("windows", lowCfg, nvenc, "127.0.0.1:50000"), " ")
	for _, option := range []string{"-g 60", "-rc vbr", "-qmin 18", "-b:v 500k", "-maxrate 500k", "-bufsize 1500k"} {
		if !strings.Contains(lowNVENC, option) {
			t.Errorf("low-bitrate NVENC capture missing %q: %s", option, lowNVENC)
		}
	}
}

func TestWindowsAMFCaptureForcesPeriodicIDR(t *testing.T) {
	cfg := Config{Display: "0", Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000}
	candidates := encoderCandidates("windows")["h264_amf"]
	if len(candidates) == 0 {
		t.Fatal("Windows AMF capture has no candidates")
	}
	for _, encoder := range candidates {
		args := strings.Join(ffmpegArgs("windows", cfg, encoder, "127.0.0.1:50000"), " ")
		for _, option := range []string{"-force_key_frames expr:if(isnan(prev_forced_t),1,gte(t-prev_forced_t,2))", "-forced_idr 1"} {
			if !strings.Contains(args, option) {
				t.Errorf("AMF capture (GDI=%t) missing %q", encoder.useGDI, option)
			}
		}
	}
}

func TestDarwinAVFoundationPixelFormatFallback(t *testing.T) {
	cfg := Config{Display: "0", Width: 1920, Height: 1080, FPS: 30, BitrateKbps: 10000, H264Level: 42, H264Profile: "high"}
	vt := encoderSettings{name: "h264_videotoolbox", options: []string{"-realtime", "1", "-prio_speed", "1", "-allow_sw", "1"}}
	primary := strings.Join(ffmpegArgs("darwin", cfg, vt, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-filter_threads 4", "-fflags nobuffer", "-flags low_delay", "-f avfoundation", "-pixel_format nv12", "-i Capture screen 0:none", "-c:v h264_videotoolbox", "-prio_speed 1", "-bufsize 2500k", "-level:v 4.2"} {
		if !strings.Contains(primary, want) {
			t.Errorf("darwin primary avfoundation args missing %q: %s", want, primary)
		}
	}
	vtCompat := encoderSettings{name: "h264_videotoolbox", avfCompat: true, options: []string{"-realtime", "1", "-allow_sw", "1"}}
	compat := strings.Join(ffmpegArgs("darwin", cfg, vtCompat, "127.0.0.1:50000"), " ")
	for _, want := range []string{"-f avfoundation", "-pixel_format uyvy422", "format=nv12,setsar=1"} {
		if !strings.Contains(compat, want) {
			t.Errorf("darwin compat avfoundation args missing %q: %s", want, compat)
		}
	}
	candidates := encoderCandidates("darwin")["h264_videotoolbox"]
	var hasSCK, hasCGDS bool
	for _, c := range candidates {
		hasSCK = hasSCK || c.useSCK
		hasCGDS = hasCGDS || c.useCGDS
	}
	if !hasSCK || !hasCGDS {
		t.Fatalf("darwin VideoToolbox candidates missing native zero-copy paths: sck=%v cgds=%v", hasSCK, hasCGDS)
	}
}

func TestDarwinScreenPermissionDeniedDetection(t *testing.T) {
	for _, msg := range []string{
		"The user declined TCCs for application, window, display capture",
		"CGDisplayStream 创建失败（请确认已允许屏幕录制权限）",
	} {
		err := errors.New(msg)
		if !isDarwinScreenPermissionDeniedError(err) {
			t.Errorf("expected %q to be detected as darwin TCC denial", msg)
		}
		desc := describeCaptureFailure(DesktopDiag{}, err)
		if !strings.Contains(desc, "屏幕录制") {
			t.Errorf("unexpected failure description for %q: %q", msg, desc)
		}
	}
	if isDarwinScreenPermissionDeniedError(errors.New("read |0: i/o timeout")) {
		t.Error("timeout should not be treated as TCC denial")
	}
}

func TestFFmpegHideCursorOption(t *testing.T) {
	cfg := Config{Display: "0", Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 10000, HideCursor: true, nativeSize: true}
	nvenc := encoderSettings{name: "h264_nvenc", gpuFrames: true}
	dda := strings.Join(ffmpegArgs("windows", cfg, nvenc, "127.0.0.1:50000"), " ")
	if !strings.Contains(dda, "ddagrab=output_idx=0:framerate=60:draw_mouse=0,setsar=1") {
		t.Errorf("expected draw_mouse=0 for ddagrab when HideCursor=true: %s", dda)
	}
	gdi := strings.Join(ffmpegArgs("windows", cfg, encoderSettings{name: "h264_nvenc", useGDI: true}, "127.0.0.1:50000"), " ")
	if !strings.Contains(gdi, "-draw_mouse 0") {
		t.Errorf("expected -draw_mouse 0 for gdigrab when HideCursor=true: %s", gdi)
	}
}
