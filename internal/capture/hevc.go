package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// CodecH264 is the default desktop video codec.
	CodecH264 = "h264"
	// CodecH265 is the opt-in hardware HEVC desktop video codec.
	CodecH265 = "h265"
)

// ErrHEVCUnavailable reports that no hardware HEVC encoder could be started on
// this host. Software libx265 fallback is intentionally never used.
var ErrHEVCUnavailable = errors.New("hardware H.265 (HEVC) encoder is unavailable")

var (
	defaultFFmpegPath  atomic.Value // string
	hevcHardwareBroken atomic.Bool
)

// SetDefaultFFmpeg records the resolved FFmpeg path used by zero-argument
// capability probes when FFmpeg lives in Linzhuo's private runtime cache.
func SetDefaultFFmpeg(path string) {
	if trimmed := strings.TrimSpace(path); trimmed != "" {
		defaultFFmpegPath.Store(trimmed)
	}
}

func resolvedDefaultFFmpeg() string {
	if v, ok := defaultFFmpegPath.Load().(string); ok && v != "" {
		return v
	}
	return "ffmpeg"
}

// NormalizeCodec canonicalizes a video codec identifier to CodecH264 or CodecH265.
// Empty input defaults to CodecH264.
func NormalizeCodec(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "h264", "avc", "video/h264":
		return CodecH264, nil
	case "h265", "hevc", "video/h265", "video/hevc":
		return CodecH265, nil
	default:
		return "", fmt.Errorf("unsupported video capture codec %q", raw)
	}
}

func isHEVCEncoderName(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "hevc_")
}

func isHardwareEncoderName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "h264_nvenc", "h264_qsv", "h264_amf", "h264_videotoolbox", "h264_vaapi",
		"hevc_nvenc", "hevc_qsv", "hevc_amf", "hevc_videotoolbox", "hevc_vaapi":
		return true
	default:
		return false
	}
}

// hevcEncoderCandidates returns hardware-only HEVC encoder pipelines for the
// given OS. Software libx265 is deliberately excluded to avoid CPU stalls.
func hevcEncoderCandidates(platform string) map[string][]encoderSettings {
	switch platform {
	case "windows":
		nvenc := encoderSettings{name: "hevc_nvenc", options: []string{
			"-preset", "p2", "-tune", "ull", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1",
		}}
		qsv := encoderSettings{name: "hevc_qsv", options: []string{
			"-preset", "veryfast", "-async_depth", "1", "-idr_interval", "0", "-forced_idr", "1",
		}}
		amf := encoderSettings{name: "hevc_amf", options: []string{
			"-usage", "ultralowlatency", "-quality", "speed", "-async_depth", "1",
			"-header_insertion_mode", "idr", "-gops_per_idr", "1",
			"-force_key_frames", "expr:if(isnan(prev_forced_t),1,gte(t-prev_forced_t,2))", "-forced_idr", "1",
		}}
		nvencGPU := nvenc
		nvencGPU.gpuFrames = true
		nvencCUDA := nvenc
		nvencCUDA.cudaScale = true
		nvencGDI, qsvGDI, amfGDI := nvenc, qsv, amf
		nvencGDI.useGDI, qsvGDI.useGDI, amfGDI.useGDI = true, true, true
		return map[string][]encoderSettings{
			nvenc.name: {nvencGPU, nvencCUDA, nvenc, nvencGDI},
			qsv.name:   {qsv, qsvGDI},
			amf.name:   {amf, amfGDI},
		}
	case "darwin":
		// Hardware-only VideoToolbox HEVC (-allow_sw 0 prevents software fallback).
		vt := encoderSettings{name: "hevc_videotoolbox", options: []string{"-realtime", "1", "-prio_speed", "1", "-allow_sw", "0"}}
		vtCompat := encoderSettings{name: "hevc_videotoolbox", avfCompat: true, options: []string{"-realtime", "1", "-allow_sw", "0"}}
		return map[string][]encoderSettings{
			vt.name: {vt, vtCompat},
		}
	case "linux":
		nvenc := encoderSettings{name: "hevc_nvenc", options: []string{
			"-preset", "p2", "-tune", "ull", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1",
		}}
		vaapi := encoderSettings{name: "hevc_vaapi", useVAAPI: true, options: []string{
			"-idr_interval", "0",
		}}
		return map[string][]encoderSettings{
			nvenc.name: {nvenc},
			vaapi.name: {vaapi},
		}
	default:
		return nil
	}
}

