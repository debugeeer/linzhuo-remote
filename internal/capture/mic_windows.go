package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"golang.org/x/sys/windows"
)

// VirtualMicInfo describes a paired virtual loopback audio cable on Windows
// (for example VB-Audio Virtual Cable: "CABLE Input" -> "CABLE Output").
type VirtualMicInfo struct {
	Name        string
	RenderID    string
	RenderName  string
	CaptureID   string
	CaptureName string
}

type wasapiEndpointDesc struct {
	id   string
	name string
}

var (
	clsidPolicyConfigClient = ole.NewGUID("{870af99c-171d-4f9e-af0d-e63df40c2bc9}")
	iidPolicyConfig         = ole.NewGUID("{f8679f50-850a-41cf-9c72-430f290290c8}")
)

// iPolicyConfig matches Windows' undocumented IPolicyConfig COM vtable used to
// switch the default recording endpoint during remote microphone forwarding.
type iPolicyConfig struct {
	ole.IUnknown
}

type iPolicyConfigVtbl struct {
	ole.IUnknownVtbl
	GetMixFormat          uintptr
	GetDeviceFormat       uintptr
	ResetDeviceFormat     uintptr
	SetDeviceFormat       uintptr
	GetProcessingPeriod   uintptr
	SetProcessingPeriod   uintptr
	GetShareMode          uintptr
	SetShareMode          uintptr
	GetPropertyValue      uintptr
	SetPropertyValue      uintptr
	SetDefaultEndpoint    uintptr
	SetEndpointVisibility uintptr
}

func (p *iPolicyConfig) setDefaultEndpoint(deviceID string, role uint32) error {
	ptr, err := windows.UTF16PtrFromString(deviceID)
	if err != nil {
		return err
	}
	vtbl := (*iPolicyConfigVtbl)(unsafe.Pointer(p.RawVTable))
	hr, _, _ := syscall.SyscallN(vtbl.SetDefaultEndpoint, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(ptr)), uintptr(role))
	if int32(hr) < 0 {
		return ole.NewError(hr)
	}
	return nil
}

// MicAvailable reports whether a supported virtual microphone cable is installed
// and can be used without mixing the host's own playback into the microphone.
func MicAvailable() bool {
	name, problem := MicStatus()
	return name != "" && problem == ""
}

// MicDeviceName returns the friendly name of the detected virtual mic driver, or "".
func MicDeviceName() string {
	name, _ := MicStatus()
	return name
}

// MicStatus returns the detected virtual mic driver name and, when it cannot
// be used safely, a user-facing explanation.
func MicStatus() (name, problem string) {
	info, ok, cableIsDefaultPlayback, hasSink := probeVirtualMic()
	if !ok {
		return "", ""
	}
	if cableIsDefaultPlayback && !hasSink {
		return info.Name, cableDefaultProblem(info, false)
	}
	return info.Name, ""
}

func cableDefaultProblem(info VirtualMicInfo, hasSink bool) string {
	if hasSink {
		return fmt.Sprintf("本机的默认播放设备是「%s」，与虚拟麦克风是同一条线，且自动切换默认播放设备未生效，请在 Windows 声音设置中将默认播放设备改为扬声器或耳机后重试。", info.RenderName)
	}
	return fmt.Sprintf("本机的默认播放设备是「%s」，与虚拟麦克风是同一条线，且没有其他可用的播放设备来转发本机声音，暂无法同时使用语音输入。", info.RenderName)
}

// MicRenderDeviceID returns the WASAPI render endpoint ID used to feed the virtual mic, or "".
func MicRenderDeviceID() string {
	info, ok := FindVirtualMic()
	if !ok {
		return ""
	}
	return info.RenderID
}

// FindVirtualMic inspects active Windows audio endpoints for a loopback virtual
// audio cable (VB-Audio Virtual Cable, VB-Cable A-D, or Virtual Audio Cable).
func FindVirtualMic() (VirtualMicInfo, bool) {
	info, ok, _, _ := probeVirtualMic()
	return info, ok
}

func probeVirtualMic() (VirtualMicInfo, bool, bool, bool) {
	var info VirtualMicInfo
	var ok, isDefault, hasSink bool
	onCOMThread(func(enumerator *wca.IMMDeviceEnumerator) {
		renders := listEndpoints(enumerator, wca.ERender)
		info, ok = matchVirtualMicPair(renders, listEndpoints(enumerator, wca.ECapture))
		if ok {
			isDefault = cableIsDefaultPlayback(enumerator, info)
			hasSink = pickSessionSink(renders, info.RenderID) != ""
		}
	})
	return info, ok, isDefault, hasSink
}

