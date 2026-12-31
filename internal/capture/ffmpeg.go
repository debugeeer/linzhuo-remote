package capture

import (
	"fmt"
	"strconv"
	"strings"
)

type encoderSettings struct {
	name      string
	gpuFrames bool
	cudaScale bool
	useGDI    bool
	useWGC    bool
	useSCK    bool
	useCGDS   bool
	useVAAPI  bool
	avfCompat bool
	options   []string
}

func isGraphicsCapture(args []string) bool {
	for i, arg := range args {
		if arg == "-filter_complex" && i+1 < len(args) && strings.HasPrefix(args[i+1], "gfxcapture=") {
			return true
		}
	}
	return false
}

func encoderCandidates(platform string) map[string][]encoderSettings {
	software := encoderSettings{name: "libx264", options: []string{
		"-preset", "ultrafast", "-tune", "zerolatency", "-x264-params", "repeat-headers=1:scenecut=0",
	}}
	switch platform {
	case "linux":
		return map[string][]encoderSettings{software.name: {software}}
	case "windows":
		nvenc := encoderSettings{name: "h264_nvenc", options: []string{
			"-preset", "p2", "-tune", "ull", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1",
		}}
		qsv := encoderSettings{name: "h264_qsv", options: []string{
			"-preset", "veryfast", "-async_depth", "1", "-look_ahead", "0",
		}}
		amf := encoderSettings{name: "h264_amf", options: []string{
			"-usage", "ultralowlatency", "-quality", "speed", "-async_depth", "1",
			// Some AMF drivers emit only the initial IDR with -g alone. A forced I
			// frame with forced_idr also carries the SPS/PPS needed after packet loss.
			"-force_key_frames", "expr:if(isnan(prev_forced_t),1,gte(t-prev_forced_t,2))", "-forced_idr", "1",
		}}
		nvencGPU := nvenc
		nvencGPU.gpuFrames = true
		nvencCUDA := nvenc
		nvencCUDA.cudaScale = true
		nvencGDI, qsvGDI, amfGDI, softwareGDI := nvenc, qsv, amf, software
		nvencGDI.useGDI, qsvGDI.useGDI, amfGDI.useGDI, softwareGDI.useGDI = true, true, true, true
		// On NVIDIA GPUs:
		// 1) Native resolution uses 100% zero-copy ddagrab(d3d11 BGRA) -> h264_nvenc
		//    (which encodes yuv420p/tv directly in NVENC silicon with zero CPU scaling).
		// 2) Scaled resolution uses CUDA GPU scaling (hwupload_cuda + scale_cuda)
		//    which cuts host CPU load by ~3x compared to CPU swscale, falling back to
		//    multi-threaded CPU swscale and GDI automatically if unavailable.
		return map[string][]encoderSettings{
			nvenc.name:    {nvencGPU, nvencCUDA, nvenc, nvencGDI},
			qsv.name:      {qsv, qsvGDI},
			amf.name:      {amf, amfGDI},
			software.name: {software, softwareGDI},
		}
	case "darwin":
		vt := encoderSettings{name: "h264_videotoolbox", options: []string{"-realtime", "1", "-prio_speed", "1", "-allow_sw", "1"}}
		vtSCK := vt
		vtSCK.useSCK = true
		vtCGDS := vt
		vtCGDS.useCGDS = true
		vtCompat := encoderSettings{name: "h264_videotoolbox", avfCompat: true, options: []string{"-realtime", "1", "-allow_sw", "1"}}
		swCompat := software
		swCompat.avfCompat = true
		return map[string][]encoderSettings{
			vt.name:       {vtSCK, vtCGDS, vt, vtCompat},
			software.name: {software, swCompat},
		}
	default:
		return nil
	}
}

func encoderOrder(platform, requested string) []string {
	if requested != "auto" {
		return []string{requested}
	}
	if platform == "windows" {
		return []string{"h264_nvenc", "h264_qsv", "h264_amf", "libx264"}
	}
	if platform == "linux" {
		return []string{"libx264"}
	}
	return []string{"h264_videotoolbox", "libx264"}
}

