// Package capture sends local desktop video as H.264 RTP from FFmpeg.
package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	payloadType    = 96
	packetSize     = 1150
	startupTimeout = 6 * time.Second
	stallTimeout   = 5 * time.Second
	minBitrateKbps = 100
	maxBitrateKbps = 200_000
)

// Config limits the encoded size. Capture always covers the selected display.
type encoderReportKey struct{}
type surfaceReportKey struct{}

// WithSurfaceReport notifies the host on the first packet from each
// capture attempt. Changing the capture path invalidates the viewer's check.
func WithSurfaceReport(ctx context.Context, fn func(composited bool)) context.Context {
	return context.WithValue(ctx, surfaceReportKey{}, fn)
}

// WithEncoderReport attaches a per-session callback. Only a backend that
// emitted a packet can report its name, never a failed probing candidate.
func WithEncoderReport(ctx context.Context, fn func(string)) context.Context {
	return context.WithValue(ctx, encoderReportKey{}, fn)
}

type Config struct {
	FFmpeg           string
	Encoder          string
	Codec            string // "" / "h264" (default) or "h265" (hardware-only HEVC)
	Chroma444        bool   // opt-in hardware-only 4:4:4 full chroma sharp text mode
	Display          string
	Width            int
	Height           int
	FPS              int
	BitrateKbps      int
	H264Level        int
	H264Profile      string
	BitrateUpdates   *BitrateUpdates
	FrameRateUpdates *FrameRateUpdates
	KeyFrameRequests <-chan struct{}
	VirtualTarget    DisplayModeSpec
	VDDAttached      bool
	VDDManaged       bool // service owns hotplug decisions, including a deliberate skip
	HideCursor       bool
	nativeSize       bool
	useDXGIAdapter   bool
	dxgiAdapter      int
	dxgiOutput       int
	dxgiVendorID     uint32
	monitorless      bool
	x11Size          string
}

// A failed output lookup affects every ddagrab encoder, but not gdigrab.
func skipMissingOutput(platform string, missing, useGDI bool) bool {
	return platform == "windows" && missing && !useGDI
}

