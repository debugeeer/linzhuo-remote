package host

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/netinfo"
	"lanremote/internal/transfer"
)

type extendedDisplayLease interface {
	Close()
}

type extendedDisplayResult struct {
	lease  extendedDisplayLease
	index  int
	width  int
	height int
	hz     int
}

type attachExtendedFunc func(context.Context, capture.DisplayModeSpec) (extendedDisplayResult, error)

func defaultAttachExtended(ctx context.Context, target capture.DisplayModeSpec) (extendedDisplayResult, error) {
	lease, idx, err := capture.AttachExtendedDisplay(ctx, target)
	if err != nil {
		return extendedDisplayResult{}, err
	}
	if lease == nil {
		return extendedDisplayResult{index: idx}, nil
	}
	return extendedDisplayResult{
		lease:  lease,
		index:  idx,
		width:  lease.Width,
		height: lease.Height,
		hz:     lease.Hz,
	}, nil
}

type session struct {
	host               *host
	id                 string
	ctx                context.Context
	cancel             context.CancelFunc
	done               chan struct{}
	pc                 *webrtc.PeerConnection
	track              *webrtc.TrackLocalStaticRTP
	audioTrack         *webrtc.TrackLocalStaticRTP
	audioMu            sync.Mutex
	audioRun           *sessionAudio
	audioClock         audioRTPClock
	micOpMu            sync.Mutex
	micWantMu          sync.Mutex
	micWant            bool
	micChannel         *webrtc.DataChannel
	micQuickExits      int
	micSinkMu          sync.RWMutex
	micSink            micSink
	micPkts            atomic.Uint64
	routingMu          sync.Mutex
	routingDone        bool
	unroute            func()
	connected          chan struct{}
	control            chan *webrtc.DataChannel
	channelMu          sync.Mutex
	controlSeen        bool
	pointerSeen        bool
	eventMu            sync.Mutex
	recoveryTimer      *time.Timer // protected by eventMu; non-nil suspends input
	curtainPrincipal   string
	curtain            atomic.Pointer[curtainSession]
	composited         atomic.Bool
	endLockMu          sync.Mutex
	lockOnEnd          func() error // protected by endLockMu, armed by the control channel
	controlArmed       atomic.Bool
	uploadMu           sync.Mutex
	mcpFetchMu         sync.Mutex
	shared             fileShare
	clipFiles          clipboardFileStore
	clipImages         clipboardImageStore
	directPace         transfer.ClipboardPacer
	clipMu             sync.Mutex
	clipSnapshots      map[string]uint64
	clipSnapOrder      []string
	clipCopyStop       context.CancelFunc
	clipCopyGeneration uint64
	clipIncoming       *clipboardChunkAssembly
	lastMotion         uint64
	lastControl        uint64
	pendingMove        *positionedEvent
	inputError         bool
	lastUIPINotice     time.Time
	problem            string
	token              string
	source             netip.Addr
	link               netinfo.Link
	rtcpStats          videoRTCPStats
	lastTelemetry      atomic.Int64
	controlDC          atomic.Pointer[webrtc.DataChannel]
	viewerStats        atomic.Pointer[viewerVideoStats]
	viewerBuffer       atomic.Pointer[bufferPacingReport]
	viewerLink         atomic.Value
	viewerW            int
	viewerH            int
	preset             string
	preferCodec        string
	activeCodec        string
	preferChroma       string
	activeChroma444    bool
	h264Profile        string
	qualityMu          sync.Mutex
	qualityReq         string
	displayID          string
	displayReq         string
	displayGuard       *capture.DisplayModeGuard
	displayOps         *displayOps
	powerOps           *powerOps
	powerActionPending atomic.Bool
	bgPaused           bool
	bgCanceled         bool
	bgWake             chan struct{}
	bgStandby          atomic.Bool
	bgFrameGate        *capture.FrameRateUpdates // protected by qualityMu
	wall               wallSessionState          // protected by qualityMu
	keyFrameReq        chan struct{}
	localCursor        bool
	cursorWake         chan struct{}
	captureCancel          context.CancelFunc
	playoutDelayExt        uint8
	rtpBuf                 []byte
	displayMode            string
	restrictedInput        bool
	browserShare           bool
	auditStarted           atomic.Bool
	extendedActive         atomic.Bool
	extendedFallbackMu     sync.RWMutex
	extendedFallbackReason string
	attachExtendedFn       attachExtendedFunc
	onClose                func(string)
}

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

var playoutDelayZero = []byte{0, 0, 0}

type viewerVideoStats struct {
	received uint64
	lost     int64
	at       time.Time
	fps      int
	rttMs    int
	decMs    int
	decoded  uint64
	freezes  uint64
	dropped  uint64
	hidden   bool
}

// hasSignificantViewerDrops filters out isolated 1-3 frame display VSync or
// fullscreen/resize drops so healthy Apple Silicon / 60Hz viewers are not
// falsely downgraded from 1080p60 to 30fps or 720p.
func hasSignificantViewerDrops(prev, cur *viewerVideoStats) bool {
	if prev == nil || cur == nil || prev.hidden || cur.hidden || cur.dropped <= prev.dropped {
		return false
	}
	droppedDelta := cur.dropped - prev.dropped
	if droppedDelta < 4 {
		return false
	}
	if cur.decoded > prev.decoded {
		decodedDelta := cur.decoded - prev.decoded
		return droppedDelta*100 >= (decodedDelta+droppedDelta)*6
	}
	return true
}

type videoRTCPStats struct {
	nack     atomic.Uint64
	pli      atomic.Uint64
	fir      atomic.Uint64
	rrCount  atomic.Uint64
	rrLost   atomic.Uint32
	rrFrac   atomic.Uint32
	rrJitter atomic.Uint32
}

func selectH264Profile(offer webrtc.SessionDescription) (prefix, ffmpegProfile string) {
	parsed, err := offer.Unmarshal()
	if err != nil {
		return "42e0", "baseline"
	}
	for _, m := range parsed.MediaDescriptions {
		if m.MediaName.Media != "video" {
			continue
		}
		h264PTs := make(map[string]bool)
		for _, attr := range m.Attributes {
			if attr.Key != "rtpmap" {
				continue
			}
			pt, rest, ok := strings.Cut(attr.Value, " ")
			if ok && strings.HasPrefix(strings.ToLower(rest), "h264/") {
				h264PTs[pt] = true
			}
		}
		hasHigh, hasMain := false, false
		for _, attr := range m.Attributes {
			if attr.Key != "fmtp" {
				continue
			}
			pt, params, ok := strings.Cut(attr.Value, " ")
			if !ok || !h264PTs[pt] {
				continue
			}
			low := strings.ToLower(params)
			if !strings.Contains(low, "packetization-mode=1") {
				continue
			}
			if strings.Contains(low, "profile-level-id=6400") {
				hasHigh = true
			} else if strings.Contains(low, "profile-level-id=4d00") {
				hasMain = true
			}
		}
		if hasHigh {
			return "6400", "high"
		}
		if hasMain {
			return "4d00", "main"
		}
		return "42e0", "baseline"
	}
	return "42e0", "baseline"
}

func h264CodecLine(profilePrefix string, level int) string {
	if profilePrefix == "" {
		profilePrefix = "42e0"
	}
	return fmt.Sprintf("level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=%s%02x", profilePrefix, level)
}

func (s *session) resolvedCodec() string {
	if s != nil && s.activeCodec == capture.CodecH265 {
		return capture.CodecH265
	}
	return capture.CodecH264
}

func (s *session) resolvedChroma() string {
	if s != nil && s.activeChroma444 {
		return capture.Chroma444
	}
	return capture.Chroma420
}

func (s *session) negotiate(parent context.Context, offer webrtc.SessionDescription, config *capture.Config) (webrtc.SessionDescription, error) {
	chosen := selectNegotiatedCodec(s.preferCodec, offer, s.host.hevcAvailable())
	answer, err := s.negotiateWithCodec(parent, offer, config, chosen)
	if err != nil && chosen == capture.CodecH265 && parent.Err() == nil && s.ctx.Err() == nil {
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[video-sdp] H.265 协商失败，自动回退至 H.264: %v", err)
		}
		if s.pc != nil {
			_ = s.pc.Close()
			s.pc = nil
			s.track = nil
			s.audioTrack = nil
		}
		return s.negotiateWithCodec(parent, offer, config, capture.CodecH264)
	}
	return answer, err
}

