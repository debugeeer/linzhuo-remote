package host

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

func TestOfferSupportsH265AndCodecSelection(t *testing.T) {
	makeOffer := func(videoFormats string, attrs ...string) webrtc.SessionDescription {
		lines := []string{
			"v=0",
			"o=- 0 2 IN IP4 127.0.0.1",
			"s=-",
			"t=0 0",
			"m=video 9 UDP/TLS/RTP/SAVPF " + videoFormats,
			"c=IN IP4 0.0.0.0",
		}
		lines = append(lines, attrs...)
		return webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: strings.Join(lines, "\r\n") + "\r\n"}
	}

	h265AndH264 := makeOffer("49 102",
		"a=rtpmap:49 H265/90000",
		"a=fmtp:49 level-id=180;profile-id=1;tier-flag=0;tx-mode=SRST",
		"a=rtpmap:102 H264/90000",
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	)
	h265NoFMTP := makeOffer("116 102",
		"a=rtpmap:116 H265/90000",
		"a=rtpmap:102 H264/90000",
	)
	h265Main10Only := makeOffer("49 102",
		"a=rtpmap:49 H265/90000",
		"a=fmtp:49 level-id=180;profile-id=2;tier-flag=0;tx-mode=SRST",
		"a=rtpmap:102 H264/90000",
	)
	h264Only := makeOffer("102",
		"a=rtpmap:102 H264/90000",
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	)

	if !offerSupportsH265(h265AndH264) {
		t.Fatal("expected Main-profile H265 offer to be supported")
	}
	if !offerSupportsH265(h265NoFMTP) {
		t.Fatal("expected default-fmtp H265 offer to be supported")
	}
	if offerSupportsH265(h265Main10Only) {
		t.Fatal("10-bit profile-id=2 only offer must not match 8-bit Main HEVC")
	}
	if offerSupportsH265(h264Only) {
		t.Fatal("H264-only offer must not match H265")
	}

	// H.265 is selected ONLY when opted in AND offer supports H.265 AND host supports hardware HEVC.
	if got := selectNegotiatedCodec(capture.CodecH265, h265AndH264, true); got != capture.CodecH265 {
		t.Fatalf("all conditions true -> %q, want h265", got)
	}
	if got := selectNegotiatedCodec("", h265AndH264, true); got != capture.CodecH264 {
		t.Fatalf("viewer did not opt in -> %q, want h264", got)
	}
	if got := selectNegotiatedCodec(capture.CodecH265, h265AndH264, false); got != capture.CodecH264 {
		t.Fatalf("host lacks hardware HEVC -> %q, want h264", got)
	}
	if got := selectNegotiatedCodec(capture.CodecH265, h264Only, true); got != capture.CodecH264 {
		t.Fatalf("offer lacks H265 -> %q, want h264", got)
	}
	if got := selectNegotiatedCodec(capture.CodecH265, h265Main10Only, true); got != capture.CodecH264 {
		t.Fatalf("offer has incompatible H265 profile -> %q, want h264", got)
	}
}

