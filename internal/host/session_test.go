package host

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/netinfo"
)

type sasTestInput struct {
	testInput
	err error
}

func (d *sasTestInput) Apply(event input.Event) error {
	_ = d.testInput.Apply(event)
	return d.err
}

func TestSASRequestRequiresLiveServiceSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		service  bool
		canceled bool
		inputErr error
		applied  bool
		ok       bool
	}{
		{name: "user session"},
		{name: "closed service session", service: true, canceled: true},
		{name: "policy refused", service: true, inputErr: errors.New("Windows policy refused SAS"), applied: true},
		{name: "submitted", service: true, applied: true, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			device := &sasTestInput{testInput: testInput{events: make(chan input.Event, 1)}, err: tc.inputErr}
			s := &session{ctx: ctx, host: &host{input: device}}
			got := s.requestSAS(tc.service)
			if got.Type != "sas-result" || got.OK != tc.ok || got.Message == "" {
				t.Fatalf("unexpected SAS result: %+v", got)
			}
			if tc.inputErr != nil && got.Message != tc.inputErr.Error() {
				t.Errorf("lost policy feedback: %q", got.Message)
			}
			if (len(device.events) == 1) != tc.applied {
				t.Fatalf("applied %d events, expected SAS submission: %v", len(device.events), tc.applied)
			}
			if tc.applied && (<-device.events).Type != "sas" {
				t.Fatal("wrong input event submitted")
			}
		})
	}
}

func TestPositionedInputWaitsForReliableControl(t *testing.T) {
	device := &testInput{events: make(chan input.Event, 8)}
	s := &session{host: &host{input: device}, ctx: context.Background()}
	readEvent := func() input.Event {
		t.Helper()
		select {
		case event := <-device.events:
			return event
		default:
			t.Fatal("expected an input event")
			return input.Event{}
		}
	}
	x, y := .3, .8
	s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 3, AfterControl: 2, X: &x, Y: &y}, true)
	select {
	case <-device.events:
		t.Fatal("hover passed the button event it depended on")
	default:
	}
	xButton := .1
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Down: true}, Seq: 2, X: &xButton, Y: &y}, false)
	button, hover := readEvent(), readEvent()
	if button.Type != "button" || button.X != xButton || hover.Type != "move" || hover.X != x {
		t.Fatalf("unexpected button and hover order: %+v / %+v", button, hover)
	}
	s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 1}, true)
	select {
	case <-device.events:
		t.Fatal("stale hover was applied after the button")
	default:
	}
	s.handleInput(positionedEvent{Event: input.Event{Type: "wheel", DeltaY: 1}, Seq: 4, X: &xButton, Y: &y}, false)
	position, wheel := readEvent(), readEvent()
	if position.Type != "move" || position.X != xButton || position.Y != y || wheel.Type != "wheel" || wheel.DeltaY != 1 {
		t.Fatalf("wheel position and scroll did not apply together: %+v / %+v", position, wheel)
	}
}

func TestAudioClockSurvivesAnEncoderRestart(t *testing.T) {
	var clock audioRTPClock
	var source audioSourceClock
	now := time.Now()
	packet := rtp.Packet{Header: rtp.Header{SequenceNumber: 65535, Timestamp: 70000}}
	clock.retime(&source, &packet, now)
	restarted := audioSourceClock{}
	packet.SequenceNumber, packet.Timestamp = 600, 5000
	clock.retime(&restarted, &packet, now.Add(time.Second))
	if packet.SequenceNumber != 0 || packet.Timestamp != 118000 {
		t.Fatalf("stream restarted at sequence %d and timestamp %d", packet.SequenceNumber, packet.Timestamp)
	}
	packet.SequenceNumber, packet.Timestamp = 601, 5960
	clock.retime(&restarted, &packet, now.Add(time.Second+20*time.Millisecond))
	if packet.SequenceNumber != 1 || packet.Timestamp != 118960 {
		t.Fatalf("clock did not preserve the next packet: %+v", packet.Header)
	}
}

