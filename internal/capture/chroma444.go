package capture

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// Chroma420 is the default 4:2:0 subsampled video chroma mode.
	Chroma420 = "420"
	// Chroma444 is the opt-in full-chroma 4:4:4 sharp text mode.
	Chroma444 = "444"
)

// ErrChroma444Unavailable reports that no hardware 4:4:4 encoder could be
// started on this host. Software CPU fallback (libx264/libx265) is never used.
var ErrChroma444Unavailable = errors.New("hardware 4:4:4 chroma encoder is unavailable")

type chroma444ProbeKey struct {
	ffmpeg string
	codec  string
}

type chroma444ProbeResult struct {
	supported bool
	encoders  map[string]bool
}

var (
	chroma444CacheMu     sync.Mutex
	chroma444Cache       = map[chroma444ProbeKey]chroma444ProbeResult{}
	chroma444Broken      = map[chroma444ProbeKey]bool{}
	probe444EncoderFunc  = runChroma444DryRun
	chroma444DetectGPUFn = detectHardwareGPUVendors
)

// Chroma444BitrateKbps scales a 4:2:0 bitrate budget by ~1.35x for 4:4:4
// full-chroma encoding so colored small text stays sharp without blocking,
// while capping safely within capture bounds.
func Chroma444BitrateKbps(baseKbps int) int {
	if baseKbps <= 0 {
		return baseKbps
	}
	boosted := (baseKbps*135 + 50) / 100
	const max444BitrateKbps = 45_000
	capLimit := min(maxBitrateKbps, max(baseKbps, max444BitrateKbps))
	return min(max(boosted, minBitrateKbps), capLimit)
}

func chroma444ProfileForEncoder(encoderName string) string {
	if isHEVCEncoderName(encoderName) {
		return "rext"
	}
	return "high444p"
}

// ApplyChroma444Args transforms an FFmpeg argument list for 4:4:4 full-chroma
// hardware encoding when cfg.Chroma444 is true. When cfg.Chroma444 is false,
// it returns args completely unchanged so the default 4:2:0 pipeline is
// 100% untouched.
func ApplyChroma444Args(args []string, cfg Config, encoderName string) []string {
	if !cfg.Chroma444 {
		return args
	}
	out := make([]string, 0, len(args)+4)
	profile := chroma444ProfileForEncoder(encoderName)
	isVT := strings.HasSuffix(strings.ToLower(strings.TrimSpace(encoderName)), "_videotoolbox")
	profileSet := false
	pixFmtSet := false
	allowSWSet := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-vf", "-filter_complex":
			out = append(out, arg)
			if i+1 < len(args) {
				i++
				graph := args[i]
				graph = strings.ReplaceAll(graph, "format=nv12", "format=yuv444p")
				graph = strings.ReplaceAll(graph, "format=yuv420p", "format=yuv444p")
				graph = strings.ReplaceAll(graph, ":format=nv12", ":format=yuv444p")
				out = append(out, graph)
			}
		case "-profile:v":
			out = append(out, "-profile:v", profile)
			profileSet = true
			if i+1 < len(args) {
				i++
			}
		case "-pix_fmt":
			out = append(out, "-pix_fmt", "yuv444p")
			pixFmtSet = true
			if i+1 < len(args) {
				i++
			}
		case "-allow_sw":
			if isVT {
				out = append(out, "-allow_sw", "0")
				allowSWSet = true
				if i+1 < len(args) {
					i++
				}
			} else {
				out = append(out, arg)
			}
		default:
			out = append(out, arg)
		}
	}

	if !profileSet {
		out = append(out, "-profile:v", profile)
	}
	if !pixFmtSet {
		out = append(out, "-pix_fmt", "yuv444p")
	}
	if isVT && !allowSWSet {
		out = append(out, "-allow_sw", "0")
	}
	return out
}