func TestNegotiateH265AndSeamlessH264FallbackWithPion(t *testing.T) {
	cases := []struct {
		name           string
		preferHeader   string
		hostHEVC       bool
		hostHighRef    bool
		offerH265      bool
		wantCodec      string
		wantMimeLower  string
		wantCapHEVC    bool
		wantCapHigh120 bool
	}{
		{
			name:           "opt-in H265 with host hardware HEVC negotiates H265",
			preferHeader:   "h265",
			hostHEVC:       true,
			hostHighRef:    true,
			offerH265:      true,
			wantCodec:      "h265",
			wantMimeLower:  "video/h265",
			wantCapHEVC:    true,
			wantCapHigh120: true,
		},
		{
			name:           "opt-in H265 without host hardware HEVC falls back cleanly to H264",
			preferHeader:   "h265",
			hostHEVC:       false,
			hostHighRef:    false,
			offerH265:      true,
			wantCodec:      "h264",
			wantMimeLower:  "video/h264",
			wantCapHEVC:    false,
			wantCapHigh120: false,
		},
		{
			name:           "default opt-out negotiates H264 even when both sides support H265",
			preferHeader:   "",
			hostHEVC:       true,
			hostHighRef:    true,
			offerH265:      true,
			wantCodec:      "h264",
			wantMimeLower:  "video/h264",
			wantCapHEVC:    true,
			wantCapHigh120: true,
		},
		{
			name:           "opt-in H265 with H264-only browser offer falls back cleanly to H264",
			preferHeader:   "h265",
			hostHEVC:       true,
			hostHighRef:    true,
			offerH265:      false,
			wantCodec:      "h264",
			wantMimeLower:  "video/h264",
			wantCapHEVC:    true,
			wantCapHigh120: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			ready := make(chan pairing.Invite, 1)
			stopped := make(chan error, 1)
			capturedCodec := make(chan string, 1)
			device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}

			runCapture := func(cctx context.Context, cfg capture.Config, write func([]byte) error) error {
				select {
				case capturedCodec <- cfg.Codec:
				default:
				}
				if cfg.Codec == capture.CodecH265 {
					pkt := capture.NewH265RTPPacketizer()
					vps := []byte{0x40, 0x01, 0x0c, 0x01, 0xff, 0xff, 0x01, 0x60}
					sps := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03}
					pps := []byte{0x44, 0x01, 0xc1, 0x72, 0xb4, 0x62, 0x40}
					idr := []byte{0x26, 0x01, 0xaf, 0x11, 0x22, 0x33}
					ticker := time.NewTicker(20 * time.Millisecond)
					defer ticker.Stop()
					var ts uint32 = 90000
					for {
						if err := pkt.PacketizeNALUs([][]byte{vps, sps, pps, idr}, ts, write); err != nil {
							return err
						}
						ts += 1800
						select {
						case <-cctx.Done():
							return cctx.Err()
						case <-ticker.C:
						}
					}
				}
				return testVideo(cctx, cfg, write)
			}

			opts := Options{
				Listen:               netip.MustParseAddrPort("127.0.0.1:0"),
				restrictedHost:       true,
				routing:              func() func() { return func() {} },
				hevcAvailable:        func() bool { return tc.hostHEVC },
				highRefreshAvailable: func() bool { return tc.hostHighRef },
			}
			go func() {
				stopped <- serve(ctx, opts, device, runCapture, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
					ready <- invite
				})
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-stopped:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(4 * time.Second):
					t.Error("host did not shut down")
				}
			})

			var invite pairing.Invite
			select {
			case invite = <-ready:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			clientME := &webrtc.MediaEngine{}
			if err := clientME.RegisterDefaultCodecs(); err != nil {
				t.Fatal(err)
			}
			settings := webrtc.SettingEngine{}
			settings.SetIncludeLoopbackCandidate(true)
			settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
			settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
			clientAPI := webrtc.NewAPI(webrtc.WithMediaEngine(clientME), webrtc.WithSettingEngine(settings))
			peer, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()

			tr, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
			if err != nil {
				t.Fatal(err)
			}
			var prefs []webrtc.RTPCodecParameters
			if tc.offerH265 {
				prefs = append(prefs, webrtc.RTPCodecParameters{
					RTPCodecCapability: webrtc.RTPCodecCapability{
						MimeType:    webrtc.MimeTypeH265,
						ClockRate:   90000,
						SDPFmtpLine: "level-id=180;profile-id=1;tier-flag=0;tx-mode=SRST",
					},
					PayloadType: 116,
				})
			}
			prefs = append(prefs, webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:    webrtc.MimeTypeH264,
					ClockRate:   90000,
					SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				},
				PayloadType: 102,
			})
			if err := tr.SetCodecPreferences(prefs); err != nil {
				t.Fatal(err)
			}

			gotTrackMime := make(chan string, 1)
			peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
				if _, _, err := track.ReadRTP(); err == nil {
					select {
					case gotTrackMime <- strings.ToLower(track.Codec().MimeType):
					default:
					}
				}
			})

			control, err := peer.CreateDataChannel("control", nil)
			if err != nil {
				t.Fatal(err)
			}
			capsCh := make(chan map[string]any, 1)
			streamCh := make(chan map[string]any, 1)
			control.OnMessage(func(msg webrtc.DataChannelMessage) {
				var m map[string]any
				if json.Unmarshal(msg.Data, &m) != nil {
					return
				}
				switch m["type"] {
				case "capabilities":
					select {
					case capsCh <- m:
					default:
					}
				case "stream":
					select {
					case streamCh <- m:
					default:
					}
				}
			})

			offer, err := peer.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			gathered := webrtc.GatheringCompletePromise(peer)
			if err := peer.SetLocalDescription(offer); err != nil {
				t.Fatal(err)
			}
			<-gathered

			bodyBytes, err := json.Marshal(signaling.Offer{Preset: "wired", Offer: *peer.LocalDescription()})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Address.String()+"/connect", strings.NewReader(string(bodyBytes)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+invite.Token)
			req.Header.Set("Content-Type", "application/json")
			if tc.preferHeader != "" {
				req.Header.Set(codecHeader, tc.preferHeader)
			}
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig()}}
			defer client.CloseIdleConnections()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var ans signaling.Answer
			if resp.StatusCode != http.StatusOK {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				t.Fatalf("/connect returned %s: %s", resp.Status, raw)
			}
			err = json.NewDecoder(resp.Body).Decode(&ans)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if err := peer.SetRemoteDescription(ans.Answer); err != nil {
				t.Fatal(err)
			}

			select {
			case mime := <-gotTrackMime:
				if mime != tc.wantMimeLower {
					t.Fatalf("remote track mime = %q, want %q", mime, tc.wantMimeLower)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for RTP media track")
			}

			select {
			case codec := <-capturedCodec:
				if codec != tc.wantCodec {
					t.Fatalf("capture config codec = %q, want %q", codec, tc.wantCodec)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for capture start")
			}

			select {
			case caps := <-capsCh:
				if got, _ := caps["activeCodec"].(string); got != tc.wantCodec {
					t.Fatalf("capabilities.activeCodec = %q, want %q", got, tc.wantCodec)
				}
				if got, _ := caps["hevcSupported"].(bool); got != tc.wantCapHEVC {
					t.Fatalf("capabilities.hevcSupported = %v, want %v", got, tc.wantCapHEVC)
				}
				if got, _ := caps["highRefresh120"].(bool); got != tc.wantCapHigh120 {
					t.Fatalf("capabilities.highRefresh120 = %v, want %v", got, tc.wantCapHigh120)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for capabilities message")
			}

			select {
			case st := <-streamCh:
				if got, _ := st["activeCodec"].(string); got != tc.wantCodec {
					t.Fatalf("stream.activeCodec = %q, want %q", got, tc.wantCodec)
				}
				if got, _ := st["highRefresh120"].(bool); got != tc.wantCapHigh120 {
					t.Fatalf("stream.highRefresh120 = %v, want %v", got, tc.wantCapHigh120)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for stream message")
			}
		})
	}
}