func TestBurstPacerPassesSmallFramesAndPacesLargeBursts(t *testing.T) {
	p := newBurstPacer(false)
	defer p.close()
	ctx := context.Background()

	// Small P-frame (<= freeBurst packets) should pass with negligible delay.
	start := time.Now()
	for i := range 10 {
		if err := p.pace(ctx, i == 9); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Millisecond {
		t.Fatalf("small P-frame unexpectedly delayed by %v", elapsed)
	}

	// Large IDR burst (36 packets) should pace across multiple chunks.
	start = time.Now()
	for i := range 36 {
		if err := p.pace(ctx, i == 35); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 2*time.Millisecond {
		t.Fatalf("large IDR burst was not paced (elapsed=%v)", elapsed)
	}
}

func TestWiFiBurstPacingUsesFreshBufferReports(t *testing.T) {
	start := time.Now()
	var report *bufferPacingReport
	for _, step := range []struct {
		seconds, actual, minimum int
		wantSmooth               bool
	}{
		{0, 4, -1, false},
		{3, 148, -1, false},
		{6, 151, -1, true}, // 0.9.2 viewer reports only actual buffering
		{9, 60, -1, true},
		{12, 35, -1, false},
		{15, 180, 6, false}, // extra A/V playout delay with healthy network
		{18, 180, 6, false},
		{21, 180, 90, false},
		{32, 180, 90, false}, // previous report expired
		{35, 180, 95, true},
		{38, -1, -1, false},
	} {
		now := start.Add(time.Duration(step.seconds) * time.Second)
		report = nextBufferPacing(report, now, step.actual, step.minimum)
		if got := report.fresh(now) && report.smooth; got != step.wantSmooth {
			t.Fatalf("at %ds: smoothing=%v, want %v", step.seconds, got, step.wantSmooth)
		}
	}

	p := newBurstPacer(false)
	defer p.close()
	p.configure(false, true)
	// Make waiting observable without depending on timer resolution. A short
	// P-frame completes immediately; a medium frame reaches the first wait.
	p.interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, frameSize := range []int{4, 5} {
		for packet := 1; packet <= frameSize; packet++ {
			err := p.pace(ctx, packet == frameSize)
			if (err != nil) != (packet == 5) {
				t.Fatalf("frame size %d, packet %d: %v", frameSize, packet, err)
			}
		}
	}
	p.configureLink(false, true, true)
	if p.firstWait != 4 || p.chunkSize != 2 || p.interval != 1500*time.Microsecond {
		t.Fatalf("congested Wi-Fi pacer = (%d, %d, %v), want (4, 2, 1.5ms)", p.firstWait, p.chunkSize, p.interval)
	}
	p.configure(true, true)
	if p.firstWait != newBurstPacer(true).firstWait {
		t.Fatal("Wi-Fi feedback changed the wired burst limit")
	}
}

func TestShouldUseSmoothWiFiPacing(t *testing.T) {
	now := time.Now()
	cleanReport := &bufferPacingReport{at: now, ms: 4, smooth: false}
	smoothReport := &bufferPacingReport{at: now, ms: 90, smooth: true}
	staleReport := &bufferPacingReport{at: now.Add(-15 * time.Second), ms: 90, smooth: true}

	if shouldUseSmoothWiFiPacing(2560, 1440, cleanReport, now, false, 4) {
		t.Fatal("healthy 2.5K Wi-Fi should use normal Wi-Fi pacing instead of firstBurst=4")
	}
	if !shouldUseSmoothWiFiPacing(3840, 2160, cleanReport, now, false, 4) {
		t.Fatal("4K Wi-Fi should keep proactive smooth pacing")
	}
	if !shouldUseSmoothWiFiPacing(2560, 1440, cleanReport, now, true, 4) {
		t.Fatal("active NACKs on 2.5K Wi-Fi must engage smooth pacing")
	}
	if !shouldUseSmoothWiFiPacing(2560, 1440, cleanReport, now, false, 85) {
		t.Fatal("high RTT (>=80ms) on 2.5K Wi-Fi must engage smooth pacing")
	}
	if !shouldUseSmoothWiFiPacing(2560, 1440, smoothReport, now, false, 4) {
		t.Fatal("fresh smooth buffer report must engage smooth pacing")
	}
	if shouldUseSmoothWiFiPacing(2560, 1440, staleReport, now, false, 4) {
		t.Fatal("expired buffer report should not keep 2.5K Wi-Fi pinned in smooth pacing")
	}
}

func TestSessionLogsViewerTelemetry(t *testing.T) {
	var buf bytes.Buffer
	s := &session{host: &host{logger: log.New(&buf, "", 0)}, ctx: context.Background()}
	payload := []byte(`{"type":"telemetry","proto":"UDP","res":"1920x1080","fps":60,"rxPkts":1200,"lost":2,"rtx":2,"decoded":120,"kf":2,"rttMs":7,"mbps":4.2}`)
	if !s.handleTelemetry("telemetry", payload) {
		t.Fatal("telemetry message was not handled")
	}
	if !strings.Contains(buf.String(), "[viewer-rx]") || !strings.Contains(buf.String(), "rtx=2") ||
		!strings.Contains(buf.String(), "jbMin=-1ms jbTarget=-1ms audioJb=-1ms") {
		t.Fatalf("expected telemetry log entry, got %q", buf.String())
	}
	buf.Reset()
	s.lastTelemetry.Store(0)
	s.handleTelemetry("telemetry", []byte(`{"jbMs":150,"jbMinMs":0,"jbTargetMs":145,"audioJbMs":32}`))
	if !strings.Contains(buf.String(), "jb=150ms") || !strings.Contains(buf.String(), "jbMin=0ms jbTarget=145ms audioJb=32ms") {
		t.Fatalf("unexpected buffer measurements in %q", buf.String())
	}
}

func TestChooseAutoProfile(t *testing.T) {
	// RTX 2K laptop over Wi-Fi: picks native 2560x1440@60 (triggers zero-copy NVENC).
	got := chooseAutoProfile(netinfo.WiFi, netinfo.Wired, 2560, 1440, "nvidia")
	if got.Width != 2560 || got.Height != 1440 || got.FPS != 60 || got.BitrateKbps != 10000 || got.H264Level != 52 {
		t.Fatalf("nvidia 2K wifi = %+v", got)
	}
	// 4K monitor on gigabit wired LAN: native 4K60.
	got = chooseAutoProfile(netinfo.Wired, netinfo.Wired, 3840, 2160, "nvidia")
	if got.Width != 3840 || got.Height != 2160 || got.FPS != 60 || got.BitrateKbps != 16000 || got.H264Level != 52 {
		t.Fatalf("nvidia 4K wired = %+v", got)
	}
	// 4K monitor when viewer is on Wi-Fi: cap to 1080p60 so Wi-Fi stays smooth.
	got = chooseAutoProfile(netinfo.Wired, netinfo.WiFi, 3840, 2160, "nvidia")
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 60 || got.BitrateKbps != 8000 || got.H264Level != 42 {
		t.Fatalf("nvidia 4K wifi = %+v", got)
	}
	// Software-only GPU over Wi-Fi: lightweight 720p30.
	got = chooseAutoProfile(netinfo.WiFi, netinfo.WiFi, 1920, 1080, "software")
	if got.Width != 1280 || got.Height != 720 || got.FPS != 30 || got.BitrateKbps != 3000 {
		t.Fatalf("software wifi = %+v", got)
	}
	// Apple Silicon Retina over wired gigabit: native 4K60.
	got = chooseAutoProfile(netinfo.Wired, netinfo.Wired, 3456, 2234, "apple")
	if got.Width != 3840 || got.Height != 2160 || got.FPS != 60 || got.BitrateKbps != 16000 || got.H264Level != 52 {
		t.Fatalf("apple Retina wired = %+v", got)
	}
	// Apple Silicon Retina over Wi-Fi: crisp 2.5K60 without 4K Wi-Fi IDR spikes.
	got = chooseAutoProfile(netinfo.WiFi, netinfo.Wired, 3456, 2234, "apple")
	if got.Width != 2560 || got.Height != 1600 || got.FPS != 60 || got.BitrateKbps != 10000 || got.H264Level != 52 {
		t.Fatalf("apple Retina wifi = %+v", got)
	}
	// Apple Silicon MacBook Air 2560x1600 over Wi-Fi: native 2560x1600@60.
	got = chooseAutoProfile(netinfo.WiFi, netinfo.WiFi, 2560, 1600, "apple")
	if got.Width != 2560 || got.Height != 1600 || got.FPS != 60 || got.BitrateKbps != 10000 || got.H264Level != 52 {
		t.Fatalf("apple MBA wifi = %+v", got)
	}
	// 4+ core Skylake+ Intel Mac (e.g. 2016 MBP 15" i7-6700HQ, 3360x2100 Retina): 2.5K60 on both Wi-Fi and wired.
	got = chooseAutoProfile(netinfo.WiFi, netinfo.Wired, 3360, 2100, "macos-mid")
	if got.Width != 2560 || got.Height != 1600 || got.FPS != 60 || got.BitrateKbps != 10000 || got.H264Level != 52 {
		t.Fatalf("macos-mid Retina wifi = %+v", got)
	}
	got = chooseAutoProfile(netinfo.Wired, netinfo.Wired, 3360, 2100, "macos-mid")
	if got.Width != 2560 || got.Height != 1600 || got.FPS != 60 || got.BitrateKbps != 12000 || got.H264Level != 52 {
		t.Fatalf("macos-mid Retina wired = %+v", got)
	}
	// Older / dual-core / <= 7th-gen Intel Mac: stays at smooth 1080p60 (6 Mbps on Wi-Fi).
	got = chooseAutoProfile(netinfo.WiFi, netinfo.Wired, 2560, 1600, "macos-low")
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 60 || got.BitrateKbps != 6000 || got.H264Level != 42 {
		t.Fatalf("macos-low Retina wifi = %+v", got)
	}
	// Mac on a 1080p external display: never upscale.
	got = chooseAutoProfile(netinfo.Wired, netinfo.Wired, 1920, 1080, "apple")
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 60 || got.BitrateKbps != 12000 || got.H264Level != 42 {
		t.Fatalf("apple 1080p wired = %+v", got)
	}
	// Manual 2.5K preset ("qhd") on wired and Wi-Fi.
	if !isValidPreset("qhd") {
		t.Fatal("qhd preset should be valid")
	}
	hWired := &host{link: netinfo.Wired}
	if cfg, err := hWired.profile("qhd"); err != nil || cfg.Width != 2560 || cfg.Height != 1600 || cfg.FPS != 60 || cfg.BitrateKbps != 12000 || cfg.H264Level != 52 {
		t.Fatalf("qhd wired = %+v, err=%v", cfg, err)
	}
	hWiFi := &host{link: netinfo.WiFi}
	if cfg, err := hWiFi.profile("qhd"); err != nil || cfg.Width != 2560 || cfg.Height != 1600 || cfg.FPS != 60 || cfg.BitrateKbps != 10000 || cfg.H264Level != 52 {
		t.Fatalf("qhd wifi = %+v, err=%v", cfg, err)
	}
	// Overlay / routed private network: start safely at 1080p60 4.5Mbps (720p30 for software).
	got = chooseAutoProfile(netinfo.Overlay, netinfo.Unknown, 3840, 2160, "apple")
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 60 || got.BitrateKbps != 4500 || got.H264Level != 42 {
		t.Fatalf("overlay apple = %+v", got)
	}
	got = chooseAutoProfile(netinfo.Routed, netinfo.Wired, 2560, 1600, "software")
	if got.Width != 1280 || got.Height != 720 || got.FPS != 30 || got.BitrateKbps != 2500 || got.H264Level != 31 {
		t.Fatalf("routed software = %+v", got)
	}
	// Log live display/GPU probe on the local host.
	w, h, gpu := capture.PrimaryDisplayInfo()
	t.Logf("PrimaryDisplayInfo: %dx%d gpu=%q", w, h, gpu)
}

func TestInjectPlayoutDelayZeroMatchesPionAndZeroAlloc(t *testing.T) {
	base := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    96,
			Marker:         true,
			SequenceNumber: 42123,
			Timestamp:      987654321,
			SSRC:           0x11223344,
		},
		Payload: bytes.Repeat([]byte{0x65, 0x88, 0x99, 0xaa}, 250),
	}
	raw, err := base.Marshal()
	if err != nil {
		t.Fatal(err)
	}

	// Reference output via Pion's Unmarshal + SetExtension + Marshal.
	var ref rtp.Packet
	if err := ref.Unmarshal(raw); err != nil {
		t.Fatal(err)
	}
	if err := ref.SetExtension(5, playoutDelayZero); err != nil {
		t.Fatal(err)
	}
	want, err := ref.Marshal()
	if err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 0, len(raw)+16)
	got, ok := injectPlayoutDelayZero(buf, raw, 5)
	if !ok {
		t.Fatal("injectPlayoutDelayZero returned ok=false")
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("injected RTP mismatch:\ngot  %x\nwant %x", got[:32], want[:32])
	}

	// Verify steady-state hot path performs 0 heap allocations.
	allocs := testing.AllocsPerRun(1000, func() {
		var ok bool
		buf, ok = injectPlayoutDelayZero(buf, raw, 5)
		if !ok {
			t.Fatal("unexpected fallback")
		}
	})
	if allocs != 0 {
		t.Fatalf("injectPlayoutDelayZero allocated %.2f times/op, want 0", allocs)
	}
}