func (s *session) negotiateWithCodec(parent context.Context, offer webrtc.SessionDescription, config *capture.Config, targetCodec string) (webrtc.SessionDescription, error) {
	var empty webrtc.SessionDescription
	pc, err := s.host.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return empty, err
	}
	s.pc = pc
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		s.observeConnection(state)
	})
	pc.OnDataChannel(s.handleChannel)
	pc.OnTrack(s.handleRemoteTrack)
	if err := pc.SetRemoteDescription(offer); err != nil {
		return empty, err
	}
	var codec webrtc.RTPCodecCapability
	if targetCodec == capture.CodecH265 {
		s.activeCodec = capture.CodecH265
		s.h264Profile = ""
		if config != nil {
			config.Codec = capture.CodecH265
			config.H264Profile = ""
		}
		codec = h265VideoCodecCapability()
	} else {
		profilePrefix, ffmpegProfile := selectH264Profile(offer)
		s.activeCodec = capture.CodecH264
		s.h264Profile = ffmpegProfile
		if config != nil {
			config.Codec = capture.CodecH264
			config.H264Profile = ffmpegProfile
		}
		level := 0
		if config != nil {
			level = config.H264Level
		}
		codec = webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: h264CodecLine(profilePrefix, level),
		}
	}
	s.activeChroma444 = selectNegotiatedChroma(s.preferChroma, s.host.chroma444Available(s.activeCodec))
	if config != nil {
		config.Chroma444 = s.activeChroma444
	}
	s.track, err = webrtc.NewTrackLocalStaticRTP(codec, "desktop", "lanremote")
	if err != nil {
		return empty, err
	}
	sender, err := pc.AddTrack(s.track)
	if err != nil {
		return empty, err
	}
	go s.monitorVideoRTCP(sender)
	s.negotiateAudio(offer)
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return empty, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return empty, err
	}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-gathered:
		local := *pc.LocalDescription()
		s.playoutDelayExt = videoExtMapID(local, playoutDelayURI)
		s.logNegotiatedVideo(local)
		if s.audioTrack != nil {
			return separateSystemAudioStream(local, s.audioTrack)
		}
		return local, nil
	case <-timer.C:
		return empty, errors.New("ICE gathering timed out")
	case <-parent.Done():
		return empty, parent.Err()
	case <-s.ctx.Done():
		return empty, s.ctx.Err()
	}
}

func (s *session) handleChannel(channel *webrtc.DataChannel) {
	if !s.acceptChannel(channel) {
		_ = channel.Close()
		return
	}
	clipboard, _ := s.host.input.(clipboardDevice)
	_, hasFileClipboard := s.host.input.(fileClipboardDevice)
	_, hasImageClipboard := s.host.input.(imageClipboardDevice)
	_, hasSeqClipboard := s.host.input.(seqClipboardDevice)
	switch channel.Label() {
	case "control":
		channel.OnOpen(func() {
			s.controlArmed.Store(true)
			s.armDisconnectLock(bindDisconnectLock)
			s.prepareAudioRouting()
			micAvailable, micDevice, micProblem := s.host.micInfo()
			clipboardEnabled := clipboard != nil && clipboard.ClipboardAvailable() && !s.restrictedInput && !s.browserShare
			clipboardFilesEnabled := clipboardEnabled && s.host.options.approvals && s.host.allowFiles() && hasFileClipboard
			clipboardImagesEnabled := clipboardEnabled && s.host.options.approvals && s.host.allowFiles() && hasImageClipboard
			filesEnabled := !s.restrictedInput && !s.browserShare && s.host.options.approvals && !s.host.options.restrictedHost && s.host.allowFiles()
			canCurtain := !s.restrictedInput && !s.browserShare && curtainSupported() && s.host.curtainIdentityAllowed()
			capabilities := struct {
				CurtainSupport         bool   `json:"curtainSupport,omitempty"`
				CurtainAllowed         bool   `json:"curtainAllowed,omitempty"`
				Type                   string `json:"type"`
				Clipboard              bool   `json:"clipboard"`
				ClipboardFiles         bool   `json:"clipboardFiles"`
				ClipboardImages        bool   `json:"clipboardImages,omitempty"`
				ClipboardFileBatches   bool   `json:"clipboardFileBatches,omitempty"`
				ClipboardFolders       bool   `json:"clipboardFolders,omitempty"`
				ClipboardDirect        bool   `json:"clipboardDirect,omitempty"`
				ClipboardAnchor        bool   `json:"clipboardAnchor,omitempty"`
				PositionedWheel        bool   `json:"positionedWheel"`
				Files                  bool   `json:"files"`
				FileReceive            bool   `json:"fileReceive"`
				FileInboxEvents        bool   `json:"fileInboxEvents,omitempty"`
				FileStream             bool   `json:"fileStream,omitempty"`
				Audio                  bool   `json:"audio"`
				Mic                    bool   `json:"mic"`
				MicDevice              string `json:"micDevice,omitempty"`
				MicProblem             string `json:"micProblem,omitempty"`
				HostLink               string `json:"hostLink"`
				HostOS                 string `json:"hostOS,omitempty"`
				LiveQuality            bool   `json:"liveQuality"`
				ServiceMode            bool   `json:"serviceMode,omitempty"`
				BackgroundPause        bool   `json:"backgroundPause,omitempty"`
				BackgroundMode         string `json:"backgroundMode,omitempty"`
				LocalCursor            bool   `json:"localCursor,omitempty"`
				MultiDisplay           bool   `json:"multiDisplay,omitempty"`
				ResolutionSwitch       bool   `json:"resolutionSwitch,omitempty"`
				HubTrust               bool   `json:"hubTrust,omitempty"`
				WallMode               bool   `json:"wallMode,omitempty"`
				HEVCSupported          bool   `json:"hevcSupported"`
				ActiveCodec            string `json:"activeCodec"`
				Chroma444Supported     bool   `json:"chroma444Supported"`
				ActiveChroma           string `json:"activeChroma"`
				HighRefresh120         bool   `json:"highRefresh120"`
				ForegroundGuard        bool   `json:"foregroundGuard,omitempty"`
				MCPFiles               bool   `json:"mcpFiles,omitempty"`
				MCPFileStream          bool   `json:"mcpFileStream,omitempty"`
				MCPWindows             bool   `json:"mcpWindows,omitempty"`
				ClipboardWriteOnly     bool   `json:"clipboardWriteOnly,omitempty"`
				SystemActionsSupported bool   `json:"systemActionsSupported"`
				SASSupported           bool   `json:"sasSupported"`
				InputAllowed           bool   `json:"inputAllowed"`
				DisplayMode            string `json:"displayMode,omitempty"`
				ExtendedActive         bool   `json:"extendedActive,omitempty"`
				ExtendedFallbackReason string `json:"extendedFallbackReason,omitempty"`
			}{
				CurtainSupport: canCurtain, CurtainAllowed: canCurtain && s.curtainAllowed(),
				Type: "capabilities", Clipboard: clipboardEnabled, ClipboardAnchor: clipboardEnabled && hasSeqClipboard,
				ClipboardFiles: clipboardFilesEnabled, ClipboardImages: clipboardImagesEnabled,
				ClipboardFileBatches: clipboardFilesEnabled, ClipboardFolders: clipboardFilesEnabled,
				ClipboardDirect: clipboardFilesEnabled && !s.host.options.restrictedHost,
				PositionedWheel: !s.restrictedInput, Files: filesEnabled, FileReceive: filesEnabled,
				FileInboxEvents: filesEnabled, FileStream: filesEnabled,
				Audio: s.audioTrack != nil, Mic: micAvailable && !s.restrictedInput && !s.browserShare, MicDevice: micDevice, MicProblem: micProblem,
				HostLink: string(s.effectiveLink()), HostOS: runtime.GOOS, LiveQuality: true, ServiceMode: capture.IsRunningAsSystem(), BackgroundPause: true,
				BackgroundMode: backgroundMode(runtime.GOOS), LocalCursor: s.localCursor,
				MultiDisplay:           s.multiDisplaySupported() && !s.restrictedInput && !s.extendedActive.Load(),
				ResolutionSwitch:       s.resolutionSwitchSupported() && !s.restrictedInput,
				HubTrust:               !s.restrictedInput && !s.browserShare && !s.host.options.restrictedHost,
				WallMode:               !s.browserShare,
				HEVCSupported:          s.host.hevcAvailable(),
				ActiveCodec:            s.resolvedCodec(),
				Chroma444Supported:     s.host.chroma444Available(s.resolvedCodec()),
				ActiveChroma:           s.resolvedChroma(),
				HighRefresh120:         s.host.highRefreshAvailable(),
				ForegroundGuard:        !s.restrictedInput && !s.browserShare && !s.host.options.restrictedHost,
				MCPFiles:               !s.restrictedInput && !s.browserShare && !s.host.options.restrictedHost && s.host.allowFiles(),
				MCPFileStream:          !s.restrictedInput && !s.browserShare && !s.host.options.restrictedHost && s.host.allowFiles(),
				MCPWindows:             !s.restrictedInput && !s.browserShare && !s.host.options.restrictedHost,
				ClipboardWriteOnly:     clipboardEnabled,
				SystemActionsSupported: !s.restrictedInput && !s.browserShare && s.systemActionsSupported(),
				SASSupported:           !s.restrictedInput && !s.browserShare && s.sasSupported(),
				InputAllowed:           !s.restrictedInput,
				DisplayMode:            s.displayMode,
				ExtendedActive:         s.extendedActive.Load(),
				ExtendedFallbackReason: s.getExtendedFallbackReason(),
			}
			payload, _ := json.Marshal(capabilities)
			_ = channel.SendText(string(payload))
			s.controlDC.Store(channel)
			s.nudgeCursor()
			select {
			case s.control <- channel:
			default:
			}
		})
		channel.OnClose(s.cancel)
	}
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		if !message.IsString || s.ctx.Err() != nil {
			return
		}
		pointer := channel.Label() == "pointer"
		if !pointer {
			var header controlMessage
			if json.Unmarshal(message.Data, &header) != nil {
				return
			}
			if s.restrictedInput || s.browserShare {
				if s.handleAudio(channel, header.Type, len(message.Data)) ||
					s.handleDisplays(channel, header.Type, message.Data) ||
					s.handleQuality(header.Type, message.Data) ||
					s.handleVisibility(header.Type, message.Data) ||
					s.handleTelemetry(header.Type, message.Data) {
					return
				}
				if s.restrictedInput {
					// View-only / display-only sessions ignore all control-mutating and input messages.
					return
				}
				if s.handleBrowserText(clipboard, header.Type, message.Data) {
					return
				}
				// Browser share with input enabled still blocks privileged desktop management actions.
				if strings.HasPrefix(header.Type, "clipboard-") ||
					strings.HasPrefix(header.Type, "curtain-") ||
					strings.HasPrefix(header.Type, "system-") ||
					strings.HasPrefix(header.Type, "hub-") ||
					strings.HasPrefix(header.Type, "mcp-") ||
					strings.HasPrefix(header.Type, "mic-") ||
					header.Type == "foreground-check" ||
					header.Type == "wall-mode" {
					return
				}
			} else if header.Type == "browser-text" ||
				s.handleCurtain(channel, header.Type, len(message.Data)) ||
				(s.curtainPending() && strings.HasPrefix(header.Type, "clipboard-")) ||
				(strings.HasPrefix(header.Type, "clipboard-") && s.pc.ConnectionState() == webrtc.PeerConnectionStateDisconnected) ||
				s.handleClipboard(channel, clipboard, header, message.Data) ||
				s.handleHubTrust(channel, header.Type, message.Data) ||
				s.handleForegroundCheck(channel, header.Type, message.Data) ||
				s.handleMCPFetchFile(channel, header.Type, message.Data) ||
				s.handleMCPListFiles(channel, header.Type, message.Data) ||
				s.handleMCPWindows(channel, header.Type, message.Data) ||
				s.handleSystemAction(channel, header.Type, message.Data) ||
				s.handleAudio(channel, header.Type, len(message.Data)) ||
				s.handleMic(channel, header.Type, len(message.Data)) ||
				s.handleDisplays(channel, header.Type, message.Data) ||
				s.handleQuality(header.Type, message.Data) ||
				s.handleWallMode(header.Type, message.Data) ||
				s.handleVisibility(header.Type, message.Data) ||
				s.handleTelemetry(header.Type, message.Data) {
				return
			}
		}
		if s.restrictedInput {
			return
		}
		if len(message.Data) > 1024 {
			return
		}
		var event positionedEvent
		if err := json.Unmarshal(message.Data, &event); err != nil || (pointer && event.Type != "move") {
			return
		}
		if event.Type == "sas" {
			if s.browserShare {
				return
			}
			result := s.requestSAS(capture.IsRunningAsSystem())
			payload, _ := json.Marshal(result)
			_ = channel.SendText(string(payload))
			return
		}
		s.handleInput(event, pointer)
	})
}