func hevcEncoderOrder(platform, requested string) []string {
	if requested != "" && requested != "auto" {
		if mapped := mapToHEVCEncoder(requested); mapped != "" {
			return []string{mapped}
		}
		return []string{requested}
	}
	switch platform {
	case "windows":
		return []string{"hevc_nvenc", "hevc_qsv", "hevc_amf"}
	case "darwin":
		return []string{"hevc_videotoolbox"}
	case "linux":
		return []string{"hevc_nvenc", "hevc_vaapi"}
	default:
		return nil
	}
}

// mapToHEVCEncoder translates an explicit H.264 hardware encoder flag (e.g.
// --encoder h264_nvenc) to its hardware HEVC counterpart when H.265 is active.
func mapToHEVCEncoder(requested string) string {
	switch strings.ToLower(strings.TrimSpace(requested)) {
	case "h264_nvenc", "hevc_nvenc":
		return "hevc_nvenc"
	case "h264_qsv", "hevc_qsv":
		return "hevc_qsv"
	case "h264_amf", "hevc_amf":
		return "hevc_amf"
	case "h264_videotoolbox", "hevc_videotoolbox":
		return "hevc_videotoolbox"
	case "h264_vaapi", "hevc_vaapi":
		return "hevc_vaapi"
	default:
		return ""
	}
}

func encoderCandidatesForCodec(platform, codec string) map[string][]encoderSettings {
	if codec == CodecH265 {
		return hevcEncoderCandidates(platform)
	}
	return encoderCandidates(platform)
}

func encoderOrderForCodec(platform, codec, requested string) []string {
	if codec == CodecH265 {
		return hevcEncoderOrder(platform, requested)
	}
	return encoderOrder(platform, requested)
}

func encoderCandidatesForConfig(platform string, cfg Config) map[string][]encoderSettings {
	if cfg.Chroma444 {
		return chroma444EncoderCandidates(platform, cfg.Codec)
	}
	return encoderCandidatesForCodec(platform, cfg.Codec)
}

func encoderOrderForConfig(platform string, cfg Config) []string {
	if cfg.Chroma444 {
		return chroma444EncoderOrder(platform, cfg.Codec, cfg.Encoder)
	}
	return encoderOrderForCodec(platform, cfg.Codec, cfg.Encoder)
}

// HardwareHEVCAvailable reports whether this host has a supported hardware HEVC
// encoder (NVENC, QSV, AMF, VideoToolbox, or VAAPI). Never returns true for
// software libx265.
func HardwareHEVCAvailable() bool {
	return HardwareHEVCAvailableFor(resolvedDefaultFFmpeg())
}

// HardwareHEVCAvailableFor probes hardware HEVC availability using the given
// FFmpeg binary path.
func HardwareHEVCAvailableFor(ffmpeg string) bool {
	if hevcHardwareBroken.Load() {
		return false
	}
	if strings.TrimSpace(ffmpeg) == "" {
		ffmpeg = resolvedDefaultFFmpeg()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	available, err := listEncodersCached(ctx, ffmpeg)
	if err != nil {
		return false
	}
	vendors, hasVAAPI := detectHardwareGPUVendors()
	return hasHardwareHEVC(runtime.GOOS, available, vendors, hasVAAPI)
}

// HardwareHighRefreshAvailable reports whether this host has a hardware video
// encoder capable of sustaining the optional 120 FPS wired-LAN high-refresh tier.
func HardwareHighRefreshAvailable() bool {
	return HardwareHighRefreshAvailableFor(resolvedDefaultFFmpeg())
}

// HardwareHighRefreshAvailableFor probes hardware 120 FPS capability using the
// given FFmpeg binary path.
func HardwareHighRefreshAvailableFor(ffmpeg string) bool {
	if strings.TrimSpace(ffmpeg) == "" {
		ffmpeg = resolvedDefaultFFmpeg()
	}
	var available map[string]bool
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if listed, err := listEncodersCached(ctx, ffmpeg); err == nil {
		available = listed
	}
	vendors, hasVAAPI := detectHardwareGPUVendors()
	nativeDarwinHW := runtime.GOOS == "darwin" && (sckVideoSupported() || cgdsVideoSupported())
	return hasHardwareHighRefresh(runtime.GOOS, available, vendors, hasVAAPI, nativeDarwinHW)
}

func detectHardwareGPUVendors() (vendors []string, hasVAAPI bool) {
	add := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" || v == "software" || slices.Contains(vendors, v) {
			return
		}
		vendors = append(vendors, v)
	}
	switch runtime.GOOS {
	case "windows":
		for _, a := range EnumerateDXGIAdapters() {
			add(dxgiVendorFromID(a.VendorID, a.Name, a.Software))
		}
		if len(vendors) == 0 {
			_, _, primary := PrimaryDisplayInfo()
			add(primary)
		}
	case "darwin":
		_, _, tier := PrimaryDisplayInfo()
		add(tier)
	case "linux":
		if _, err := os.Stat("/dev/nvidia0"); err == nil {
			add("nvidia")
		}
		if matches, err := filepath.Glob("/dev/dri/renderD*"); err == nil && len(matches) > 0 {
			hasVAAPI = true
		}
	}
	return vendors, hasVAAPI
}