// hardware444EncodersForPlatform lists hardware-only encoders eligible for
// 4:4:4 dry-run probing on the given platform and codec. Software encoders
// (libx264, libx265) are deliberately excluded.
func hardware444EncodersForPlatform(platform, codec string, available map[string]bool, gpuVendors []string, hasVAAPI bool) []string {
	if len(available) == 0 {
		return nil
	}
	hasVendor := func(want string) bool {
		return slices.Contains(gpuVendors, want)
	}
	var out []string
	if codec == CodecH265 {
		return hardwareHEVCEncodersForPlatform(platform, available, gpuVendors, hasVAAPI)
	}
	switch platform {
	case "windows":
		if hasVendor("nvidia") && available["h264_nvenc"] {
			out = append(out, "h264_nvenc")
		}
		if hasVendor("intel") && available["h264_qsv"] {
			out = append(out, "h264_qsv")
		}
		if hasVendor("amd") && available["h264_amf"] {
			out = append(out, "h264_amf")
		}
	case "darwin":
		if (hasVendor("apple") || hasVendor("macos-mid")) && available["h264_videotoolbox"] {
			out = append(out, "h264_videotoolbox")
		}
	case "linux":
		if hasVendor("nvidia") && available["h264_nvenc"] {
			out = append(out, "h264_nvenc")
		}
		if hasVAAPI && available["h264_vaapi"] {
			out = append(out, "h264_vaapi")
		}
	}
	return out
}

// chroma444ProbeArgs builds a 1-frame lavfi hardware dry-run encode command to
// verify real GPU/driver 4:4:4 support without touching software encoders.
func chroma444ProbeArgs(platform, encoderName string) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
	}
	vf := "format=yuv444p"
	if platform == "linux" && strings.HasSuffix(encoderName, "_vaapi") {
		args = append(args, "-vaapi_device", vaapiRenderDevice())
		vf = "format=yuv444p,hwupload"
	}
	args = append(args,
		"-f", "lavfi", "-i", "color=c=black:s=256x256:r=30:d=0.1",
		"-frames:v", "1",
		"-vf", vf,
		"-an",
		"-c:v", encoderName,
		"-profile:v", chroma444ProfileForEncoder(encoderName),
		"-pix_fmt", "yuv444p",
		"-bf", "0",
	)
	switch encoderName {
	case "hevc_nvenc", "h264_nvenc":
		args = append(args, "-preset", "p2", "-tune", "ull", "-zerolatency", "1")
	case "hevc_videotoolbox", "h264_videotoolbox":
		args = append(args, "-realtime", "1", "-allow_sw", "0")
	case "hevc_qsv", "h264_qsv":
		args = append(args, "-preset", "veryfast", "-async_depth", "1")
	case "hevc_amf", "h264_amf":
		args = append(args, "-usage", "ultralowlatency", "-quality", "speed")
	}
	return append(args, "-f", "null", "-")
}