func TestSelectH264Profile(t *testing.T) {
	makeOffer := func(fmtps ...string) webrtc.SessionDescription {
		var lines []string
		lines = append(lines,
			"v=0",
			"o=- 0 2 IN IP4 127.0.0.1",
			"s=-",
			"t=0 0",
			"m=video 9 UDP/TLS/RTP/SAVPF 102 104 106",
			"c=IN IP4 0.0.0.0",
			"a=rtpmap:102 H264/90000",
			"a=rtpmap:104 H264/90000",
			"a=rtpmap:106 H264/90000",
		)
		for _, f := range fmtps {
			lines = append(lines, "a=fmtp:"+f)
		}
		return webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: strings.Join(lines, "\r\n") + "\r\n"}
	}

	prefix, profile := selectH264Profile(makeOffer(
		"102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		"104 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f",
		"106 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f",
	))
	if prefix != "6400" || profile != "high" {
		t.Fatalf("high offer -> (%q, %q), want (6400, high)", prefix, profile)
	}

	prefix, profile = selectH264Profile(makeOffer(
		"102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		"104 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f",
	))
	if prefix != "4d00" || profile != "main" {
		t.Fatalf("main offer -> (%q, %q), want (4d00, main)", prefix, profile)
	}

	prefix, profile = selectH264Profile(makeOffer(
		"102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	))
	if prefix != "42e0" || profile != "baseline" {
		t.Fatalf("baseline offer -> (%q, %q), want (42e0, baseline)", prefix, profile)
	}
}

func TestHandleVisibilityPauseAndResume(t *testing.T) {
	canceled := false
	s := &session{
		ctx:           context.Background(),
		bgWake:        make(chan struct{}, 1),
		captureCancel: func() { canceled = true },
	}
	if !s.handleVisibility("visibility", []byte(`{"type":"visibility","hidden":true}`)) {
		t.Fatal("visibility hidden=true was not handled")
	}
	if !s.bgPaused || !s.bgCanceled || !canceled {
		t.Fatalf("expected bgPaused=true, bgCanceled=true and capture canceled, got bgPaused=%v bgCanceled=%v canceled=%v", s.bgPaused, s.bgCanceled, canceled)
	}
	if !s.handleVisibility("visibility", []byte(`{"type":"visibility","hidden":false}`)) {
		t.Fatal("visibility hidden=false was not handled")
	}
	if s.bgPaused {
		t.Fatal("expected bgPaused=false after resume")
	}
	// bgCanceled must remain true until the capture loop reclaims captureCancel
	// so a rapid hide+show burst restarts capture instead of exiting on context.Canceled.
	if !s.bgCanceled {
		t.Fatal("expected bgCanceled=true to survive rapid resume before capture exit")
	}
	select {
	case <-s.bgWake:
	default:
		t.Fatal("expected bgWake notification on resume")
	}
}

type fakeAnchorClipboard struct {
	seq           uint64
	pastedTexts   []string
	nativePastes  int
	copyBeforeSeq uint64
	copyText      string
	copyErr       error
}

func (*fakeAnchorClipboard) ClipboardAvailable() bool                        { return true }
func (f *fakeAnchorClipboard) ClipboardSeq() uint64                          { return f.seq }
func (f *fakeAnchorClipboard) ClipboardRead(context.Context) (string, error) { return "", nil }
func (f *fakeAnchorClipboard) ClipboardCopy(context.Context) (string, error) {
	return f.copyText, f.copyErr
}
func (f *fakeAnchorClipboard) ClipboardPaste(_ context.Context, text string) error {
	f.pastedTexts = append(f.pastedTexts, text)
	f.seq++
	return nil
}
func (f *fakeAnchorClipboard) ClipboardSendPaste(context.Context) error {
	f.nativePastes++
	return nil
}

func TestClipboardAnchorProtectsNewerRemoteCopy(t *testing.T) {
	dev := &fakeAnchorClipboard{seq: 100}
	s := &session{ctx: context.Background()}

	// Record snapshot while remote clipboard is at seq=100.
	s.recordClipboardSnapshot("snap-1", dev.ClipboardSeq())

	// Remote clipboard unchanged -> cross-device paste overwrites remote clipboard.
	var res1 clipboardResult
	s.runClipboard(dev, "clipboard-paste", []byte(`{"type":"clipboard-paste","id":"p1","text":"from-controller","anchor":"snap-1"}`), &res1)
	if res1.Error != "" || res1.UsedRemote || len(dev.pastedTexts) != 1 || dev.pastedTexts[0] != "from-controller" || dev.nativePastes != 0 {
		t.Fatalf("unchanged anchor paste = %+v, pasted=%v native=%d", res1, dev.pastedTexts, dev.nativePastes)
	}

	// Snapshot at seq=101, then user clicks a web "Copy" button inside remote browser (seq -> 102).
	s.recordClipboardSnapshot("snap-2", dev.ClipboardSeq())
	dev.seq = 102

	// Now a stale cross-device paste arrives with anchor="snap-2" -> must NOT overwrite remote clipboard!
	var res2 clipboardResult
	s.runClipboard(dev, "clipboard-paste", []byte(`{"type":"clipboard-paste","id":"p2","text":"stale-controller","anchor":"snap-2"}`), &res2)
	if res2.Error != "" || !res2.UsedRemote || len(dev.pastedTexts) != 1 || dev.nativePastes != 1 {
		t.Fatalf("changed anchor paste should use remote clipboard: res=%+v pasted=%v native=%d", res2, dev.pastedTexts, dev.nativePastes)
	}

	// Anchor check for files: changed -> immediately triggers native paste and reports usedRemote.
	var res3 clipboardResult
	s.runClipboard(dev, "clipboard-check-anchor", []byte(`{"type":"clipboard-check-anchor","id":"c1","anchor":"snap-2"}`), &res3)
	if res3.Error != "" || !res3.UsedRemote || res3.AnchorValid || dev.nativePastes != 2 {
		t.Fatalf("changed check-anchor = %+v native=%d", res3, dev.nativePastes)
	}

	// Fresh snapshot at seq=102 -> check-anchor reports AnchorValid without pasting yet.
	s.recordClipboardSnapshot("snap-3", dev.ClipboardSeq())
	var res4 clipboardResult
	s.runClipboard(dev, "clipboard-check-anchor", []byte(`{"type":"clipboard-check-anchor","id":"c2","anchor":"snap-3"}`), &res4)
	if res4.Error != "" || res4.UsedRemote || !res4.AnchorValid || dev.nativePastes != 2 {
		t.Fatalf("valid check-anchor = %+v native=%d", res4, dev.nativePastes)
	}

	// Unchanged copy (e.g. terminal Ctrl+C) reports Unchanged=true with empty Error.
	dev.copyErr = input.ErrClipboardUnchanged
	var res5 clipboardResult
	s.runClipboard(dev, "clipboard-copy", []byte(`{"type":"clipboard-copy","id":"cp1"}`), &res5)
	if res5.Error != "" || !res5.Unchanged {
		t.Fatalf("unchanged copy = %+v", res5)
	}
}