// cableIsDefaultPlayback reports whether Windows currently plays system sound
// into the same virtual cable that would carry the controller's voice.
func cableIsDefaultPlayback(enumerator *wca.IMMDeviceEnumerator, info VirtualMicInfo) bool {
	for _, role := range []uint32{wca.EConsole, wca.EMultimedia, wca.ECommunications} {
		if strings.EqualFold(defaultEndpointID(enumerator, wca.ERender, role), info.RenderID) {
			return true
		}
	}
	return false
}

func coInitMultithreaded() error {
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		var result *ole.OleError
		if !errors.As(err, &result) || result.Code() != 1 { // S_FALSE
			return err
		}
	}
	return nil
}

func listEndpoints(enumerator *wca.IMMDeviceEnumerator, flow uint32) []wasapiEndpointDesc {
	var collection *wca.IMMDeviceCollection
	if err := enumerator.EnumAudioEndpoints(flow, wca.DEVICE_STATE_ACTIVE, &collection); err != nil || collection == nil {
		return nil
	}
	defer collection.Release()
	var count uint32
	if err := collection.GetCount(&count); err != nil {
		return nil
	}
	result := make([]wasapiEndpointDesc, 0, count)
	for i := range count {
		var dev *wca.IMMDevice
		if err := collection.Item(i, &dev); err != nil || dev == nil {
			continue
		}
		var id string
		_ = dev.GetId(&id)
		name := endpointFriendlyName(dev)
		dev.Release()
		if id != "" && name != "" {
			result = append(result, wasapiEndpointDesc{id: id, name: name})
		}
	}
	return result
}

func endpointFriendlyName(dev *wca.IMMDevice) string {
	var store *wca.IPropertyStore
	if err := dev.OpenPropertyStore(wca.STGM_READ, &store); err != nil || store == nil {
		return ""
	}
	defer store.Release()
	var pv wca.PROPVARIANT
	if err := store.GetValue(&wca.PKEY_Device_FriendlyName, &pv); err != nil {
		return ""
	}
	return pv.String()
}

// matchVirtualMicPair pairs a virtual audio cable's playback (input) endpoint
// with its recording (output/microphone) endpoint.
func matchVirtualMicPair(renders, captures []wasapiEndpointDesc) (VirtualMicInfo, bool) {
	// Priority 1: Standard VB-Audio Virtual Cable (including renamed capture endpoints
	// such as "XLive Studio (VB-Audio Virtual Cable)" as well as default "CABLE Output").
	if info, ok := matchByDriver(renders, captures, "VB-Audio Virtual Cable",
		func(r string) int {
			if !strings.Contains(r, "vb-audio virtual cable") {
				return 0
			}
			if strings.Contains(r, "cable input") && !strings.Contains(r, "16ch") {
				return 3
			}
			if strings.Contains(r, "cable in") {
				return 2
			}
			return 1
		},
		func(c string) int {
			if !strings.Contains(c, "vb-audio virtual cable") {
				return 0
			}
			if strings.Contains(c, "cable output") {
				return 3
			}
			return 2
		},
	); ok {
		return info, true
	}

	// Priority 2: VB-Audio Cable A/B/C/D.
	for _, letter := range []string{"a", "b", "c", "d"} {
		tag := "vb-audio cable " + letter
		if info, ok := matchByDriver(renders, captures, "VB-Audio Cable "+strings.ToUpper(letter),
			func(r string) int {
				if strings.Contains(r, tag) && strings.Contains(r, "input") {
					return 2
				}
				return 0
			},
			func(c string) int {
				if strings.Contains(c, tag) && strings.Contains(c, "output") {
					return 2
				}
				return 0
			},
		); ok {
			return info, true
		}
	}

	// Priority 3: Muzychenko Virtual Audio Cable ("Line 1 (Virtual Audio Cable)").
	if info, ok := matchByDriver(renders, captures, "Virtual Audio Cable",
		func(r string) int {
			if strings.Contains(r, "virtual audio cable") && strings.Contains(r, "line 1") {
				return 2
			}
			return 0
		},
		func(c string) int {
			if strings.Contains(c, "virtual audio cable") && strings.Contains(c, "line 1") {
				return 2
			}
			return 0
		},
	); ok {
		return info, true
	}

	return VirtualMicInfo{}, false
}