func runChroma444DryRun(ctx context.Context, ffmpeg, platform, encoderName string) bool {
	if !isHardwareEncoderName(encoderName) {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := chroma444ProbeArgs(platform, encoderName)
	return ffmpegCommand(probeCtx, ffmpeg, args...).Run() == nil
}

// Hardware444Available reports whether the host has a verified hardware 4:4:4
// encoder for the given codec ("h264" or "h265") using the default FFmpeg path.
func Hardware444Available(codec string) bool {
	return Hardware444AvailableFor(resolvedDefaultFFmpeg(), codec)
}

// Hardware444AvailableFor probes hardware-only 4:4:4 encoding support for the
// given FFmpeg binary and video codec ("h264" or "h265"). Results are memoized
// per (ffmpeg, codec) using a real 1-frame lavfi dry-run encode and never fall
// back to software encoders.
func Hardware444AvailableFor(ffmpeg string, codec string) bool {
	normCodec, err := NormalizeCodec(codec)
	if err != nil {
		return false
	}
	if strings.TrimSpace(ffmpeg) == "" {
		ffmpeg = resolvedDefaultFFmpeg()
	}
	key := chroma444ProbeKey{ffmpeg: ffmpeg, codec: normCodec}

	chroma444CacheMu.Lock()
	if chroma444Broken[key] {
		chroma444CacheMu.Unlock()
		return false
	}
	if cached, ok := chroma444Cache[key]; ok {
		chroma444CacheMu.Unlock()
		return cached.supported
	}
	chroma444CacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	available, err := listEncodersCached(ctx, ffmpeg)
	if err != nil {
		return false
	}
	vendors, hasVAAPI := chroma444DetectGPUFn()
	candidates := hardware444EncodersForPlatform(runtime.GOOS, normCodec, available, vendors, hasVAAPI)
	supportedEncoders := make(map[string]bool)
	for _, enc := range candidates {
		if !isHardwareEncoderName(enc) {
			continue
		}
		if probe444EncoderFunc(ctx, ffmpeg, runtime.GOOS, enc) {
			supportedEncoders[enc] = true
		}
	}
	res := chroma444ProbeResult{
		supported: len(supportedEncoders) > 0,
		encoders:  supportedEncoders,
	}

	chroma444CacheMu.Lock()
	if chroma444Broken[key] {
		chroma444CacheMu.Unlock()
		return false
	}
	chroma444Cache[key] = res
	chroma444CacheMu.Unlock()
	return res.supported
}

func markChroma444Broken(ffmpeg, codec string) {
	normCodec, err := NormalizeCodec(codec)
	if err != nil {
		return
	}
	if strings.TrimSpace(ffmpeg) == "" {
		ffmpeg = resolvedDefaultFFmpeg()
	}
	key := chroma444ProbeKey{ffmpeg: ffmpeg, codec: normCodec}
	chroma444CacheMu.Lock()
	chroma444Broken[key] = true
	delete(chroma444Cache, key)
	chroma444CacheMu.Unlock()
}

func resetChroma444CacheForTest() {
	chroma444CacheMu.Lock()
	chroma444Cache = map[chroma444ProbeKey]chroma444ProbeResult{}
	chroma444Broken = map[chroma444ProbeKey]bool{}
	chroma444CacheMu.Unlock()
}

// chroma444EncoderCandidates returns hardware-only encoder candidates for 4:4:4
// mode. Zero-copy NV12-only paths (gpuFrames/cudaScale) and macOS 4:2:0 native
// paths (SCK/CGDS) are omitted because 4:4:4 requires explicit yuv444p frames.
func chroma444EncoderCandidates(platform, codec string) map[string][]encoderSettings {
	var raw map[string][]encoderSettings
	if codec == CodecH265 {
		raw = hevcEncoderCandidates(platform)
	} else {
		raw = encoderCandidates(platform)
		if platform == "linux" {
			nvenc := encoderSettings{name: "h264_nvenc", options: []string{
				"-preset", "p2", "-tune", "ull", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1",
			}}
			vaapi := encoderSettings{name: "h264_vaapi", useVAAPI: true, options: []string{
				"-idr_interval", "0",
			}}
			raw = map[string][]encoderSettings{
				nvenc.name: {nvenc},
				vaapi.name: {vaapi},
			}
		}
	}
	if len(raw) == 0 {
		return nil
	}
	filtered := make(map[string][]encoderSettings, len(raw))
	for name, list := range raw {
		if !isHardwareEncoderName(name) {
			continue
		}
		var kept []encoderSettings
		for _, cand := range list {
			if cand.gpuFrames || cand.cudaScale || cand.useSCK || cand.useCGDS {
				continue
			}
			kept = append(kept, cand)
		}
		if len(kept) > 0 {
			filtered[name] = kept
		}
	}
	return filtered
}

func chroma444EncoderOrder(platform, codec, requested string) []string {
	if requested != "" && requested != "auto" {
		target := requested
		if codec == CodecH265 {
			if mapped := mapToHEVCEncoder(requested); mapped != "" {
				target = mapped
			}
		}
		if !isHardwareEncoderName(target) {
			return nil
		}
		return []string{target}
	}
	if codec == CodecH265 {
		return hevcEncoderOrder(platform, "auto")
	}
	switch platform {
	case "windows":
		return []string{"h264_nvenc", "h264_qsv", "h264_amf"}
	case "darwin":
		return []string{"h264_videotoolbox"}
	case "linux":
		return []string{"h264_nvenc", "h264_vaapi"}
	default:
		return nil
	}
}

func chroma444UnavailableError(detail string) error {
	if detail == "" {
		return ErrChroma444Unavailable
	}
	return fmt.Errorf("%w: %s", ErrChroma444Unavailable, detail)
}