func TestSmooth120PresetAndAdaptiveFallback(t *testing.T) {
	if !isValidPreset("smooth120") {
		t.Fatal("smooth120 should be a valid preset")
	}

	hWired := &host{link: netinfo.Wired}
	base, err := hWired.profile("smooth120")
	if err != nil {
		t.Fatalf("smooth120 wired profile failed: %v", err)
	}
	if base.Width != 1920 || base.Height != 1080 || base.FPS != 120 || base.BitrateKbps != 20000 || base.H264Level != 52 {
		t.Fatalf("smooth120 wired = %+v", base)
	}

	hWiFi := &host{link: netinfo.WiFi}
	wifiCfg, err := hWiFi.profile("smooth120")
	if err != nil || wifiCfg.FPS != 120 || wifiCfg.BitrateKbps != 14000 || wifiCfg.H264Level != 52 {
		t.Fatalf("smooth120 wifi = %+v, err=%v", wifiCfg, err)
	}

	// Verify 120 -> 60 -> 30 -> 720p30 adaptive progression and H.264 levels.
	p0 := applyAdaptiveConfig(base, 0, 0)
	if p0.FPS != 120 || p0.H264Level != 52 || p0.Width != 1920 || p0.Height != 1080 {
		t.Fatalf("smooth120 perf 0 = %+v", p0)
	}
	p1 := applyAdaptiveConfig(base, 0, 1)
	if p1.FPS != 60 || p1.H264Level != 42 || p1.Width != 1920 || p1.Height != 1080 {
		t.Fatalf("smooth120 perf 1 = %+v", p1)
	}
	p2 := applyAdaptiveConfig(base, 0, 2)
	if p2.FPS != 30 || p2.H264Level != 40 || p2.Width != 1920 || p2.Height != 1080 || p2.BitrateKbps != 6000 {
		t.Fatalf("smooth120 perf 2 = %+v", p2)
	}
	p3 := applyAdaptiveConfig(base, 0, 3)
	if p3.FPS != 30 || p3.H264Level != 31 || p3.Width != 1280 || p3.Height != 720 {
		t.Fatalf("smooth120 perf 3 = %+v", p3)
	}

	// Sustained packet loss / high RTT gracefully steps smooth120 down 120 -> 60 -> 30 FPS and recovers cleanly.
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(sec float64) time.Time { return start.Add(time.Duration(sec * float64(time.Second))) }
	cfg := applyAdaptiveConfig(base, c.level, c.perfLevel)

	// Step down through congestion windows until perfLevel reaches 1 (60 FPS) then 2 (30 FPS).
	var saw60, saw30 bool
	for sec := 6.0; sec <= 90.0; sec += 2.0 {
		lvl, perf, _, changed := c.observeSample(adaptSample{
			now:        at(sec),
			loss:       0.06,
			winPkts:    800,
			actualKbps: float64(cfg.BitrateKbps) * 0.7,
			capKbps:    cfg.BitrateKbps,
			actualFPS:  float64(cfg.FPS),
			targetFPS:  cfg.FPS,
			rttMs:      85,
			decMs:      4,
			allowPerf:  true,
			maxPerf:    2,
		})
		if changed {
			cfg = applyAdaptiveConfig(base, lvl, perf)
			if cfg.FPS == 60 {
				saw60 = true
			}
			if cfg.FPS == 30 {
				saw30 = true
				break
			}
		}
	}
	if !saw60 || !saw30 {
		t.Fatalf("expected smooth120 to step down 120 -> 60 -> 30 under sustained loss/RTT (saw60=%v saw30=%v final=%+v)", saw60, saw30, cfg)
	}

	// Sustained clean wired link recovers bitrate back to level 0 and FPS back 30 -> 60 -> 120.
	var rec60, rec120 bool
	for sec := 100.0; sec <= 700.0; sec += 2.0 {
		lvl, perf, _, changed := c.observeSample(adaptSample{
			now:        at(sec),
			loss:       0,
			winPkts:    800,
			actualKbps: float64(cfg.BitrateKbps) * 0.6,
			capKbps:    cfg.BitrateKbps,
			actualFPS:  float64(cfg.FPS),
			targetFPS:  cfg.FPS,
			rttMs:      2,
			decMs:      3,
			allowPerf:  true,
			maxPerf:    2,
		})
		if changed {
			cfg = applyAdaptiveConfig(base, lvl, perf)
			if cfg.FPS == 60 {
				rec60 = true
			}
			if cfg.FPS == 120 && lvl == 0 {
				rec120 = true
				break
			}
		}
	}
	if !rec60 || !rec120 {
		t.Fatalf("expected smooth120 to recover 30 -> 60 -> 120 when clean (rec60=%v rec120=%v final=%+v)", rec60, rec120, cfg)
	}
}