func matchByDriver(renders, captures []wasapiEndpointDesc, label string, scoreR, scoreC func(string) int) (VirtualMicInfo, bool) {
	var bestR, bestC wasapiEndpointDesc
	bestRS, bestCS := 0, 0
	for _, r := range renders {
		if s := scoreR(strings.ToLower(r.name)); s > bestRS {
			bestRS, bestR = s, r
		}
	}
	for _, c := range captures {
		if s := scoreC(strings.ToLower(c.name)); s > bestCS {
			bestCS, bestC = s, c
		}
	}
	if bestRS == 0 || bestCS == 0 {
		return VirtualMicInfo{}, false
	}
	return VirtualMicInfo{
		Name:        label,
		RenderID:    bestR.id,
		RenderName:  bestR.name,
		CaptureID:   bestC.id,
		CaptureName: bestC.name,
	}, true
}

func getDeviceByID(enumerator *wca.IMMDeviceEnumerator, flow uint32, id string) (*wca.IMMDevice, error) {
	var collection *wca.IMMDeviceCollection
	if err := enumerator.EnumAudioEndpoints(flow, wca.DEVICE_STATE_ACTIVE, &collection); err != nil {
		return nil, err
	}
	defer collection.Release()
	var count uint32
	if err := collection.GetCount(&count); err != nil {
		return nil, err
	}
	for i := range count {
		var dev *wca.IMMDevice
		if err := collection.Item(i, &dev); err != nil || dev == nil {
			continue
		}
		var devID string
		_ = dev.GetId(&devID)
		if strings.EqualFold(devID, id) {
			return dev, nil
		}
		dev.Release()
	}
	return nil, fmt.Errorf("audio endpoint %q not found", id)
}

func defaultEndpointID(enumerator *wca.IMMDeviceEnumerator, flow, role uint32) string {
	var dev *wca.IMMDevice
	if err := enumerator.GetDefaultAudioEndpoint(flow, role, &dev); err != nil || dev == nil {
		return ""
	}
	defer dev.Release()
	var id string
	_ = dev.GetId(&id)
	return id
}

func setDefaultEndpointRoles(deviceID string, roles ...uint32) error {
	if deviceID == "" {
		return nil
	}
	const inprocServer = 1
	var policy *iPolicyConfig
	if err := wca.CoCreateInstance(clsidPolicyConfigClient, 0, inprocServer, iidPolicyConfig, &policy); err != nil {
		return err
	}
	defer policy.Release()
	var lastErr error
	for _, role := range roles {
		if err := policy.setDefaultEndpoint(deviceID, role); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// MicSink decodes incoming Opus RTP packets from the controller and renders
// them into the host's paired virtual microphone cable.
type MicSink struct {
	info       VirtualMicInfo
	cancel     context.CancelFunc
	udp        *net.UDPConn
	target     *net.UDPAddr
	done       chan struct{}
	closeOnce  sync.Once
	onFeedback func()
	render     micRenderProgress

	rtpMu      sync.Mutex
	rtpInit    bool
	fixedSSRC  uint32
	lastInSSRC uint32
	seqOffset  uint16
	tsOffset   uint32
	lastOutSeq uint16
	lastOutTS  uint32
	lastPkt    time.Time
}

// StartMicSink switches the host's default Windows recording endpoint to the
// detected virtual microphone cable, starts an FFmpeg Opus RTP -> PCM decoder,
// and streams PCM into the virtual cable until Close is called or ctx cancels.
// onFeedback is called once if sustained howling is detected; the sink then
// stops rendering until it is closed.
func StartMicSink(parent context.Context, ffmpeg string, onFeedback func()) (*MicSink, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	info, ok, cableDefault, hasSink := probeVirtualMic()
	if !ok {
		return nil, errors.New("未检测到虚拟麦克风驱动（如 VB-Audio Virtual Cable）")
	}
	if cableDefault && hasSink {
		// Re-apply playback routing in case Windows or another app switched
		// default playback back to the virtual cable mid-session.
		EnsurePlaybackOffCable()
		info, ok, cableDefault, hasSink = probeVirtualMic()
	}
	if !ok {
		return nil, errors.New("未检测到虚拟麦克风驱动（如 VB-Audio Virtual Cable）")
	}
	if cableDefault {
		return nil, errors.New(cableDefaultProblem(info, hasSink))
	}

	// Reserve a free loopback UDP port for FFmpeg's SDP/RTP input.
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("allocate mic RTP port: %w", err)
	}
	decPort := probe.LocalAddr().(*net.UDPAddr).Port
	_ = probe.Close()

	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("open mic RTP sender: %w", err)
	}

	ctx, cancel := context.WithCancel(parent)
	sink := &MicSink{
		info:       info,
		cancel:     cancel,
		udp:        sender,
		target:     &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: decPort},
		done:       make(chan struct{}),
		onFeedback: onFeedback,
	}

	started := make(chan error, 1)
	go sink.run(ctx, ffmpeg, decPort, started)
	if err := <-started; err != nil {
		sink.Close()
		return nil, err
	}
	return sink, nil
}