func ffmpegArgs(platform string, config Config, encoder encoderSettings, addr string) []string {
	args := ffmpegBaseArgs(platform, config, encoder)
	return append(args, "-flush_packets", "1", "-rtpflags", "skip_rtcp", "-payload_type", strconv.Itoa(payloadType),
		"-f", "rtp", fmt.Sprintf("rtp://%s?pkt_size=%d", addr, packetSize))
}

// ffmpegHEVCAnnexBArgs builds low-latency Annex-B H.265 FFmpeg arguments with
// zero B-frames and repeated VPS/SPS/PPS headers on keyframes.
func ffmpegHEVCAnnexBArgs(platform string, config Config, encoder encoderSettings) []string {
	args := ffmpegBaseArgs(platform, config, encoder)
	return append(args, "-flush_packets", "1", "-f", "hevc", "pipe:1")
}

func ffmpegBaseArgs(platform string, config Config, encoder encoderSettings) []string {
	if config.Chroma444 {
		// 4:4:4 full-chroma text needs ~1.35x bitrate budget and explicit
		// yuv444p frames rather than NV12-only zero-copy D3D11/CUDA paths.
		config.BitrateKbps = Chroma444BitrateKbps(config.BitrateKbps)
		encoder.gpuFrames = false
		encoder.cudaScale = false
		encoder.useSCK = false
		encoder.useCGDS = false
	}
	fps := strconv.Itoa(config.FPS)
	bitrate := strconv.Itoa(config.BitrateKbps) + "k"
	bufsize := strconv.Itoa(max(config.BitrateKbps/2, 500)) + "k"
	width, height := scaleDimensions(config.Width, config.Height)
	format := "nv12"
	if encoder.name == "libx264" {
		format = "yuv420p"
	}
	scale := fmt.Sprintf("scale=w='%s':h='%s':flags=fast_bilinear,format=%s,setsar=1", width, height, format)
	if config.nativeSize {
		scale = fmt.Sprintf("format=%s,setsar=1", format)
	}

	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin"}
	drawMouse := "1"
	if config.HideCursor {
		drawMouse = "0"
	}
	if platform == "windows" {
		if encoder.useGDI {
			args = append(args, "-filter_threads", "4", "-f", "gdigrab", "-framerate", fps, "-draw_mouse", drawMouse, "-i", "desktop", "-vf", scale)
		} else {
			outputIdx := config.Display
			if config.useDXGIAdapter {
				// Bind ddagrab explicitly to the DXGI adapter that owns the active
				// display output (essential for Parsec VDD / GameViewer IddCx and
				// hybrid GPUs, which Windows exposes on Adapter 1..N instead of 0).
				args = append(args, "-init_hw_device", fmt.Sprintf("d3d11va=dda:%d", config.dxgiAdapter), "-filter_hw_device", "dda")
				outputIdx = strconv.Itoa(config.dxgiOutput)
			}
			graph := "ddagrab=output_idx=" + outputIdx + ":framerate=" + fps + ":draw_mouse=" + drawMouse
			if encoder.useWGC {
				graph = "gfxcapture=monitor_idx=0:max_framerate=" + fps + ":capture_cursor=" + drawMouse
			}
			switch {
			case encoder.gpuFrames:
				if !config.nativeSize {
					graph += fmt.Sprintf(",scale_d3d11=width='%s':height='%s':format=nv12", width, height)
				}
				graph += ",setsar=1"
			case encoder.cudaScale:
				// Let ddagrab create its own D3D11VA device and bind CUDA only on
				// hwupload_cuda=device=0 so the two hardware contexts do not clash.
				graph += fmt.Sprintf(",hwdownload,format=bgra,hwupload_cuda=device=0,scale_cuda=w='%s':h='%s':interp_algo=bilinear,setsar=1", width, height)
			default:
				args = append(args, "-filter_threads", "4")
				graph += ",hwdownload,format=bgra," + scale
			}
			args = append(args, "-filter_complex", graph+"[screen]", "-map", "[screen]")
		}
	} else if platform == "linux" {
		vf := scale
		if encoder.useVAAPI {
			args = append(args, "-vaapi_device", vaapiRenderDevice())
			vf += ",hwupload"
		}
		args = append(args, "-filter_threads", "4", "-f", "x11grab", "-framerate", fps,
			"-video_size", config.x11Size, "-draw_mouse", drawMouse, "-i", config.Display, "-map", "0:v:0", "-vf", vf)
	} else {
		pixFmt := "nv12"
		if encoder.avfCompat {
			// Fallback for older Intel Mac GPUs where AVFoundation screen capture
			// rejects nv12 and prefers uyvy422.
			pixFmt = "uyvy422"
		}
		args = append(args,
			"-filter_threads", "4",
			"-fflags", "nobuffer", "-flags", "low_delay", "-probesize", "32", "-analyzeduration", "0",
			"-f", "avfoundation", "-framerate", fps, "-capture_cursor", drawMouse, "-pixel_format", pixFmt,
			"-i", "Capture screen "+config.Display+":none", "-map", "0:v:0", "-vf", scale)
	}

	hevc := isHEVCEncoderName(encoder.name)
	profile := config.H264Profile
	if hevc {
		profile = "main"
	} else {
		if profile == "" {
			profile = "baseline"
		}
		if encoder.name == "h264_amf" && profile == "baseline" {
			profile = "constrained_baseline"
		}
	}
	gop := strconv.Itoa(min(max(config.FPS*2, 60), 240))
	args = append(args,
		"-an", "-c:v", encoder.name, "-profile:v", profile,
		"-bf", "0", "-g", gop,
	)
	vbvBuf := strconv.Itoa(max(config.BitrateKbps/3, 1500)) + "k"
	switch encoder.name {
	case "h264_nvenc", "hevc_nvenc":
		// Low-latency VBR with an explicit target bitrate (75% of cap) and
		// qmin=18: static desktops drop to low bitrate with crisp text, while
		// heavy motion respects maxrate instead of overshooting ~2x as
		// -cq + -b:v 0 does under -tune ull.
		target := strconv.Itoa(max(config.BitrateKbps*3/4, min(config.BitrateKbps, 1000))) + "k"
		nvencBuf := strconv.Itoa(max(config.BitrateKbps/4, 1500)) + "k"
		args = append(args, "-rc", "vbr", "-qmin", "18", "-b:v", target, "-maxrate", bitrate, "-bufsize", nvencBuf)
	case "h264_amf", "hevc_amf":
		average := strconv.Itoa(max(config.BitrateKbps*3/5, 1000)) + "k"
		args = append(args, "-rc", "vbr_latency", "-b:v", average, "-maxrate", bitrate, "-bufsize", vbvBuf)
	case "h264_videotoolbox", "hevc_videotoolbox":
		vtBuf := strconv.Itoa(max(config.BitrateKbps/4, 1500)) + "k"
		args = append(args, "-b:v", bitrate, "-maxrate", bitrate, "-bufsize", vtBuf)
	case "libx264":
		// Capped CRF halves static-screen bitrate versus CBR on software encoding.
		args = append(args, "-crf", "23", "-maxrate", bitrate, "-bufsize", vbvBuf)
	default:
		args = append(args, "-b:v", bitrate, "-maxrate", bitrate, "-bufsize", bufsize)
	}
	if platform == "linux" {
		// Enterprise and LTS distributions may ship FFmpeg 4.x without -fps_mode.
		args = append(args, "-vsync", "0")
	} else {
		args = append(args, "-fps_mode", "passthrough")
	}
	if !hevc && config.H264Level != 0 {
		args = append(args, "-level:v", formatH264Level(encoder.name, config.H264Level))
	}
	if hevc {
		// Guarantee VPS+SPS+PPS headers precede every keyframe so WebRTC
		// decoders can start or recover immediately after PLI/FIR.
		args = append(args, "-bsf:v", "dump_extra=freq=keyframe")
	}
	return ApplyChroma444Args(append(args, encoder.options...), config, encoder.name)
}

func formatH264Level(encoderName string, level int) string {
	if encoderName == "h264_videotoolbox" && level >= 10 {
		return fmt.Sprintf("%d.%d", level/10, level%10)
	}
	return strconv.Itoa(level)
}

// Keep the entire display, avoid upscaling, and produce even dimensions for 4:2:0 video.
func scaleDimensions(maxWidth, maxHeight int) (string, string) {
	factor := fmt.Sprintf("min(1,min(%d/iw,%d/ih))", maxWidth, maxHeight)
	return "max(2,trunc(iw*" + factor + "/2)*2)", "max(2,trunc(ih*" + factor + "/2)*2)"
}