type sasResult struct {
	Type    string `json:"type"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (s *session) requestSAS(serviceMode bool) sasResult {
	result := sasResult{Type: "sas-result"}
	if s.curtain.Load() != nil {
		result.Message = "使用保密屏时不能切换到系统安全桌面"
		return result
	}
	if !serviceMode {
		result.Message = "发送 Ctrl+Alt+Del 需要 Windows 被控端使用无人值守系统服务"
		return result
	}
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if s.recoveryTimer != nil {
		result.Message = "连接中断，正在等待恢复"
		return result
	}
	if s.ctx.Err() != nil {
		result.Message = "连接已结束，请重新连接后再试"
		return result
	}
	if err := s.host.input.Apply(input.Event{Type: "sas"}); err != nil {
		result.Message = err.Error()
		return result
	}
	result.OK = true
	result.Message = "已向 Windows 提交 Ctrl+Alt+Del，请查看远程画面"
	return result
}

type controlMessage struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

const (
	browserTextMaxRunes = 256
	browserTextMaxBytes = 4096
)

// sanitizeBrowserText validates and cleans a tightly scoped mobile/IME text
// payload from an interactive LAN browser share session. Control characters
// other than '\n' and '\t' are stripped, and payloads exceeding 256 UTF-8
// characters are rejected.
func sanitizeBrowserText(raw string) (string, bool) {
	if !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > browserTextMaxRunes {
		return "", false
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	b.Grow(len(normalized))
	for _, r := range normalized {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		return "", false
	}
	return out, true
}

// handleBrowserText handles {"type":"browser-text","text":"..."} strictly for
// interactive browser-share sessions (s.browserShare && !s.restrictedInput).
// It uses write-only ClipboardPaste so the browser can type Unicode/Chinese IME
// text without ever reading host clipboard contents.
func (s *session) handleBrowserText(device clipboardDevice, msgType string, raw []byte) bool {
	if msgType != "browser-text" {
		return false
	}
	if !s.browserShare || s.restrictedInput || len(raw) > browserTextMaxBytes {
		return true
	}
	var req struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &req) != nil {
		return true
	}
	text, ok := sanitizeBrowserText(req.Text)
	if !ok {
		return true
	}
	if device == nil || !device.ClipboardAvailable() {
		return true
	}
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil || s.recoveryTimer != nil || s.curtainPending() {
		return true
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	if err := device.ClipboardPaste(ctx, text); err != nil {
		var selfProt input.SelfProtectedError
		if errors.As(err, &selfProt) {
			s.notifySelfProtectedBlocked(selfProt.App)
		} else if errors.Is(err, input.ErrUIPIBlocked) {
			s.notifyUIPIBlocked()
		} else if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[web-share] 浏览器文本输入失败: %v", err)
		}
	}
	return true
}

func drainRTCP(sender *webrtc.RTPSender) {
	buffer := make([]byte, 1500)
	for {
		if _, _, err := sender.Read(buffer); err != nil {
			return
		}
	}
}

func (s *session) monitorVideoRTCP(sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch p := pkt.(type) {
			case *rtcp.TransportLayerNack:
				s.rtcpStats.nack.Add(1)
			case *rtcp.PictureLossIndication:
				s.rtcpStats.pli.Add(1)
				// Silence stale pre-PLI RTX bursts briefly so the fresh
				// recovery keyframe gets clean Wi-Fi airtime.
				s.host.rtx.suppressFor(600 * time.Millisecond)
				if s.keyFrameReq != nil {
					select {
					case s.keyFrameReq <- struct{}{}:
					default:
					}
				}
			case *rtcp.FullIntraRequest:
				s.rtcpStats.fir.Add(1)
				s.host.rtx.suppressFor(600 * time.Millisecond)
				if s.keyFrameReq != nil {
					select {
					case s.keyFrameReq <- struct{}{}:
					default:
					}
				}
			case *rtcp.ReceiverReport:
				for _, r := range p.Reports {
					s.rtcpStats.rrLost.Store(r.TotalLost)
					s.rtcpStats.rrFrac.Store(uint32(r.FractionLost))
					s.rtcpStats.rrJitter.Store(r.Jitter)
					s.rtcpStats.rrCount.Add(1)
				}
			}
		}
	}
}

func (s *session) logNegotiatedVideo(desc webrtc.SessionDescription) {
	if s.host.logger == nil {
		return
	}
	parsed, err := desc.Unmarshal()
	if err != nil {
		return
	}
	for _, m := range parsed.MediaDescriptions {
		if m.MediaName.Media != "video" {
			continue
		}
		var h264, h265, rtx, fb []string
		for _, attr := range m.Attributes {
			switch attr.Key {
			case "rtpmap":
				low := strings.ToLower(attr.Value)
				if strings.Contains(low, "h264") {
					h264 = append(h264, attr.Value)
				} else if strings.Contains(low, "h265") || strings.Contains(low, "hevc") {
					h265 = append(h265, attr.Value)
				} else if strings.Contains(low, "rtx") {
					rtx = append(rtx, attr.Value)
				}
			case "rtcp-fb":
				if len(fb) < 6 {
					fb = append(fb, attr.Value)
				}
			}
		}
		s.host.logger.Printf("[video-sdp] from=%s codec=%s chroma=%s profile=%s h264=%d h265=%d rtx=%d playoutDelayExt=%d fb=[%s]", s.source, s.resolvedCodec(), s.resolvedChroma(), s.h264Profile, len(h264), len(h265), len(rtx), s.playoutDelayExt, strings.Join(fb, ","))
		return
	}
}

func videoExtMapID(desc webrtc.SessionDescription, uri string) uint8 {
	parsed, err := desc.Unmarshal()
	if err != nil {
		return 0
	}
	for _, m := range parsed.MediaDescriptions {
		if m.MediaName.Media != "video" {
			continue
		}
		for _, attr := range m.Attributes {
			if attr.Key != "extmap" {
				continue
			}
			fields := strings.Fields(attr.Value)
			if len(fields) < 2 || fields[1] != uri {
				continue
			}
			idStr, _, _ := strings.Cut(fields[0], "/")
			var id int
			if _, err := fmt.Sscanf(idStr, "%d", &id); err == nil && id >= 1 && id <= 14 {
				return uint8(id)
			}
		}
	}
	return 0
}

func (s *session) handleTelemetry(msgType string, data []byte) bool {
	if msgType != "telemetry" {
		return false
	}
	if len(data) > 2048 {
		return true
	}
	now := time.Now()
	prev := s.lastTelemetry.Load()
	if now.UnixNano()-prev < int64(time.Second) || !s.lastTelemetry.CompareAndSwap(prev, now.UnixNano()) {
		return true
	}
	var t struct {
		Res        string  `json:"res"`
		FPS        int     `json:"fps"`
		RxPkts     uint64  `json:"rxPkts"`
		Lost       int64   `json:"lost"`
		RTX        uint64  `json:"rtx"`
		Decoded    uint64  `json:"decoded"`
		KF         uint64  `json:"kf"`
		Dropped    uint64  `json:"dropped"`
		Freezes    uint64  `json:"freezes"`
		RTTMs      int     `json:"rttMs"`
		Mbps       float64 `json:"mbps"`
		Nack       uint64  `json:"nack"`
		PLI        uint64  `json:"pli"`
		Dec        string  `json:"dec"`
		RS         int     `json:"rs"`
		Paused     bool    `json:"paused"`
		Hidden     bool    `json:"hidden"`
		Proto      string  `json:"proto"`
		PlayErr    string  `json:"playErr"`
		Link       string  `json:"link"`
		JBMs       int     `json:"jbMs"`
		JBMinMs    int     `json:"jbMinMs"`
		JBTargetMs int     `json:"jbTargetMs"`
		AudioJBMs  int     `json:"audioJbMs"`
		DecMs      int     `json:"decMs"`
	}
	t.JBMs, t.JBMinMs, t.JBTargetMs, t.AudioJBMs = -1, -1, -1, -1
	if json.Unmarshal(data, &t) != nil {
		return true
	}
	viewer := &viewerVideoStats{
		received: t.RxPkts, lost: t.Lost,
		at: now, fps: min(max(t.FPS, 0), 240), rttMs: t.RTTMs, decMs: t.DecMs,
		decoded: t.Decoded, freezes: t.Freezes, dropped: t.Dropped, hidden: t.Hidden || t.Paused,
	}
	previous := s.viewerStats.Swap(viewer)
	s.observeDirectClipboard(previous, viewer, t.JBMs)
	if t.Link != "" && len(t.Link) <= 16 {
		s.viewerLink.Store(t.Link)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		var report *bufferPacingReport
		if !t.Paused && !t.Hidden && t.FPS > 0 && s.usesPacedLink() {
			report = nextBufferPacing(s.viewerBuffer.Load(), now, t.JBMs, t.JBMinMs)
		}
		s.viewerBuffer.Store(report)
	}
	if s.host.logger != nil {
		s.host.logger.Printf(
			"[viewer-rx] link=%s proto=%s res=%s fps=%d rxPkts=%d lost=%d rtx=%d dec=%d kf=%d drop=%d freeze=%d rtt=%dms jb=%dms decMs=%dms mbps=%.1f nack=%d pli=%d impl=%q rs=%d paused=%v hidden=%v err=%q jbMin=%dms jbTarget=%dms audioJb=%dms",
			t.Link, t.Proto, t.Res, t.FPS, t.RxPkts, t.Lost, t.RTX, t.Decoded, t.KF, t.Dropped, t.Freezes,
			t.RTTMs, t.JBMs, t.DecMs, t.Mbps, t.Nack, t.PLI, t.Dec, t.RS, t.Paused, t.Hidden, t.PlayErr,
			t.JBMinMs, t.JBTargetMs, t.AudioJBMs,
		)
	}
	return true
}

func (s *session) viewerLinkName() string {
	if v, ok := s.viewerLink.Load().(string); ok {
		return v
	}
	return ""
}

func (s *session) effectiveLink() netinfo.Link {
	if s.link != "" {
		return s.link
	}
	if s.host != nil {
		return s.host.link
	}
	return netinfo.Unknown
}

func (s *session) usesPacedLink() bool {
	link := s.effectiveLink()
	return link == netinfo.WiFi || link == netinfo.Overlay || link == netinfo.Routed || s.viewerLinkName() == string(netinfo.WiFi)
}

func (s *session) profile(preset string) (capture.Config, error) {
	cfg, err := s.host.profileForLink(preset, s.effectiveLink())
	cfg.HideCursor = s.localCursor
	cfg.Display = s.currentDisplayID()
	cfg.Codec = s.resolvedCodec()
	cfg.Chroma444 = s.activeChroma444
	if s.h264Profile != "" {
		cfg.H264Profile = s.h264Profile
	}
	return cfg, err
}

func isValidPreset(preset string) bool {
	switch preset {
	case "auto", "auto-wifi", "quality", "qhd", "balanced", "wired", "smooth120", "wifi":
		return true
	default:
		return false
	}
}

func (s *session) handleQuality(msgType string, data []byte) bool {
	if msgType != "quality-set" {
		return false
	}
	if len(data) > 512 {
		return true
	}
	var req struct {
		Preset string `json:"preset"`
	}
	if json.Unmarshal(data, &req) != nil || !isValidPreset(req.Preset) {
		return true
	}
	s.qualityMu.Lock()
	s.qualityReq = req.Preset
	cancel := s.captureCancel
	s.qualityMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true
}

const backgroundEncodeFPS = 8

func backgroundMode(platform string) string {
	switch platform {
	case "windows":
		return "quick-pause"
	case "darwin":
		return "native-fps"
	default:
		return ""
	}
}

func (s *session) handleVisibility(msgType string, data []byte) bool {
	if msgType != "visibility" {
		return false
	}
	if len(data) > 512 {
		return true
	}
	var req struct {
		Hidden  bool `json:"hidden"`
		Standby bool `json:"standby"`
	}
	if json.Unmarshal(data, &req) != nil {
		return true
	}
	s.qualityMu.Lock()
	if s.wall.state.active && req.Hidden {
		s.qualityMu.Unlock()
		return true
	}
	// Standby never tears down the video source. On Windows this freezes
	// adaptation only: a fixed-rate FFmpeg restart would stall the next switch.
	s.bgStandby.Store(req.Hidden)
	if req.Hidden && req.Standby {
		if !s.bgPaused {
			s.syncFrameGateLocked()
		}
		s.qualityMu.Unlock()
		return true
	}
	if !req.Hidden {
		s.syncFrameGateLocked()
	}
	if s.bgPaused == req.Hidden {
		s.qualityMu.Unlock()
		return true
	}
	s.bgPaused = req.Hidden
	cancel := s.captureCancel
	if req.Hidden && cancel != nil {
		s.bgCanceled = true
	}
	wake := s.bgWake
	s.qualityMu.Unlock()
	if req.Hidden {
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[video] 主控端会话已切入后台，暂停画面采集以释放 GPU/CPU 与局域网带宽")
		}
		if cancel != nil {
			cancel()
		}
	} else {
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[video] 主控端会话已切回前台，立即恢复画面采集")
		}
		if wake != nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	return true
}

func (s *session) notifyStream(cfg capture.Config, maxKbps int, preset string, autoMode bool, bitrateLevel, perfLevel int, reason string) {
	channel := s.controlDC.Load()
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type               string `json:"type"`
		Preset             string `json:"preset,omitempty"`
		AutoMode           bool   `json:"autoMode"`
		Width              int    `json:"width,omitempty"`
		Height             int    `json:"height,omitempty"`
		FPS                int    `json:"fps,omitempty"`
		Kbps               int    `json:"kbps"`
		MaxKbps            int    `json:"maxKbps"`
		BitrateLevel       int    `json:"bitrateLevel"`
		PerfLevel          int    `json:"perfLevel"`
		HostLink           string `json:"hostLink"`
		ActiveCodec        string `json:"activeCodec,omitempty"`
		HEVCSupported      bool   `json:"hevcSupported"`
		Chroma444Supported bool   `json:"chroma444Supported"`
		ActiveChroma       string `json:"activeChroma,omitempty"`
		HighRefresh120     bool   `json:"highRefresh120"`
		Reason             string `json:"reason,omitempty"`
	}{"stream", preset, autoMode, cfg.Width, cfg.Height, cfg.FPS, cfg.BitrateKbps, maxKbps, bitrateLevel, perfLevel, string(s.effectiveLink()), s.resolvedCodec(), s.host.hevcAvailable(), s.host.chroma444Available(s.resolvedCodec()), s.resolvedChroma(), s.host.highRefreshAvailable(), reason})
	_ = channel.SendText(string(payload))
}

func (s *session) sendNetHint(hint string) {
	if hint == "" {
		return
	}
	channel := s.controlDC.Load()
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}{"net-hint", hint})
	_ = channel.SendText(string(payload))
}

func (s *session) acceptChannel(channel *webrtc.DataChannel) bool {
	s.channelMu.Lock()
	defer s.channelMu.Unlock()
	switch channel.Label() {
	case "control":
		if s.controlSeen || !channel.Ordered() || channel.MaxPacketLifeTime() != nil || channel.MaxRetransmits() != nil {
			return false
		}
		s.controlSeen = true
	case "pointer":
		if s.pointerSeen {
			return false
		}
		s.pointerSeen = true
	default:
		return false
	}
	return true
}

type positionedEvent struct {
	input.Event
	Seq          uint64   `json:"seq"`
	AfterControl uint64   `json:"afterControl"`
	X            *float64 `json:"x"`
	Y            *float64 `json:"y"`
}

func (s *session) handleInput(event positionedEvent, pointer bool) {
	if s.restrictedInput {
		return
	}
	if pointer {
		// Hover is transient. Discard packets while a clipboard operation or a
		// positioned control is applying, so delayed cursor moves cannot queue.
		if !s.eventMu.TryLock() {
			return
		}
	} else {
		s.eventMu.Lock()
	}
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil || s.recoveryTimer != nil || s.curtainPending() {
		return
	}
	if event.X != nil {
		event.Event.X = *event.X
	}
	if event.Y != nil {
		event.Event.Y = *event.Y
	}
	if pointer && event.AfterControl > s.lastControl {
		if event.Seq > s.lastMotion && (s.pendingMove == nil || event.Seq > s.pendingMove.Seq) {
			s.pendingMove = &event
		}
		return
	}
	s.applyPositioned(event)
	if pointer {
		return
	}
	switch event.Type {
	case "move", "button", "wheel":
		if event.Seq > s.lastControl {
			s.lastControl = event.Seq
		}
	case "release":
		s.pendingMove = nil
	}
	if pending := s.pendingMove; pending != nil && pending.AfterControl <= s.lastControl {
		s.pendingMove = nil
		s.applyPositioned(*pending)
	}
}

func (s *session) applyPositioned(event positionedEvent) {
	if event.Type == "move" && event.Seq != 0 && event.Seq <= s.lastMotion {
		return
	}
	if (event.Type == "move" || event.Type == "button" || event.Type == "wheel") && event.Seq > s.lastMotion {
		s.lastMotion = event.Seq
	}
	var err error
	if event.Type == "wheel" && event.X != nil && event.Y != nil {
		err = s.host.input.Apply(input.Event{Type: "move", X: event.Event.X, Y: event.Event.Y})
	}
	if err == nil {
		err = s.host.input.Apply(event.Event)
	}
	if err == nil && (event.Type == "move" || event.Type == "button" || event.Type == "wheel") {
		s.nudgeCursor()
	}
	if err != nil {
		var selfProt input.SelfProtectedError
		if errors.As(err, &selfProt) {
			s.notifySelfProtectedBlocked(selfProt.App)
			return
		}
		if errors.Is(err, input.ErrUIPIBlocked) {
			s.notifyUIPIBlocked()
			return
		}
		if !s.inputError {
			if s.host != nil && s.host.logger != nil {
				s.host.logger.Printf("键鼠输入失败: %v", err)
			}
			s.inputError = true
		}
	}
}

const uipiBlockedHint = "该弹窗或窗口具有管理员权限，Windows 拦截了普通模式的远控操作。请在被控电脑「设置 → Windows 系统级远控与无人值守」开启系统级远控服务（开启后即可控制所有管理员窗口与弹窗）。"

func selfProtectedBlockedHint(app string) string {
	if app == "" {
		app = "该安全软件"
	}
	return fmt.Sprintf("当前点击的是「%s」受内核自保护的窗口或菜单，安全软件会主动拦截所有远控模拟点击。如需操作或退出它，请先在该软件设置中关闭「自保护」，或直接在被控电脑本机操作。", app)
}

func (s *session) notifyUIPIBlocked() {
	s.pushInputBlockNotice(uipiBlockedHint, "[input] 远控操作命中高权限窗口被 Windows UIPI 拦截，已提示主控端开启系统服务")
}

func (s *session) notifySelfProtectedBlocked(app string) {
	s.pushInputBlockNotice(
		selfProtectedBlockedHint(app),
		fmt.Sprintf("[input] 远控操作命中安全软件自保护窗口 (%s)，已提示主控端", app),
	)
}

func (s *session) pushInputBlockNotice(hint, logLine string) {
	now := time.Now()
	if !s.lastUIPINotice.IsZero() && now.Sub(s.lastUIPINotice) < 8*time.Second {
		return
	}
	s.lastUIPINotice = now
	if s.host != nil && s.host.logger != nil && logLine != "" {
		s.host.logger.Printf("%s", logLine)
	}
	channel := s.controlDC.Load()
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}{"uipi-blocked", hint})
	_ = channel.SendText(string(payload))
}

// The host starts waiting before the HTTP answer reaches the viewer, which
// then allows 25 seconds for ICE and DTLS to establish the media transport.
const initialConnectionTimeout = 30 * time.Second

func (s *session) run(config capture.Config) {
	defer s.close()
	defer s.restoreDisplays()
	timer := time.NewTimer(initialConnectionTimeout)
	select {
	case <-s.connected:
		timer.Stop()
	case <-s.ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
		s.problem = "等待 WebRTC 连接超时。请确认两台设备的局域网可互通，并检查被控端配对端口的 UDP 入站规则。"
		s.host.logger.Print(s.problem)
		return
	}
	if s.ctx.Err() != nil {
		return
	}
	if s.host.keepAwake != nil {
		if releaseAwake := s.host.keepAwake(); releaseAwake != nil {
			defer releaseAwake()
		}
	}
	if s.host.options.onSession != nil {
		s.host.options.onSession(true, "")
	}
	if s.host != nil {
		s.auditStarted.Store(true)
		kind := "screen"
		detail := "远程桌面控制"
		if s.browserShare {
			kind = "web-share"
			if s.displayMode == WebShareModeExtend {
				detail = "无线扩展副屏"
			} else if s.restrictedInput {
				detail = "浏览器仅观看"
			} else {
				detail = "浏览器直连控制"
			}
		} else if s.restrictedInput {
			detail = "仅观看模式"
		}
		peer := ""
		if s.source.IsValid() {
			peer = s.source.String()
		}
		s.host.recordSecurityAudit(SecurityAuditEntry{
			Kind:    kind,
			Peer:    peer,
			Action:  "session_start",
			Outcome: "ok",
			Detail:  detail,
		})
	}
	config.HideCursor = s.localCursor
	if s.localCursor {
		go s.watchCursor()
	}

	// If LinzhuoService is running on an idle Console Winlogon session while the
	// user's real desktop is trapped in an active or disconnected RDP session,
	// automatically reconnect that session back to Console (`tscon <id> /dest:console`).
	// Session 0's supervisor immediately migrates the agent into the live Console
	// session and the viewer auto-reconnects to full GPU/VDD 60fps output.
	if s.host.options.FFmpeg != "" && capture.IsRunningAsSystem() {
		if rdpSID, rdpUser, rdpState := capture.FindRDPSessionToReclaim(); rdpSID > 0 {
			if s.host.logger != nil {
				s.host.logger.Printf("[session] 检测到控制台处于未登录 Winlogon，用户 %q 位于会话 %d (%s)，正在自动切回本机控制台并点亮画面…", rdpUser, rdpSID, rdpState)
			}
			s.notifySessionReconnecting("正在将远程桌面（RDP）会话切回本机控制台并点亮画面，即将自动重连…")
			if rErr := capture.ReclaimSessionToConsole(rdpSID); rErr == nil {
				if s.host.logger != nil {
					s.host.logger.Printf("[session] 已成功将会话 %d (%s) 切回本机控制台，等待代理迁移与自动重连", rdpSID, rdpUser)
				}
				// Wait briefly for Session 0 to detect Console change and stop this
				// old Session-1 agent cleanly so the viewer reconnects to Session rdpSID.
				select {
				case <-s.ctx.Done():
				case <-time.After(3 * time.Second):
				}
				return
			} else if s.host.logger != nil {
				s.host.logger.Printf("[session] 自动切回本机控制台失败（继续尝试采集当前桌面）: %v", rErr)
			}
		}
	}

	currentPreset := s.preset
	if currentPreset == "" {
		currentPreset = "auto"
	}
	autoMode := isAutoPreset(currentPreset)

	// On extended display sessions, attach an additional virtual monitor matching
	// the connecting viewer's resolution and lock capture strictly to that display.
	// On headless hosts without a physical display (Parsec VDD on Windows,
	// driverless CGVirtualDisplay on macOS 12+), automatically attach a virtual
	// display at the optimal resolution matching the controller's screen, then
	// cleanly detach it when this session ends.
	var virtualTarget capture.DisplayModeSpec
	vddAttached := false
	vddManaged := false
	if s.displayMode == "extend" && (s.host.options.FFmpeg != "" || s.attachExtendedFn != nil) {
		_, _, gpu := capture.PrimaryDisplayInfo()
		viewerLink := netinfo.Unknown
		if currentPreset == "auto-wifi" {
			viewerLink = netinfo.WiFi
		}
		virtualTarget = capture.NormalizeExtendedDisplayTarget(capture.DisplayModeSpec{
			Width:  s.viewerW,
			Height: s.viewerH,
			Hz:     60,
		})
		attachFn := s.attachExtendedFn
		if attachFn == nil {
			attachFn = defaultAttachExtended
		}
		extRes, extErr := attachFn(s.ctx, virtualTarget)
		if s.ctx.Err() != nil {
			if extRes.lease != nil {
				extRes.lease.Close()
			}
			return
		}
		if extErr != nil {
			if s.host.logger != nil {
				s.host.logger.Printf("[vdd-extend] 无线扩展副屏挂载失败，已自动回退镜像模式: %v", extErr)
			}
			s.setExtendedFallbackReason(extErr.Error())
			s.notifyDisplayMode(s.currentDisplayID(), 0, 0)
		} else if extRes.lease != nil {
			defer extRes.lease.Close()
			vddAttached = true
			if extRes.index >= 0 {
				extID := strconv.Itoa(extRes.index)
				s.qualityMu.Lock()
				s.displayID = extID
				s.qualityMu.Unlock()
				s.extendedActive.Store(true)
				if s.host.logger != nil {
					s.host.logger.Printf("[vdd-extend] 会话已启用无线扩展副屏 display=%s (%dx%d@%dHz)",
						extID, extRes.width, extRes.height, extRes.hz)
				}
				if autoMode && extRes.width > 0 && extRes.height > 0 {
					refreshed := chooseAutoProfile(s.effectiveLink(), viewerLink, extRes.width, extRes.height, gpu)
					refreshed.FFmpeg = s.host.options.FFmpeg
					refreshed.Encoder = s.host.options.Encoder
					refreshed.Codec = s.resolvedCodec()
					refreshed.H264Profile = s.h264Profile
					refreshed.HideCursor = s.localCursor
					config = refreshed
				}
				s.sendDisplays(nil)
				s.notifyDisplayMode(extID, extRes.width, extRes.height)
			} else {
				s.setExtendedFallbackReason("虚拟显示器已挂载，但未能定位独立副屏编号，当前以主屏镜像显示")
				s.notifyDisplayMode(s.currentDisplayID(), extRes.width, extRes.height)
			}
		}
	}
	if !vddAttached && s.host.options.FFmpeg != "" {
		_, _, gpu := capture.PrimaryDisplayInfo()
		viewerLink := ""
		if currentPreset == "auto-wifi" {
			viewerLink = "wifi"
		}
		virtualTarget = capture.ChooseVirtualDisplayTarget(s.viewerW, s.viewerH, string(s.effectiveLink()), viewerLink, gpu)
		lease, endSession, managed := capture.BeginHeadlessSession(s.ctx, virtualTarget)
		vddManaged = managed
		defer endSession()
		if s.ctx.Err() != nil {
			lease.Close()
			return
		}
		if !managed && (capture.NeedsVirtualDisplay() || capture.HasOnlyParsecVirtualDisplay()) {
			if installed, _ := capture.VDDStatus(); installed {
				var vErr error
				lease, vErr = capture.EnsureVirtualDisplay(s.ctx, virtualTarget)
				if vErr != nil && s.host.logger != nil {
					s.host.logger.Printf("[vdd] 自动挂载/保活虚拟显示器失败: %v", vErr)
				}
			}
		}
		if lease != nil {
			defer lease.Close()
			vddAttached = true
			if s.host.logger != nil && lease.Width > 0 && lease.Height > 0 {
				s.host.logger.Printf("[vdd] 会话已启用虚拟显示器 %dx%d@%dHz", lease.Width, lease.Height, lease.Hz)
			}
			if autoMode {
				if refreshed, pErr := s.profile(currentPreset); pErr == nil {
					refreshed.H264Profile = s.h264Profile
					config = refreshed
				}
			}
			s.sendDisplays(nil)
		}
	}

	baseConfig := config
	baseConfig.Display = s.currentDisplayID()
	baseConfig.VirtualTarget = virtualTarget
	baseConfig.VDDAttached = vddAttached
	baseConfig.VDDManaged = vddManaged
	s.applyInputDisplayBounds(baseConfig.Display)
	// Start at the full preset. The controller steps down on network loss or
	// sustained host/viewer overload. Some changes require a capture restart.
	controller := newBitrateController(0, time.Now())
	config = applyAdaptiveConfig(baseConfig, controller.level, controller.perfLevel)
	var lastNetHintAt time.Time
	if runtime.GOOS == "darwin" {
		go func() {
			if d := netinfo.ProbeNetworkDiagnostics(s.ctx); d != nil && d.Summary != "" {
				if d.Hint != "" {
					s.host.logger.Printf("[net-diag] %s | 建议: %s", d.Summary, d.Hint)
				} else {
					s.host.logger.Printf("[net-diag] %s", d.Summary)
				}
			}
		}()
	}
	s.host.logger.Printf("远控已连接，来源 %s，本机网络 %s，编码 %s(%s)，画质档位 %s（%d×%d %d fps），码率 %d/%d kbps",
		s.source, s.effectiveLink(), strings.ToUpper(s.resolvedCodec()), s.resolvedChroma(), currentPreset, config.Width, config.Height, config.FPS, config.BitrateKbps, baseConfig.BitrateKbps)
	s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, "")
	pacer := newBurstPacer(s.effectiveLink() == netinfo.Wired)
	defer pacer.close()
	s.host.rtx.reset()
	var congestedUntil time.Time
	var rewriter rtpRewriter
	lastLog := time.Now()
	var winPkts, winBytes, winFrames, winGaps uint64
	var prevNack, prevPLI, prevFIR, prevRR uint64
	var prevViewer *viewerVideoStats
	var announced bool
	var haveSeq bool
	var lastSeq uint16
	var restartAdaptReason string
	var err error
	for {
		captureCtx, cancelCapture := context.WithCancel(s.ctx)
		var liveEncoder atomic.Pointer[string]
		captureCtx = capture.WithSurfaceReport(captureCtx, s.observeSurface)
		captureCtx = capture.WithEncoderReport(captureCtx, func(name string) { liveEncoder.Store(&name) })
		s.qualityMu.Lock()
		if s.bgPaused {
			s.qualityMu.Unlock()
			cancelCapture()
			select {
			case <-s.ctx.Done():
			case <-s.bgWake:
			}
			if s.ctx.Err() != nil {
				break
			}
			resumeNow := time.Now()
			lastLog = resumeNow
			winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
			prevNack = s.rtcpStats.nack.Load()
			prevPLI = s.rtcpStats.pli.Load()
			prevFIR = s.rtcpStats.fir.Load()
			prevRR = s.rtcpStats.rrCount.Load()
			prevViewer = nil
			// Clear stale pre-pause network metrics while keeping the adapted
			// bitrate/perf tier so resuming a tab does not re-trigger Wi-Fi
			// congestion with a full-bitrate burst.
			s.viewerStats.Store(nil)
			s.viewerBuffer.Store(nil)
			s.host.rtx.reset()
			congestedUntil = time.Time{}
			controller.resetOnResume(resumeNow)
			config = applyAdaptiveConfig(baseConfig, controller.level, controller.perfLevel)
			s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, "")
			continue
		}
		pendingEarly := s.qualityReq
		pendingDisplayEarly := s.displayReq
		if pendingEarly != "" {
			s.qualityReq = ""
		}
		if pendingDisplayEarly != "" {
			s.displayReq = ""
		}
		if pendingEarly == "" && pendingDisplayEarly == "" {
			s.captureCancel = cancelCapture
			s.bgCanceled = false
		}
		s.qualityMu.Unlock()
		if pendingEarly != "" || pendingDisplayEarly != "" {
			cancelCapture()
			nextPreset := currentPreset
			if pendingEarly != "" {
				nextPreset = pendingEarly
			}
			if nextBase, pErr := s.profile(nextPreset); pErr == nil {
				nextBase.H264Profile = s.h264Profile
				nextBase.Display = s.currentDisplayID()
				nextBase.VirtualTarget = virtualTarget
				nextBase.VDDAttached = vddAttached
				nextBase.VDDManaged = vddManaged
				currentPreset = nextPreset
				autoMode = isAutoPreset(currentPreset)
				baseConfig = nextBase
				s.host.rtx.reset()
				congestedUntil = time.Time{}
				controller = newBitrateController(0, time.Now())
				config = applyAdaptiveConfig(baseConfig, 0, 0)
				restartAdaptReason = ""
				reason := "切换显示器或分辨率"
				if pendingEarly != "" {
					reason = "手动切换画质"
					s.host.logger.Printf("[quality] 实时切换画质 preset=%s -> %d×%d@%dfps %dkbps",
						currentPreset, config.Width, config.Height, config.FPS, config.BitrateKbps)
				}
				s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, 0, 0, reason)
			}
			continue
		}
		if restartAdaptReason != "" {
			s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, restartAdaptReason)
			restartAdaptReason = ""
		}

		var nextAdaptCfg *capture.Config
		var adaptReason string
		var bitrateApplied <-chan struct{}
		attemptConfig := config
		attemptConfig.KeyFrameRequests = s.keyFrameReq
		s.qualityMu.Lock()
		if runtime.GOOS == "darwin" {
			attemptConfig.BitrateUpdates = capture.NewBitrateUpdates()
			attemptConfig.FrameRateUpdates = capture.NewFrameRateUpdates(baseConfig.FPS)
			s.bgFrameGate = attemptConfig.FrameRateUpdates
		}
		attemptConfig = s.prepareWallCaptureLocked(attemptConfig, config)
		s.qualityMu.Unlock()
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			now := time.Now()
			wired := s.effectiveLink() == netinfo.Wired && !s.usesPacedLink()
			smooth := shouldUseSmoothWiFiPacing(config.Width, config.Height, s.viewerBuffer.Load(), now, false, -1)
			congested := !wired && now.Before(congestedUntil)
			pacer.configureLink(wired, smooth, congested)
		}
		standbySample := false
		adapt := func(sample adaptSample) {
			if nextAdaptCfg != nil {
				return
			}
			// Deliberately reduced FPS is not overload. Time spent hidden
			// also must not count toward a clean-window bitrate upgrade.
			if s.bgStandby.Load() || s.wallActive() {
				standbySample = true
				return
			}
			if standbySample {
				standbySample = false
				controller.resetOnResume(sample.now)
				return
			}
			prevLevel := controller.level
			level, perf, reason, changed := controller.observeSample(sample)
			if !changed {
				return
			}
			if level > prevLevel && s.effectiveLink() != netinfo.Wired &&
				(lastNetHintAt.IsZero() || sample.now.Sub(lastNetHintAt) >= 5*time.Minute) {
				lastNetHintAt = sample.now
				go func() {
					d := netinfo.ProbeNetworkDiagnostics(s.ctx)
					if d == nil {
						return
					}
					if d.Summary != "" {
						s.host.logger.Printf("[net-diag] 拥塞体检: %s", d.Summary)
					}
					if d.Hint != "" {
						s.sendNetHint(d.Hint)
					}
				}()
			}
			candidate := applyAdaptiveConfig(baseConfig, level, perf)
			if candidate == config {
				return
			}
			nextAdaptCfg = &candidate
			adaptReason = reason
			s.host.logger.Printf("[adapt] 画质调整 %d×%d@%dfps %dkbps → %d×%d@%dfps %dkbps（%s）",
				config.Width, config.Height, config.FPS, config.BitrateKbps,
				candidate.Width, candidate.Height, candidate.FPS, candidate.BitrateKbps, reason)
			if isFrameRateOnlyChange(config, candidate) && attemptConfig.FrameRateUpdates.TrySet(candidate.FPS) {
				config, nextAdaptCfg = candidate, nil
				s.host.logger.Printf("[adapt] 已在线调整帧率至 %d fps", config.FPS)
				s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, level, perf, reason)
				return
			}
			updates := attemptConfig.BitrateUpdates
			if updates.Available() && isBitrateOnlyChange(config, candidate) {
				bitrateApplied = updateCaptureBitrate(captureCtx, updates.Set, candidate.BitrateKbps, func(err error) {
					s.host.logger.Printf("[adapt] 在线码率调整失败，重启画面采集: %v", err)
					cancelCapture()
				})
				return
			}
			cancelCapture()
		}
		err = s.host.capture(captureCtx, attemptConfig, func(packet []byte) error {
			if bitrateApplied != nil {
				select {
				case <-bitrateApplied:
					if err := captureCtx.Err(); err != nil {
						return err
					}
					config = *nextAdaptCfg
					nextAdaptCfg, bitrateApplied = nil, nil
					s.host.logger.Printf("[adapt] 已在线调整码率至 %d kbps", config.BitrateKbps)
					s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, adaptReason)
				default:
				}
			}
			now := time.Now()
			rewriter.rewrite(packet, now)
			winPkts++
			winBytes += uint64(len(packet))
			marker := len(packet) >= 2 && packet[1]&0x80 != 0
			if marker {
				winFrames++
			}
			if len(packet) >= 4 {
				seq := binary.BigEndian.Uint16(packet[2:4])
				if haveSeq && seq != lastSeq+1 {
					diff := uint16(seq - lastSeq - 1)
					if diff > 0 && diff < 1000 {
						winGaps += uint64(diff)
					}
				}
				lastSeq = seq
				haveSeq = true
			}
			if err := pacer.pace(captureCtx, marker); err != nil {
				return err
			}
			if now.Sub(lastLog) >= 2*time.Second {
				dt := now.Sub(lastLog).Seconds()
				actualFPS := float64(winFrames) / dt
				if channel := s.controlDC.Load(); channel != nil && channel.ReadyState() == webrtc.DataChannelStateOpen && channel.BufferedAmount() < 16384 {
					name := ""
					if current := liveEncoder.Load(); current != nil {
						name = *current
					}
					payload, _ := json.Marshal(map[string]any{"type": "video-stats", "encoder": name, "txFPS": int(actualFPS + 0.5), "targetFPS": config.FPS, "gaps": winGaps})
					_ = channel.SendText(string(payload))
				}
				actualKbps := float64(winBytes*8) / dt / 1000
				curNack := s.rtcpStats.nack.Load()
				curPLI := s.rtcpStats.pli.Load()
				curFIR := s.rtcpStats.fir.Load()
				curRR := s.rtcpStats.rrCount.Load()
				viewer := s.viewerStats.Load()
				repeatedViewer := viewer != nil && viewer == prevViewer
				rttMs, decMs, viewerFPS := -1, -1, 0
				var stalled, viewerDropped bool
				if viewer != nil && !viewer.hidden && now.Sub(viewer.at) <= 6*time.Second {
					rttMs, decMs, viewerFPS = viewer.rttMs, viewer.decMs, viewer.fps
					if prevViewer != nil && !prevViewer.hidden {
						stalled = viewer.freezes > prevViewer.freezes
						viewerDropped = hasSignificantViewerDrops(prevViewer, viewer)
					}
				}
				prevViewer = viewer
				rrFrac := float64(s.rtcpStats.rrFrac.Load()) / 256.0
				if curRR == prevRR {
					rrFrac = 0 // no fresh receiver report in this window
				}
				loss := rrFrac
				if winPkts > 0 {
					// Each NACK lists at least one missing packet.
					loss = max(loss, float64(curNack-prevNack)/float64(winPkts))
				}
				if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
					report := s.viewerBuffer.Load()
					smooth := shouldUseSmoothWiFiPacing(config.Width, config.Height, report, now, curNack > prevNack, rttMs)
					wired := s.effectiveLink() == netinfo.Wired && !s.usesPacedLink()
					if !wired && (curNack > prevNack || loss >= 0.03 || rttMs >= 200) {
						congestedUntil = now.Add(8 * time.Second)
					}
					congested := !wired && now.Before(congestedUntil)
					s.host.rtx.setCongested(congested)
					pacer.configureLink(wired, smooth, congested)
				}
				if !announced {
					announced = true
					s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, "")
				}
				s.host.logger.Printf(
					"[video-tx] fps=%.1f pkts/s=%.0f kbps=%.0f cap=%d gaps=%d rtcp(nack=%d pli=%d fir=%d rrLost=%d frac=%.1f%% jitter=%d) rtt=%dms decMs=%dms viewerFPS=%d perf=%d viewer=%s firstBurst=%d",
					actualFPS, float64(winPkts)/dt, actualKbps, config.BitrateKbps, winGaps,
					curNack-prevNack, curPLI-prevPLI, curFIR-prevFIR, s.rtcpStats.rrLost.Load(), rrFrac*100,
					s.rtcpStats.rrJitter.Load(), rttMs, decMs, viewerFPS, controller.perfLevel, s.viewerLinkName(), pacer.firstWait-1,
				)
				allowPerf := autoMode
				maxPerf := maxPerfLevel(baseConfig)
				if !autoMode && (currentPreset == "quality" || currentPreset == "qhd") && baseConfig.Width >= 2560 && baseConfig.FPS > 30 {
					// Preserve full native 4K/2.5K resolution in manual high-res mode,
					// but step 60 -> 30 fps if the host encoder, viewer decoder, or Wi-Fi
					// link cannot sustain 60fps without dropping frames.
					allowPerf = true
					maxPerf = 1
				} else if !autoMode && currentPreset == "smooth120" && baseConfig.FPS > 60 {
					// Preserve 1080p resolution in smooth120 mode while gracefully
					// stepping 120 -> 60 -> 30 fps under packet loss, high RTT, or
					// encode/decode overload, and recovering cleanly when stable.
					allowPerf = true
					maxPerf = 2
				}
				adapt(adaptSample{
					now:            now,
					loss:           loss,
					winPkts:        winPkts,
					actualKbps:     actualKbps,
					capKbps:        config.BitrateKbps,
					actualFPS:      actualFPS,
					targetFPS:      config.FPS,
					rttMs:          rttMs,
					repeatedViewer: repeatedViewer,
					decMs:          decMs,
					viewerFPS:      viewerFPS,
					viewerDropped:  viewerDropped,
					stalled:        stalled,
					allowPerf:      allowPerf,
					maxPerf:        maxPerf,
				})
				lastLog = now
				winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
				prevNack, prevPLI, prevFIR, prevRR = curNack, curPLI, curFIR, curRR
			}
			if err := captureCtx.Err(); err != nil {
				return err
			}
			return s.writeVideoPacket(packet)
		})
		cancelCapture()
		s.qualityMu.Lock()
		s.captureCancel = nil
		s.bgFrameGate = nil
		wallRestart := s.finishWallCaptureLocked()
		pendingPreset := s.qualityReq
		s.qualityReq = ""
		pendingDisplay := s.displayReq
		s.displayReq = ""
		pausedNow := s.bgPaused
		canceledForBg := s.bgCanceled
		s.bgCanceled = false
		s.qualityMu.Unlock()

		if s.ctx.Err() != nil {
			break
		}
		if pendingPreset != "" || pendingDisplay != "" {
			nextPreset := currentPreset
			if pendingPreset != "" {
				nextPreset = pendingPreset
			}
			if nextBase, pErr := s.profile(nextPreset); pErr == nil {
				nextBase.H264Profile = s.h264Profile
				nextBase.Display = s.currentDisplayID()
				nextBase.VirtualTarget = virtualTarget
				nextBase.VDDAttached = vddAttached
				nextBase.VDDManaged = vddManaged
				currentPreset = nextPreset
				autoMode = isAutoPreset(currentPreset)
				baseConfig = nextBase
				s.host.rtx.reset()
				congestedUntil = time.Time{}
				controller = newBitrateController(0, time.Now())
				config = applyAdaptiveConfig(baseConfig, 0, 0)
				lastLog = time.Now()
				winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
				reason := "切换显示器或分辨率"
				if pendingPreset != "" {
					reason = "手动切换画质"
					s.host.logger.Printf("[quality] 实时切换画质 preset=%s -> %d×%d@%dfps %dkbps",
						currentPreset, config.Width, config.Height, config.FPS, config.BitrateKbps)
				}
				s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, 0, 0, reason)
				continue
			}
		}
		if nextAdaptCfg != nil {
			// Keep the new configuration if visibility paused the capture while the
			// update was still pending. Advertise it when capture can resume.
			config = *nextAdaptCfg
			restartAdaptReason = adaptReason
			continue
		}
		if wallRestart && !pausedNow {
			resumeNow := time.Now()
			lastLog = resumeNow
			winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
			prevNack = s.rtcpStats.nack.Load()
			prevPLI = s.rtcpStats.pli.Load()
			prevFIR = s.rtcpStats.fir.Load()
			prevRR = s.rtcpStats.rrCount.Load()
			prevViewer = nil
			s.viewerStats.Store(nil)
			s.viewerBuffer.Store(nil)
			s.host.rtx.reset()
			congestedUntil = time.Time{}
			controller.resetOnResume(resumeNow)
			config = applyAdaptiveConfig(baseConfig, controller.level, controller.perfLevel)
			continue
		}
		if canceledForBg && !pausedNow {
			// Rapid hidden=true -> hidden=false arrived before capture finished
			// tearing down: restart cleanly instead of treating context.Canceled
			// as a fatal capture error.
			resumeNow := time.Now()
			lastLog = resumeNow
			winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
			prevNack = s.rtcpStats.nack.Load()
			prevPLI = s.rtcpStats.pli.Load()
			prevFIR = s.rtcpStats.fir.Load()
			prevRR = s.rtcpStats.rrCount.Load()
			prevViewer = nil
			// Clear stale pre-pause network metrics while keeping the adapted
			// bitrate/perf tier so resuming a tab does not re-trigger Wi-Fi
			// congestion with a full-bitrate burst.
			s.viewerStats.Store(nil)
			s.viewerBuffer.Store(nil)
			s.host.rtx.reset()
			congestedUntil = time.Time{}
			controller.resetOnResume(resumeNow)
			config = applyAdaptiveConfig(baseConfig, controller.level, controller.perfLevel)
			s.notifyStream(config, baseConfig.BitrateKbps, currentPreset, autoMode, controller.level, controller.perfLevel, "")
			continue
		}
		if !pausedNow {
			break
		}
	}
	if err != nil && s.ctx.Err() == nil {
		if s.activeChroma444 && errors.Is(err, capture.ErrChroma444Unavailable) {
			s.host.logger.Printf("[video] 硬件 4:4:4 原色编码启动失败，通知主控端回退至 4:2:0: %v", err)
			s.sendCodecFallback(capture.Chroma444, capture.Chroma420, "被控端 4:4:4 原色硬件编码不可用，已自动回退 4:2:0…")
			return
		}
		if s.resolvedCodec() == capture.CodecH265 && errors.Is(err, capture.ErrHEVCUnavailable) {
			s.host.logger.Printf("[video] 硬件 H.265 编码器启动失败，通知主控端回退至 H.264: %v", err)
			s.sendCodecFallback(capture.CodecH265, capture.CodecH264, "被控端硬件 H.265 编码不可用，正在自动回退至 H.264…")
			return
		}
		diagSummary := capture.DesktopDiagnostics().Format()
		s.problem = capture.DescribeCaptureFailure(err)
		s.host.logger.Printf("画面采集失败 [%s]: %v", diagSummary, err)
		s.sendCaptureError()
	}
}

func (s *session) sendCodecFallback(from, to, message string) {
	channel := s.controlDC.Load()
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		From    string `json:"from"`
		To      string `json:"to"`
		Message string `json:"message"`
	}{"codec-fallback", from, to, message})
	if channel.SendText(string(payload)) == nil {
		select {
		case <-s.ctx.Done():
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// injectPlayoutDelayZero inserts a 3-byte RFC 5285 one-byte playout-delay=0/0
// header extension directly into a raw RTP packet without heap allocations when
// the input packet has no existing extension header (always true for FFmpeg RTP).
func injectPlayoutDelayZero(dst, raw []byte, extID uint8) ([]byte, bool) {
	if extID < 1 || extID > 14 || len(raw) < 12 || raw[0]>>6 != 2 || raw[0]&0x10 != 0 {
		return dst, false
	}
	hdrLen := 12 + int(raw[0]&0x0f)*4
	if len(raw) < hdrLen {
		return dst, false
	}
	outLen := len(raw) + 8
	if cap(dst) < outLen {
		dst = make([]byte, outLen)
	} else {
		dst = dst[:outLen]
	}
	copy(dst[:hdrLen], raw[:hdrLen])
	dst[0] |= 0x10
	dst[hdrLen+0] = 0xBE
	dst[hdrLen+1] = 0xDE
	dst[hdrLen+2] = 0x00
	dst[hdrLen+3] = 0x01
	dst[hdrLen+4] = (extID << 4) | 2
	dst[hdrLen+5] = 0x00
	dst[hdrLen+6] = 0x00
	dst[hdrLen+7] = 0x00
	copy(dst[hdrLen+8:], raw[hdrLen:])
	return dst, true
}

func (s *session) writeVideoPacket(raw []byte) error {
	if s.playoutDelayExt == 0 {
		_, err := s.track.Write(raw)
		return err
	}
	if out, ok := injectPlayoutDelayZero(s.rtpBuf, raw, s.playoutDelayExt); ok {
		s.rtpBuf = out
		_, err := s.track.Write(out)
		return err
	}
	var pkt rtp.Packet
	if err := pkt.Unmarshal(raw); err != nil {
		_, writeErr := s.track.Write(raw)
		return writeErr
	}
	if err := pkt.SetExtension(s.playoutDelayExt, playoutDelayZero); err != nil {
		_, writeErr := s.track.Write(raw)
		return writeErr
	}
	return s.track.WriteRTP(&pkt)
}

func (s *session) notifySessionReconnecting(message string) {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if ch := s.controlDC.Load(); ch != nil && ch.ReadyState() == webrtc.DataChannelStateOpen {
			payload, _ := json.Marshal(struct {
				Type    string `json:"type"`
				Message string `json:"message,omitempty"`
			}{"host-updating", message})
			_ = ch.SendText(string(payload))
			select {
			case <-s.ctx.Done():
			case <-time.After(150 * time.Millisecond):
			}
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *session) sendCaptureError() {
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	select {
	case channel := <-s.control:
		payload, _ := json.Marshal(map[string]string{"type": "error", "message": s.problem})
		if channel.SendText(string(payload)) == nil {
			select {
			case <-s.ctx.Done():
			case <-deadline.C:
			}
		}
	case <-s.ctx.Done():
	case <-deadline.C:
	}
}

func (s *session) close() {
	s.cancel()
	s.cancelClipboardCopy()
	s.clipFiles.discardPastedBatch("")
	s.clipImages.clear()
	s.stopAudio()
	s.stopMic()
	s.restoreAudioRouting()
	s.eventMu.Lock()
	s.stopRecoveryLocked()
	s.host.input.ReleaseAll()
	s.eventMu.Unlock()
	if cover := s.curtain.Load(); cover != nil {
		// The independent guard holds the cover through its own bounded lock
		// request. Do not release the session slot or lock a second time.
		<-cover.done
	} else {
		s.lockAfterDisconnect()
	}
	if s.pc != nil {
		_ = s.pc.Close()
	}
	// Cancellation interrupts an active upload's body read. Join its cleanup
	// before reporting the session closed or accepting another controller.
	s.uploadMu.Lock()
	s.uploadMu.Unlock()
	s.host.mu.Lock()
	if s.host.options.onSession != nil {
		s.host.options.onSession(false, s.problem)
	}
	close(s.done)
	s.host.active = nil
	s.host.mu.Unlock()
	if s.auditStarted.Swap(false) && s.host != nil {
		kind := "screen"
		if s.browserShare {
			kind = "web-share"
		}
		peer := ""
		if s.source.IsValid() {
			peer = s.source.String()
		}
		s.host.recordSecurityAudit(SecurityAuditEntry{
			Kind:    kind,
			Peer:    peer,
			Action:  "session_end",
			Outcome: "ok",
		})
	}
	if s.onClose != nil {
		s.onClose(s.id)
	}
}

func (s *session) setExtendedFallbackReason(reason string) {
	s.extendedFallbackMu.Lock()
	s.extendedFallbackReason = reason
	s.extendedFallbackMu.Unlock()
}

func (s *session) getExtendedFallbackReason() string {
	s.extendedFallbackMu.RLock()
	defer s.extendedFallbackMu.RUnlock()
	return s.extendedFallbackReason
}

func (s *session) notifyDisplayMode(displayID string, width, height int) {
	channel := s.controlDC.Load()
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type                   string `json:"type"`
		Mode                   string `json:"mode"`
		ExtendedActive         bool   `json:"extendedActive"`
		DisplayID              string `json:"displayId,omitempty"`
		Width                  int    `json:"width,omitempty"`
		Height                 int    `json:"height,omitempty"`
		InputAllowed           bool   `json:"inputAllowed"`
		ExtendedFallbackReason string `json:"extendedFallbackReason,omitempty"`
	}{
		Type:                   "display-mode",
		Mode:                   s.displayMode,
		ExtendedActive:         s.extendedActive.Load(),
		DisplayID:              displayID,
		Width:                  width,
		Height:                 height,
		InputAllowed:           !s.restrictedInput,
		ExtendedFallbackReason: s.getExtendedFallbackReason(),
	})
	_ = channel.SendText(string(payload))
}