// WriteRTP feeds one raw Opus RTP packet from WebRTC into the virtual mic decoder.
func (m *MicSink) WriteRTP(packet []byte) error {
	if len(packet) < 12 || packet[0]>>6 != 2 {
		return nil
	}
	select {
	case <-m.done:
		return io.ErrClosedPipe
	default:
	}
	buf := make([]byte, len(packet))
	copy(buf, packet)
	// Normalize dynamic Opus payload type to 111 to match the decoder SDP, and
	// bridge sequence/timestamp cleanly if the controller's mic changes SSRC.
	buf[1] = (buf[1] & 0x80) | audioPayloadType
	m.normalizeRTP(buf, time.Now())
	_, err := m.udp.WriteToUDP(buf, m.target)
	return err
}

func (m *MicSink) normalizeRTP(buf []byte, now time.Time) {
	seq := binary.BigEndian.Uint16(buf[2:4])
	ts := binary.BigEndian.Uint32(buf[4:8])
	ssrc := binary.BigEndian.Uint32(buf[8:12])
	m.rtpMu.Lock()
	defer m.rtpMu.Unlock()
	if !m.rtpInit {
		m.rtpInit = true
		m.fixedSSRC = ssrc
		m.lastInSSRC = ssrc
	} else if ssrc != m.lastInSSRC {
		const frameTicks = 960 // Opus 20 ms at 48 kHz.
		elapsedTicks := max(int64(frameTicks), now.Sub(m.lastPkt).Milliseconds()*48)
		m.lastInSSRC = ssrc
		m.seqOffset = m.lastOutSeq + 1 - seq
		m.tsOffset = m.lastOutTS + uint32(elapsedTicks) - ts
	}
	outSeq := seq + m.seqOffset
	outTS := ts + m.tsOffset
	binary.BigEndian.PutUint16(buf[2:4], outSeq)
	binary.BigEndian.PutUint32(buf[4:8], outTS)
	binary.BigEndian.PutUint32(buf[8:12], m.fixedSSRC)
	m.lastOutSeq, m.lastOutTS, m.lastPkt = outSeq, outTS, now
}

// Info returns the virtual audio cable being used.
func (m *MicSink) Info() VirtualMicInfo { return m.info }

// Done closes when the virtual microphone pipeline stops (either via Close or
// an unexpected decoder/WASAPI exit).
func (m *MicSink) Done() <-chan struct{} { return m.done }

// Close stops microphone forwarding and restores the host's previous default mic.
func (m *MicSink) Close() {
	m.stop()
	<-m.done
}

// An internal failure must be able to stop this sink without waiting for
// its own run goroutine. The context belongs to this decoder alone.
func (m *MicSink) stop() {
	m.closeOnce.Do(func() {
		m.cancel()
		_ = m.udp.Close()
	})
}