// Start streams RTP until FFmpeg stops, write fails, or the context is canceled.
// The callback is synchronous and must copy the packet if it keeps it after returning.
func Start(ctx context.Context, config Config, write func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if write == nil {
		return errors.New("capture requires a packet callback")
	}
	if err := config.normalize(); err != nil {
		return err
	}
	if err := preparePlatformCapture(&config); err != nil {
		return err
	}

	candidates := encoderCandidatesForConfig(runtime.GOOS, config)
	if len(candidates) == 0 {
		if config.Chroma444 {
			return chroma444UnavailableError(fmt.Sprintf("unsupported on %s", runtime.GOOS))
		}
		if config.Codec == CodecH265 {
			return fmt.Errorf("%w: unsupported on %s", ErrHEVCUnavailable, runtime.GOOS)
		}
		return fmt.Errorf("screen capture is unavailable on %s", runtime.GOOS)
	}
	if config.Encoder != "auto" {
		lookup := config.Encoder
		if config.Codec == CodecH265 {
			if mapped := mapToHEVCEncoder(lookup); mapped != "" {
				lookup = mapped
			}
		}
		if _, supported := candidates[lookup]; !supported {
			if config.Chroma444 {
				return chroma444UnavailableError(fmt.Sprintf("unsupported %s 4:4:4 encoder %q", runtime.GOOS, config.Encoder))
			}
			if config.Codec == CodecH265 {
				return fmt.Errorf("%w: unsupported %s H.265 encoder %q", ErrHEVCUnavailable, runtime.GOOS, config.Encoder)
			}
			return fmt.Errorf("unsupported %s capture encoder %q", runtime.GOOS, config.Encoder)
		}
	}
	config.nativeSize = canCaptureAtNativeSize(config)

	available, err := listEncodersCached(ctx, config.FFmpeg)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}

	defer KeepDisplayAwake()()
	defer beginLowLatencyTimer()()
	WakeDisplay()

	buildOrder := func(cfg Config, target DXGIOutputInfo) []encoderSettings {
		var ddaOrder, gdiOrder []encoderSettings
		names := encoderOrderForConfig(runtime.GOOS, cfg)
		if cfg.Codec == CodecH265 {
			lastDXGIHEVCEncoder.Load().prefer(names, cfg.FFmpeg, target)
		} else {
			lastDXGIEncoder.Load().prefer(names, cfg.FFmpeg, target)
		}
		preferCGDS := runtime.GOOS == "darwin" && cfg.Codec != CodecH265 && !cfg.Chroma444 && preferCGDisplayStream()
		for _, name := range names {
			if !available[name] {
				continue
			}
			var perName []encoderSettings
			for _, candidate := range candidates[name] {
				if runtime.GOOS == "windows" {
					if candidate.gpuFrames {
						if !cfg.nativeSize {
							continue
						}
						// Skip zero-copy NVENC directly on non-NVIDIA D3D11 adapters
						// (e.g. hybrid Intel/AMD iGPU); hwdownload -> NVENC still works.
						if (candidate.name == "h264_nvenc" || candidate.name == "hevc_nvenc") && cfg.useDXGIAdapter && cfg.dxgiVendorID != 0 && cfg.dxgiVendorID != 0x10DE {
							continue
						}
					}
					if candidate.cudaScale && (cfg.nativeSize || cudaScaleBroken.Load()) {
						continue
					}
				}
				if runtime.GOOS == "darwin" {
					if candidate.useSCK && (!sckVideoSupported() || darwinSCKBroken.Load()) {
						continue
					}
					if candidate.useCGDS && (!cgdsVideoSupported() || darwinCGDSBroken.Load()) {
						continue
					}
				}
				perName = append(perName, candidate)
			}
			if preferCGDS {
				var cgdsFirst, rest []encoderSettings
				for _, c := range perName {
					if c.useCGDS {
						cgdsFirst = append(cgdsFirst, c)
					} else {
						rest = append(rest, c)
					}
				}
				perName = append(cgdsFirst, rest...)
			}
			for _, candidate := range perName {
				if candidate.useGDI {
					gdiOrder = append(gdiOrder, candidate)
				} else {
					ddaOrder = append(ddaOrder, candidate)
				}
			}
		}
		return append(ddaOrder, gdiOrder...)
	}

	if len(buildOrder(config, DXGIOutputInfo{})) == 0 {
		if config.Chroma444 {
			markChroma444Broken(config.FFmpeg, config.Codec)
			return chroma444UnavailableError(fmt.Sprintf("FFmpeg has no usable hardware 4:4:4 encoder for %s/%s (requested %s)", runtime.GOOS, config.Codec, config.Encoder))
		}
		if config.Codec == CodecH265 {
			hevcHardwareBroken.Store(true)
			return fmt.Errorf("%w: FFmpeg has no usable hardware H.265 encoder for %s (requested %s)", ErrHEVCUnavailable, runtime.GOOS, config.Encoder)
		}
		return fmt.Errorf("FFmpeg has no usable H.264 encoder for %s (requested %s)", runtime.GOOS, config.Encoder)
	}
	var failures []error
	preferGDI := false
	systemCapture := runtime.GOOS == "windows" && IsRunningAsSystem()
	previousDesktop := ""
	wakeRetried := false
	vddResetTried := config.VDDManaged
	vddAttempted := config.VDDAttached || config.VDDManaged
	var fallbackLease *VirtualDisplayLease
	defer func() {
		if fallbackLease != nil {
			fallbackLease.Close()
		}
	}()
	for ctx.Err() == nil {
		targetDesktop := ""
		activeDesk := ""
		if systemCapture {
			activeDesk = ActiveInputDesktop()
			// DXGI can exit before the desktop watcher sees the switch. A GDI
			// fallback from the previous desktop must not carry over to this one.
			if captureDesktopChanged(previousDesktop, activeDesk) {
				preferGDI = false
				failures = nil
			}
			previousDesktop = activeDesk
			if activeDesk != "" && !strings.EqualFold(activeDesk, "Default") {
				// Attach FFmpeg to winsta0\Winlogon (or Screen-saver) and try DXGI
				// ddagrab FIRST: on Windows 10/11, LogonUI (Lock Screen) and UAC
				// are DWM-rendered, where gdigrab captures solid black while
				// LocalSystem ddagrab captures the real Lock Screen at 60 fps.
				targetDesktop = `winsta0\` + activeDesk
			}
		}

		iterConfig := config
		var encoderTarget DXGIOutputInfo
		if runtime.GOOS == "windows" {
			target, ok := resolveDXGITarget(config.Display)
			if !ok && !vddAttempted && fallbackLease == nil {
				if installed, _ := VDDStatus(); installed {
					vddAttempted = true
					vTarget := config.VirtualTarget
					if vTarget.Width < 640 || vTarget.Height < 480 {
						vTarget = DisplayModeSpec{Width: min(max(config.Width, 1280), 3840), Height: min(max(config.Height, 720), 2160), Hz: min(max(config.FPS, 30), 60)}
					}
					if lease, vErr := AttachVirtualDisplay(ctx, vTarget); vErr == nil {
						fallbackLease = lease
						target, ok = resolveDXGITarget(config.Display)
					} else {
						slog.Warn("virtual monitor unavailable, retaining GDI fallback", "err", vErr)
					}
				}
			}
			if ok {
				if config.Display == "0" && target.Attached && target.VendorID == 0x10DE && len(EnumerateDXGIOutputs()) == 1 {
					iterConfig.monitorless = noMonitorChild(target.DeviceName)
				}
				if config.Encoder == "auto" && target.Attached && !target.Software && targetDesktop == "" {
					encoderTarget = target
				}
				iterConfig.nativeSize = canCaptureAtNativeSizeForOutput(iterConfig, target, true)
				iterConfig.dxgiVendorID = target.VendorID
				if target.AdapterIndex > 0 {
					iterConfig.useDXGIAdapter = true
					iterConfig.dxgiAdapter = target.AdapterIndex
					iterConfig.dxgiOutput = target.OutputIndex
				} else {
					iterConfig.Display = strconv.Itoa(target.OutputIndex)
				}
				slog.Info("resolved DXGI capture target",
					"adapter", target.AdapterIndex,
					"output", target.OutputIndex,
					"device", target.DeviceName,
					"adapterName", target.AdapterName,
					"size", fmt.Sprintf("%dx%d", target.Width, target.Height),
					"native", iterConfig.nativeSize,
					"desktop", targetDesktop,
				)
			} else {
				iterConfig.nativeSize = canCaptureAtNativeSizeForOutput(iterConfig, DXGIOutputInfo{}, false)
				slog.Warn("no active DXGI output enumerated before capture", "desktop", targetDesktop, "dxgi", formatDXGISummary(EnumerateDXGIAdapters()))
			}
		} else if runtime.GOOS == "darwin" && !vddAttempted && fallbackLease == nil && NeedsVirtualDisplay() {
			if installed, _ := VDDStatus(); installed {
				vddAttempted = true
				vTarget := config.VirtualTarget
				if vTarget.Width < 640 || vTarget.Height < 480 {
					vTarget = DisplayModeSpec{Width: min(max(config.Width, 1280), 3840), Height: min(max(config.Height, 720), 2160), Hz: min(max(config.FPS, 30), 60)}
				}
				if lease, vErr := EnsureVirtualDisplay(ctx, vTarget); vErr == nil && lease != nil {
					fallbackLease = lease
					iterConfig.nativeSize = canCaptureAtNativeSize(iterConfig)
				} else if vErr != nil {
					slog.Warn("macOS virtual display unavailable", "err", vErr)
				}
			}
		}
		order := buildOrder(iterConfig, encoderTarget)
		// On a single NVIDIA display, WGC can deliver frames even if a
		// simulated console output doesn't support Desktop Duplication.
		wgcFirst := false
		if runtime.GOOS == "windows" && targetDesktop == "" && config.Display == "0" && encoderTarget.Attached && encoderTarget.VendorID == 0x10DE && len(order) > 0 && (order[0].name == "h264_nvenc" || order[0].name == "hevc_nvenc") && len(EnumerateDXGIOutputs()) == 1 {
			wgcFirst = iterConfig.monitorless
			order = withGraphicsCapture(order, wgcFirst)
		}

		// When running as LocalSystem, watch for desktop transitions
		// (Winlogon <-> Default for lock-screen unlock or UAC prompts) and
		// seamlessly switch FFmpeg without tearing down the WebRTC session.
		iterCtx, iterCancel := context.WithCancel(ctx)
		switchedDesktop := atomic.Bool{}
		var watchDone chan struct{}
		if systemCapture {
			watchDone = make(chan struct{})
			go func(initial string) {
				defer close(watchDone)
				ticker := time.NewTicker(400 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-iterCtx.Done():
						return
					case <-ticker.C:
						cur := ActiveInputDesktop()
						if captureDesktopChanged(initial, cur) {
							slog.Info("active Windows desktop switched, restarting capture seamlessly", "from", initial, "to", cur)
							switchedDesktop.Store(true)
							iterCancel()
							return
						}
					}
				}
			}(activeDesk)
		}

		progressed := false
		sawNoDXGI := false
		ddaTimedOut := false
		needVDDReset := false
		for _, encoder := range order {
			if preferGDI && !encoder.useGDI && runtime.GOOS == "windows" {
				continue
			}
			// If ddagrab already timed out waiting for the first frame from this
			// DXGI output, do not waste 24-32s repeating ddagrab on other encoders.
			if encoder.useWGC && !wgcFirst && !ddaTimedOut {
				continue
			}
			if ddaTimedOut && !encoder.useGDI && !encoder.useWGC && runtime.GOOS == "windows" {
				continue
			}
			if skipMissingOutput(runtime.GOOS, sawNoDXGI, encoder.useGDI) {
				continue
			}
			var started bool
			var err error
			// A live update carries over if the active backend has to restart.
			iterConfig.BitrateKbps = config.BitrateUpdates.currentOr(config.BitrateKbps)
			send := write
			report, _ := ctx.Value(encoderReportKey{}).(func(string))
			surface, _ := ctx.Value(surfaceReportKey{}).(func(bool))
			if report != nil || surface != nil {
				var once sync.Once
				send = func(packet []byte) error {
					once.Do(func() {
						if report != nil {
							report(encoder.name)
						}
						if surface != nil {
							compatible := !encoder.useGDI
							if runtime.GOOS == "darwin" {
								compatible = encoder.useSCK && DarwinCurtainCaptureReady()
							}
							surface(compatible)
						}
					})
					if err := ctx.Err(); err != nil {
						return err
					}
					return write(packet)
				}
			}
			if encoder.useSCK {
				started, err = streamSCKVideo(iterCtx, iterConfig, encoder, send)
			} else if encoder.useCGDS {
				started, err = streamCGDSVideo(iterCtx, iterConfig, encoder, send)
			} else {
				started, err = stream(iterCtx, iterConfig, encoder, targetDesktop, send)
			}
			if runtime.GOOS == "darwin" && encoder.useSCK && surface != nil {
				surface(false)
			}
			if ctx.Err() != nil {
				if started && encoderTarget.Attached && !encoder.useGDI && encoder.name != "libx264" {
					choice := &dxgiEncoderChoice{config.FFmpeg, encoderTarget, encoder.name}
					if config.Codec == CodecH265 {
						lastDXGIHEVCEncoder.Store(choice)
					} else {
						lastDXGIEncoder.Store(choice)
					}
				}
				iterCancel()
				if watchDone != nil {
					<-watchDone
				}
				return ctx.Err()
			}
			if switchedDesktop.Load() {
				break
			}
			if started {
				progressed = true
				slog.Warn("desktop capture interrupted, restarting", "encoder", encoder.name, "gdi", encoder.useGDI, "desktop", targetDesktop, "err", err)
				// If ddagrab stalled or lost DXGI access, switch to gdigrab on retry.
				if !encoder.useGDI && runtime.GOOS == "windows" {
					preferGDI = true
				}
				break
			}
			failures = append(failures, err)
			if isNoDXGIOutputError(err) {
				sawNoDXGI = true
			}
			if len(failures) <= 6 {
				slog.Warn("capture candidate failed, trying next", "encoder", encoder.name, "gdi", encoder.useGDI, "desktop", targetDesktop, "err", err)
			}
			if !encoder.useGDI && !encoder.useWGC && runtime.GOOS == "windows" && isNoRTPTimeoutError(err) {
				ddaTimedOut = true
				// On a headless host with a frozen/stale Parsec VDD output,
				// reset and re-attach a fresh virtual display before falling
				// back to gdigrab.
				if !vddResetTried && (HasOnlyParsecVirtualDisplay() || NeedsVirtualDisplay()) {
					if installed, _ := VDDStatus(); installed {
						needVDDReset = true
						break
					}
				}
			}
			if encoder.cudaScale {
				cudaScaleBroken.Store(true)
				slog.Warn("CUDA scaling unavailable, using CPU scaling from now on", "err", err)
			}
			if runtime.GOOS == "darwin" && isDarwinScreenPermissionDeniedError(err) {
				if screenOK, _ := PlatformPermissions(); !screenOK || strings.Contains(strings.ToLower(err.Error()), "declined tcc") {
					slog.Warn("macOS Screen Recording permission denied, stopping fallback to avoid repeated TCC prompts", "err", err)
					break
				}
			}
			if runtime.GOOS == "darwin" && (errors.Is(err, os.ErrDeadlineExceeded) || isNoRTPTimeoutError(err)) {
				if encoder.useSCK {
					darwinSCKBroken.Store(true)
					slog.Warn("ScreenCaptureKit timed out with no frames, skipping on subsequent restarts", "err", err)
				} else if encoder.useCGDS {
					darwinCGDSBroken.Store(true)
					slog.Warn("CGDisplayStream timed out with no frames, skipping on subsequent restarts", "err", err)
				}
			}
		}
		iterCancel()
		if watchDone != nil {
			<-watchDone
			// A short-lived FFmpeg failure can finish between watcher ticks.
			if switchedDesktop.Load() || captureDesktopChanged(activeDesk, ActiveInputDesktop()) {
				preferGDI = false
				failures = nil
				progressed = true
			}
		}
		if !progressed {
			if needVDDReset && !vddResetTried {
				vddResetTried = true
				target := config.VirtualTarget
				if target.Width < 640 || target.Height < 480 {
					target = DisplayModeSpec{Width: min(max(config.Width, 1280), 3840), Height: min(max(config.Height, 720), 2160), Hz: min(max(config.FPS, 30), 60)}
				}
				if fallbackLease != nil {
					fallbackLease.Close()
					fallbackLease = nil
				}
				if lease, vErr := ResetAndAttachVirtualDisplay(ctx, target); vErr == nil {
					fallbackLease = lease
					failures = nil
					preferGDI = false
					continue
				} else {
					slog.Warn("failed to reset frozen virtual display, falling back to GDI", "err", vErr)
					preferGDI = true
					continue
				}
			}
			if preferGDI && targetDesktop == "" {
				preferGDI = false
				continue
			}
			joined := errors.Join(failures...)
			// Headless fallback: if Windows reported a ghost adapter with no
			// DXGI output and Parsec VDD is installed, attach a virtual monitor
			// on demand and retry immediately.
			if runtime.GOOS == "windows" && !vddAttempted && fallbackLease == nil && isNoDXGIOutputError(joined) {
				if installed, _ := VDDStatus(); installed {
					vddAttempted = true
					target := config.VirtualTarget
					if target.Width < 640 || target.Height < 480 {
						target = DisplayModeSpec{Width: min(max(config.Width, 1280), 3840), Height: min(max(config.Height, 720), 2160), Hz: min(max(config.FPS, 30), 60)}
					}
					if lease, vErr := AttachVirtualDisplay(ctx, target); vErr == nil {
						fallbackLease = lease
						failures = nil
						preferGDI = false
						continue
					}
				}
			}
			// If a sleeping unlocked monitor had not finished waking up yet,
			// nudge Windows once more and retry before giving up.
			if runtime.GOOS == "windows" && !wakeRetried && isAccessDeniedError(joined) {
				diag := DesktopDiagnostics()
				if !diag.Locked && !diag.DisconnectedSession() {
					wakeRetried = true
					failures = nil
					slog.Warn("capture access denied on unlocked desktop; waking display and retrying", "display", diag.Format())
					WakeDisplay()
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(450 * time.Millisecond):
					}
					continue
				}
			}
			if config.Chroma444 {
				markChroma444Broken(config.FFmpeg, config.Codec)
				return fmt.Errorf("%w: %w", ErrChroma444Unavailable, joined)
			}
			if config.Codec == CodecH265 {
				hevcHardwareBroken.Store(true)
				return fmt.Errorf("%w: %w", ErrHEVCUnavailable, joined)
			}
			return fmt.Errorf("start desktop capture: %w", joined)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return ctx.Err()
}

// Windows can briefly return an empty desktop name during a transition.
func captureDesktopChanged(previous, current string) bool {
	return current != "" && !strings.EqualFold(previous, current)
}

func (c *Config) normalize() error {
	if c.FFmpeg == "" {
		c.FFmpeg = "ffmpeg"
	}
	if c.Encoder == "" {
		c.Encoder = "auto"
	}
	codec, err := NormalizeCodec(c.Codec)
	if err != nil {
		return err
	}
	c.Codec = codec
	if c.Display == "" {
		c.Display = "0"
	}
	display, err := strconv.ParseUint(c.Display, 10, 31)
	if err != nil {
		return errors.New("display must be a nonnegative integer")
	}
	c.Display = strconv.FormatUint(display, 10)
	if c.Width == 0 {
		c.Width = 1920
	}
	if c.Height == 0 {
		c.Height = 1080
	}
	if c.FPS == 0 {
		c.FPS = 30
	}
	if c.BitrateKbps == 0 {
		c.BitrateKbps = 10_000
	}
	if c.Width < 2 || c.Width > 8192 || c.Height < 2 || c.Height > 8192 {
		return errors.New("capture dimensions must be between 2 and 8192 pixels")
	}
	if c.FPS < 1 || c.FPS > 240 {
		return errors.New("capture FPS must be between 1 and 240")
	}
	if c.BitrateKbps < minBitrateKbps || c.BitrateKbps > maxBitrateKbps {
		return errors.New("capture bitrate must be between 100 and 200000 kbps")
	}
	switch c.H264Level {
	case 0, 31, 40, 42, 52:
	default:
		return errors.New("unsupported H.264 capture level")
	}
	return nil
}

var (
	encoderCacheMu      sync.Mutex
	encoderCache        = map[string]map[string]bool{}
	lastDXGIEncoder     atomic.Pointer[dxgiEncoderChoice]
	lastDXGIHEVCEncoder atomic.Pointer[dxgiEncoderChoice]
	// cudaScaleBroken remembers that GPU scaling failed on this machine so
	// later restarts go straight to the working pipeline.
	cudaScaleBroken  atomic.Bool
	darwinSCKBroken  atomic.Bool
	darwinCGDSBroken atomic.Bool
)

// Remember the hardware encoder that delivered desktop video before a normal
// stop or reconfiguration. Leave the first probe and all fallbacks intact on
// hybrid systems where the encoding GPU can differ from the display GPU.
type dxgiEncoderChoice struct {
	ffmpeg string
	target DXGIOutputInfo
	name   string
}

func (choice *dxgiEncoderChoice) prefer(names []string, ffmpeg string, target DXGIOutputInfo) {
	if choice == nil || !target.Attached || choice.target != target || choice.ffmpeg != ffmpeg {
		return
	}
	if i := slices.Index(names, choice.name); i > 0 {
		copy(names[1:i+1], names[:i])
		names[0] = choice.name
	}
}

// listEncodersCached runs `ffmpeg -encoders` once per FFmpeg binary so
// reconnects and adaptive bitrate restarts do not pay the probe cost again.
func listEncodersCached(ctx context.Context, ffmpeg string) (map[string]bool, error) {
	encoderCacheMu.Lock()
	cached, ok := encoderCache[ffmpeg]
	encoderCacheMu.Unlock()
	if ok {
		return cached, nil
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, startupTimeout)
	encoders, err := ffmpegCommand(probeCtx, ffmpeg, "-hide_banner", "-encoders").Output()
	cancelProbe()
	if err != nil {
		return nil, fmt.Errorf("list FFmpeg encoders using %q: %w", ffmpeg, err)
	}
	available := listedEncoders(string(encoders))
	encoderCacheMu.Lock()
	encoderCache[ffmpeg] = available
	encoderCacheMu.Unlock()
	return available, nil
}

func listedEncoders(output string) map[string]bool {
	encoders := make(map[string]bool)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && len(fields[0]) == 6 && fields[0][0] == 'V' && fields[1] != "=" {
			encoders[fields[1]] = true
		}
	}
	return encoders
}

func withGraphicsCapture(order []encoderSettings, first bool) []encoderSettings {
	wgc := order[0]
	wgc.useWGC = true
	// Scaled capture uses the existing BGRA download + swscale path.
	// A WGC error must not disable CUDA for future DDA sessions.
	wgc.cudaScale = false
	if first {
		return slices.Insert(order, 0, wgc)
	}
	return slices.Insert(order, 1, wgc)
}

func stream(ctx context.Context, config Config, encoder encoderSettings, desktop string, write func([]byte) error) (bool, error) {
	listener := net.ListenConfig{Control: configureLoopbackSocket}
	conn, err := listener.ListenPacket(ctx, "udp4", "127.0.0.1:0")
	if err != nil {
		return false, fmt.Errorf("listen for FFmpeg RTP: %w", err)
	}
	defer conn.Close()
	// Absorb large IDR keyframe bursts without dropping packets on loopback.
	_ = conn.(*net.UDPConn).SetReadBuffer(4 * 1024 * 1024)
	firstFrameTimeout := startupTimeout
	if encoder.useWGC {
		firstFrameTimeout = 2300 * time.Millisecond
	} else if config.monitorless && !encoder.useGDI {
		// Secure desktops cannot use WGC. Give DDA a chance without
		// holding the login screen for the normal six-second timeout.
		firstFrameTimeout = 1500 * time.Millisecond
	}
	if err := conn.SetReadDeadline(time.Now().Add(firstFrameTimeout)); err != nil {
		return false, err
	}

	processCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr diagnosticTail
	args := ffmpegArgs(runtime.GOOS, config, encoder, conn.LocalAddr().String())
	slog.Info("starting FFmpeg capture", "bin", config.FFmpeg, "encoder", encoder.name, "gdi", encoder.useGDI, "native", config.nativeSize, "desktop", desktop, "args", strings.Join(args, " "))
	waitProc, err := startFFmpegProcess(processCtx, config.FFmpeg, args, desktop, &stderr)
	if err != nil {
		return false, fmt.Errorf("start FFmpeg (%s): %w", encoder.name, err)
	}
	finished := make(chan error, 1)
	go func() {
		finished <- waitProc()
		_ = conn.Close()
	}()
	var readErr, writeErr error
	started := false
	firstPktCh := make(chan struct{})
	if runtime.GOOS == "windows" && !encoder.useGDI {
		// On a completely static Windows desktop, ddagrab waits until DWM
		// composites at least one frame; gently nudge a 2x2 corner repaint if
		// the first RTP packet has not arrived within 350ms / 1.2s.
		go func() {
			for _, delay := range []time.Duration{350 * time.Millisecond, 850 * time.Millisecond} {
				select {
				case <-firstPktCh:
					return
				case <-processCtx.Done():
					return
				case <-time.After(delay):
					NudgeDesktopFrame()
				}
			}
		}()
	}
	packet := make([]byte, packetSize+1)
	for {
		size, _, err := conn.ReadFrom(packet)
		if err != nil {
			readErr = err
			break
		}
		if size < 12 || size > packetSize || packet[0]>>6 != 2 || packet[1]&0x7f != payloadType {
			continue
		}
		// For WGC, don't allow an idle wait until the RTP marker ends
		// the first frame. A truncated IDR still needs a startup timeout.
		endOfFrame := packet[1]&0x80 != 0
		if !started && (!encoder.useWGC || endOfFrame) {
			started = true
			close(firstPktCh)
			slog.Info("desktop capture started", "encoder", encoder.name, "gpu_frames", encoder.gpuFrames, "gdi", encoder.useGDI, "wgc", encoder.useWGC)
		}
		// WGC is event driven. A static display may produce no packets for
		// minutes. Process exit, cancellation and desktop switches still
		// close the UDP socket via the wait goroutine.
		deadline := time.Now().Add(stallTimeout)
		if encoder.useWGC && endOfFrame {
			deadline = time.Time{}
		}
		if err := conn.SetReadDeadline(deadline); err != nil {
			readErr = err
			break
		}
		if err := write(packet[:size]); err != nil {
			writeErr = err
			break
		}
	}
	cancel()
	processErr := <-finished
	if ctx.Err() != nil {
		return started, ctx.Err()
	}
	if writeErr != nil {
		return started, fmt.Errorf("deliver RTP packet: %w", writeErr)
	}
	if errors.Is(readErr, net.ErrClosed) {
		readErr = processErr
		if readErr == nil {
			readErr = errors.New("FFmpeg exited")
		}
	}
	if !started {
		if netErr, ok := readErr.(net.Error); ok && netErr.Timeout() {
			readErr = fmt.Errorf("no RTP packets within %s: %w", firstFrameTimeout, readErr)
		}
	}
	diagnostics := strings.TrimSpace(string(stderr))
	if diagnostics != "" {
		return started, fmt.Errorf("FFmpeg (%s): %w\n%s", encoder.name, readErr, diagnostics)
	}
	return started, fmt.Errorf("FFmpeg (%s): %w", encoder.name, readErr)
}

// diagnosticTail keeps the most recent FFmpeg messages without growing with the session.
type diagnosticTail []byte

func ffmpegCommand(ctx context.Context, filename string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filename, args...)
	configureFFmpegProcess(cmd)
	return cmd
}

func (tail *diagnosticTail) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*tail = append((*tail)[:0], p[n-limit:]...)
		return n, nil
	}
	if discard := len(*tail) + n - limit; discard > 0 {
		*tail = (*tail)[:copy(*tail, (*tail)[discard:])]
	}
	*tail = append(*tail, p...)
	return n, nil
}