// hardwareHEVCEncodersForPlatform lists the hardware-only HEVC encoders usable
// on the given platform, FFmpeg encoder table, and detected GPU vendors.
func hardwareHEVCEncodersForPlatform(platform string, available map[string]bool, gpuVendors []string, hasVAAPI bool) []string {
	if len(available) == 0 {
		return nil
	}
	hasVendor := func(want string) bool {
		return slices.Contains(gpuVendors, want)
	}
	var out []string
	switch platform {
	case "windows":
		if hasVendor("nvidia") && available["hevc_nvenc"] {
			out = append(out, "hevc_nvenc")
		}
		if hasVendor("intel") && available["hevc_qsv"] {
			out = append(out, "hevc_qsv")
		}
		if hasVendor("amd") && available["hevc_amf"] {
			out = append(out, "hevc_amf")
		}
	case "darwin":
		if (hasVendor("apple") || hasVendor("macos-mid")) && available["hevc_videotoolbox"] {
			out = append(out, "hevc_videotoolbox")
		}
	case "linux":
		if hasVendor("nvidia") && available["hevc_nvenc"] {
			out = append(out, "hevc_nvenc")
		}
		if hasVAAPI && available["hevc_vaapi"] {
			out = append(out, "hevc_vaapi")
		}
	}
	return out
}

func hasHardwareHEVC(platform string, available map[string]bool, gpuVendors []string, hasVAAPI bool) bool {
	return len(hardwareHEVCEncodersForPlatform(platform, available, gpuVendors, hasVAAPI)) > 0
}

func hasHardwareHighRefresh(platform string, available map[string]bool, gpuVendors []string, hasVAAPI, nativeDarwinHW bool) bool {
	hasVendor := func(want string) bool {
		return slices.Contains(gpuVendors, want)
	}
	switch platform {
	case "windows":
		if len(available) == 0 {
			return false
		}
		if hasVendor("nvidia") && (available["h264_nvenc"] || available["hevc_nvenc"]) {
			return true
		}
		if hasVendor("intel") && (available["h264_qsv"] || available["hevc_qsv"]) {
			return true
		}
		if hasVendor("amd") && (available["h264_amf"] || available["hevc_amf"]) {
			return true
		}
		return false
	case "darwin":
		if !hasVendor("apple") && !hasVendor("macos-mid") {
			return false
		}
		return nativeDarwinHW || available["h264_videotoolbox"] || available["hevc_videotoolbox"]
	case "linux":
		if len(available) == 0 {
			return false
		}
		if hasVendor("nvidia") && (available["h264_nvenc"] || available["hevc_nvenc"]) {
			return true
		}
		if hasVAAPI && (available["h264_vaapi"] || available["hevc_vaapi"]) {
			return true
		}
		return false
	default:
		return false
	}
}

func vaapiRenderDevice() string {
	if _, err := os.Stat("/dev/dri/renderD128"); err == nil {
		return "/dev/dri/renderD128"
	}
	if matches, err := filepath.Glob("/dev/dri/renderD*"); err == nil && len(matches) > 0 {
		slices.Sort(matches)
		return matches[0]
	}
	return "/dev/dri/renderD128"
}