func (m *MicSink) run(ctx context.Context, ffmpeg string, decPort int, started chan<- error) {
	defer close(m.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := coInitMultithreaded(); err != nil {
		started <- fmt.Errorf("initialize Windows audio COM: %w", err)
		return
	}
	defer ole.CoUninitialize()

	const inprocServer = 1
	var enumerator *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, inprocServer, wca.IID_IMMDeviceEnumerator, &enumerator); err != nil {
		started <- fmt.Errorf("open Windows audio enumerator: %w", err)
		return
	}
	defer enumerator.Release()

	prevConsole := defaultEndpointID(enumerator, wca.ECapture, wca.EConsole)
	prevComm := defaultEndpointID(enumerator, wca.ECapture, wca.ECommunications)

	renderDev, err := getDeviceByID(enumerator, wca.ERender, m.info.RenderID)
	if err != nil {
		started <- err
		return
	}
	defer renderDev.Release()

	var client *wca.IAudioClient
	if err := renderDev.Activate(wca.IID_IAudioClient, inprocServer, nil, &client); err != nil {
		started <- fmt.Errorf("activate virtual mic cable: %w", err)
		return
	}
	defer client.Release()

	var wave *wca.WAVEFORMATEX
	if err := client.GetMixFormat(&wave); err != nil || wave == nil {
		started <- fmt.Errorf("get virtual mic cable format: %w", err)
		return
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(wave))

	pcmFmt, err := audioPCMFormat(wave)
	if err != nil {
		started <- err
		return
	}
	rate := int(wave.NSamplesPerSec)
	channels := int(wave.NChannels)
	frameBytes := int(wave.NBlockAlign)

	const sharedMode = 0
	// 60 ms shared buffer absorbs Wi-Fi jitter while staying responsive for voice.
	if err := client.Initialize(sharedMode, wca.AUDCLNT_STREAMFLAGS_NOPERSIST, 600_000, 0, wave, nil); err != nil {
		started <- fmt.Errorf("initialize virtual mic cable render: %w", err)
		return
	}
	var bufferFrames uint32
	if err := client.GetBufferSize(&bufferFrames); err != nil || bufferFrames == 0 {
		started <- fmt.Errorf("query virtual mic buffer size: %w", err)
		return
	}
	var renderClient *wca.IAudioRenderClient
	if err := client.GetService(wca.IID_IAudioRenderClient, &renderClient); err != nil {
		started <- fmt.Errorf("open virtual mic render client: %w", err)
		return
	}
	defer renderClient.Release()

	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-protocol_whitelist", "pipe,udp,rtp",
		"-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0",
		"-f", "sdp", "-i", "pipe:0",
		"-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels),
		"-f", pcmFmt, "pipe:1",
	}
	cmd := ffmpegCommand(ctx, ffmpeg, args...)
	var diagnostics diagnosticTail
	cmd.Stderr = &diagnostics
	stdin, err := cmd.StdinPipe()
	if err != nil {
		started <- err
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		started <- err
		return
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		started <- fmt.Errorf("start Opus mic decoder: %w", err)
		return
	}
	attachFFmpegProcess(cmd)
	var decoderErr error
	defer func() {
		// A failed render leaves FFmpeg waiting for input or pipe space.
		// Cancel its CommandContext before Wait, including on startup errors.
		m.stop()
		_ = stdout.Close()
		_ = cmd.Wait()
		// Wait also joins the goroutine copying the decoder's stderr.
		if decoderErr != nil {
			slog.Warn("virtual mic decoder stream ended", "err", decoderErr, "stderr", strings.TrimSpace(string(diagnostics)))
		}
	}()

	sdp := fmt.Sprintf("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=linzhuo-mic\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio %d RTP/AVP %d\r\na=rtpmap:%d opus/48000/2\r\n",
		decPort, audioPayloadType, audioPayloadType)
	if _, err := io.WriteString(stdin, sdp); err != nil {
		_ = stdin.Close()
		started <- fmt.Errorf("write mic SDP: %w", err)
		return
	}
	_ = stdin.Close()

	if err := client.Start(); err != nil {
		started <- fmt.Errorf("start virtual mic cable playback: %w", err)
		return
	}
	defer client.Stop()

	// Switch Windows default recording endpoint to the virtual mic while active,
	// and always restore the user's previous recording device on stop.
	switchedDefault := false
	if !strings.EqualFold(prevConsole, m.info.CaptureID) || !strings.EqualFold(prevComm, m.info.CaptureID) {
		if err := setDefaultEndpointRoles(m.info.CaptureID, wca.EConsole, wca.EMultimedia, wca.ECommunications); err == nil {
			switchedDefault = true
			slog.Info("switched Windows default microphone to virtual cable", "mic", m.info.CaptureName, "prev", prevConsole)
		} else {
			slog.Warn("could not auto-switch default Windows microphone", "err", err)
		}
	}
	defer func() {
		if !switchedDefault {
			return
		}
		if prevConsole != "" && !strings.EqualFold(prevConsole, m.info.CaptureID) {
			_ = setDefaultEndpointRoles(prevConsole, wca.EConsole, wca.EMultimedia)
		}
		if prevComm != "" && !strings.EqualFold(prevComm, m.info.CaptureID) {
			_ = setDefaultEndpointRoles(prevComm, wca.ECommunications)
		}
		slog.Info("restored previous Windows default microphone", "prev", prevConsole)
	}()

	started <- nil

	// Stream decoded PCM chunks (~10 ms each) into the WASAPI render buffer.
	chunkFrames := max(rate/100, 1)
	buf := make([]byte, chunkFrames*frameBytes)
	var carry []byte
	// 1.5 s window of ~10 ms reads; trip when 80% of it is loud (>= -8 dBFS RMS).
	detector := newFeedbackDetector(150, 120, -8)
	feedback := false
	for ctx.Err() == nil {
		n, readErr := stdout.Read(buf)
		if n > 0 {
			data := buf[:n]
			if len(carry) > 0 {
				carry = append(carry, data...)
				data = carry
			}
			usable := (len(data) / frameBytes) * frameBytes
			if usable > 0 && !feedback {
				if detector.observe(pcmRMS(data[:usable], pcmFmt)) {
					feedback = true
					slog.Warn("howling detected in remote microphone; muting virtual mic", "mic", m.info.CaptureName)
					if m.onFeedback != nil {
						go m.onFeedback()
					}
				} else if err := m.writeWASAPIFrames(ctx, client, renderClient, bufferFrames, frameBytes, data[:usable]); err != nil {
					if ctx.Err() == nil {
						slog.Warn("virtual mic WASAPI render failed", "err", err)
					}
					break
				}
			}
			rem := len(data) - usable
			if rem > 0 {
				carry = append(carry[:0], data[usable:]...)
			} else {
				carry = carry[:0]
			}
		}
		if readErr != nil {
			if ctx.Err() == nil {
				decoderErr = readErr
			}
			break
		}
	}
}