func TestChroma444HeaderAndNegotiation(t *testing.T) {
	if got := parsePreferredChromaHeader("444"); got != capture.Chroma444 {
		t.Fatalf("parsePreferredChromaHeader(444) = %q, want 444", got)
	}
	if got := parsePreferredChromaHeader("yuv444p"); got != capture.Chroma444 {
		t.Fatalf("parsePreferredChromaHeader(yuv444p) = %q, want 444", got)
	}
	if got := parsePreferredChromaHeader("420"); got != "" {
		t.Fatalf("parsePreferredChromaHeader(420) = %q, want empty", got)
	}
	if !selectNegotiatedChroma(capture.Chroma444, true) {
		t.Fatal("expected 444 when viewer opted in and host supports hardware 4:4:4")
	}
	if selectNegotiatedChroma(capture.Chroma444, false) {
		t.Fatal("must not enable 444 when host lacks hardware 4:4:4")
	}
	if selectNegotiatedChroma("", true) {
		t.Fatal("must not enable 444 when viewer did not opt in")
	}

	cases := []struct {
		name           string
		chromaHeader   string
		host444        bool
		failRuntime444 bool
		wantCfg444     bool
		wantCapChroma  string
		wantCapSupport bool
		wantFallback   bool
	}{
		{
			name:           "opt-in 444 with hardware support negotiates 444",
			chromaHeader:   "444",
			host444:        true,
			wantCfg444:     true,
			wantCapChroma:  "444",
			wantCapSupport: true,
		},
		{
			name:           "opt-in 444 without hardware support stays 420",
			chromaHeader:   "444",
			host444:        false,
			wantCfg444:     false,
			wantCapChroma:  "420",
			wantCapSupport: false,
		},
		{
			name:           "runtime ErrChroma444Unavailable sends 444->420 codec-fallback",
			chromaHeader:   "444",
			host444:        true,
			failRuntime444: true,
			wantCfg444:     true,
			wantCapChroma:  "444",
			wantCapSupport: true,
			wantFallback:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			ready := make(chan pairing.Invite, 1)
			stopped := make(chan error, 1)
			captured444 := make(chan bool, 1)
			device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}

			runCapture := func(cctx context.Context, cfg capture.Config, write func([]byte) error) error {
				select {
				case captured444 <- cfg.Chroma444:
				default:
				}
				if tc.failRuntime444 && cfg.Chroma444 {
					// Give control DataChannel a moment to open before signaling fallback.
					select {
					case <-time.After(150 * time.Millisecond):
					case <-cctx.Done():
						return cctx.Err()
					}
					return capture.ErrChroma444Unavailable
				}
				return testVideo(cctx, cfg, write)
			}

			opts := Options{
				Listen:             netip.MustParseAddrPort("127.0.0.1:0"),
				restrictedHost:     true,
				routing:            func() func() { return func() {} },
				hevcAvailable:      func() bool { return false },
				chroma444Available: func(string) bool { return tc.host444 },
			}
			go func() {
				stopped <- serve(ctx, opts, device, runCapture, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
					ready <- invite
				})
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-stopped:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(4 * time.Second):
					t.Error("host did not shut down")
				}
			})

			var invite pairing.Invite
			select {
			case invite = <-ready:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			clientME := &webrtc.MediaEngine{}
			if err := clientME.RegisterDefaultCodecs(); err != nil {
				t.Fatal(err)
			}
			settings := webrtc.SettingEngine{}
			settings.SetIncludeLoopbackCandidate(true)
			settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
			settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
			clientAPI := webrtc.NewAPI(webrtc.WithMediaEngine(clientME), webrtc.WithSettingEngine(settings))
			peer, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()

			if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				t.Fatal(err)
			}
			control, err := peer.CreateDataChannel("control", nil)
			if err != nil {
				t.Fatal(err)
			}
			capsCh := make(chan map[string]any, 1)
			fallbackCh := make(chan map[string]any, 1)
			control.OnMessage(func(msg webrtc.DataChannelMessage) {
				var m map[string]any
				if json.Unmarshal(msg.Data, &m) != nil {
					return
				}
				switch m["type"] {
				case "capabilities":
					select {
					case capsCh <- m:
					default:
					}
				case "codec-fallback":
					select {
					case fallbackCh <- m:
					default:
					}
				}
			})

			offer, err := peer.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			gathered := webrtc.GatheringCompletePromise(peer)
			if err := peer.SetLocalDescription(offer); err != nil {
				t.Fatal(err)
			}
			<-gathered

			bodyBytes, err := json.Marshal(signaling.Offer{Preset: "wired", Offer: *peer.LocalDescription()})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Address.String()+"/connect", strings.NewReader(string(bodyBytes)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+invite.Token)
			req.Header.Set("Content-Type", "application/json")
			if tc.chromaHeader != "" {
				req.Header.Set(chromaHeader, tc.chromaHeader)
			}
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig()}}
			defer client.CloseIdleConnections()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var ans signaling.Answer
			if resp.StatusCode != http.StatusOK {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				t.Fatalf("/connect returned %s: %s", resp.Status, raw)
			}
			err = json.NewDecoder(resp.Body).Decode(&ans)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if err := peer.SetRemoteDescription(ans.Answer); err != nil {
				t.Fatal(err)
			}

			select {
			case got444 := <-captured444:
				if got444 != tc.wantCfg444 {
					t.Fatalf("capture config Chroma444 = %v, want %v", got444, tc.wantCfg444)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for capture config")
			}

			select {
			case caps := <-capsCh:
				if got, _ := caps["activeChroma"].(string); got != tc.wantCapChroma {
					t.Fatalf("capabilities.activeChroma = %q, want %q", got, tc.wantCapChroma)
				}
				if got, _ := caps["chroma444Supported"].(bool); got != tc.wantCapSupport {
					t.Fatalf("capabilities.chroma444Supported = %v, want %v", got, tc.wantCapSupport)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for capabilities")
			}

			if tc.wantFallback {
				select {
				case fb := <-fallbackCh:
					if fb["from"] != "444" || fb["to"] != "420" {
						t.Fatalf("unexpected codec-fallback payload: %+v", fb)
					}
				case <-ctx.Done():
					t.Fatal("timed out waiting for 4:4:4 codec-fallback message")
				}
			}
		})
	}
}