type micRenderProgress struct {
	mu                  sync.Mutex
	frames              uint64
	last                time.Time
	fullSince, lastFull time.Time
}

// RenderStats reports progress only, without measuring or retaining speech.
func (m *MicSink) RenderStats() (frames uint64, last time.Time) {
	p := &m.render
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.frames, p.last
}

func (p *micRenderProgress) written(frames uint64, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frames += frames
	p.last = now
	p.fullSince, p.lastFull = time.Time{}, time.Time{}
}

// Only count full-buffer observations while there is decoded PCM to write.
// A break in delivery, or one successful write (even silence), resets it.
func (p *micRenderProgress) stalled(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastFull.IsZero() || now.Sub(p.lastFull) > 250*time.Millisecond {
		p.fullSince = now
	}
	p.lastFull = now
	return now.Sub(p.fullSince) >= 1500*time.Millisecond
}

func (m *MicSink) writeWASAPIFrames(ctx context.Context, client *wca.IAudioClient, render *wca.IAudioRenderClient, bufferFrames uint32, frameBytes int, pcm []byte) error {
	offset := 0
	totalFrames := len(pcm) / frameBytes
	stalled := 0
	for offset < totalFrames {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var padding uint32
		if err := client.GetCurrentPadding(&padding); err != nil {
			return err
		}
		avail := int(bufferFrames) - int(padding)
		if avail <= 0 {
			if m.render.stalled(time.Now()) {
				return errors.New("virtual microphone render buffer remained full for 1.5 seconds")
			}
			stalled++
			// Prevent sustained clock drift between controller and host from
			// accumulating multi-second latency in the FFmpeg pipe.
			if stalled > 6 {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(4 * time.Millisecond):
				continue
			}
		}
		stalled = 0
		toWrite := min(avail, totalFrames-offset)
		var dst *byte
		if err := render.GetBuffer(uint32(toWrite), &dst); err != nil {
			return err
		}
		byteCount := toWrite * frameBytes
		chunk := pcm[offset*frameBytes : offset*frameBytes+byteCount]
		copy(unsafe.Slice(dst, byteCount), chunk)
		if err := render.ReleaseBuffer(uint32(toWrite), 0); err != nil {
			return err
		}
		m.render.written(uint64(toWrite), time.Now())
		offset += toWrite
	}
	return nil
}
