package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	defaultCaptureMaxWidth = 1280
	minCaptureMaxWidth     = 320
	maxCaptureMaxWidth     = 2560

	// Wire limits matching internal/host/clipboard.go.
	clipboardMessageLimit = 60 << 10
	maxClipboardChunks    = 256
	maxMCPClipboardWrite  = 256 << 10
	defaultClipboardRead  = 64 << 10
	maxMCPClipboardRead   = 256 << 10

	maxGOPFrames = 60
	maxGOPBytes  = 6 << 20

	maxMCPSendFileBytes         = 64 << 20
	maxMCPFetchFileBytes        = 128 << 20
	maxMCPDataChannelFetchBytes = 32 << 20
	maxMCPFetchChunks           = 1024
)

// Capabilities mirrors the remote Linzhuo host's capabilities message sent
// when the control DataChannel opens.
type Capabilities struct {
	Clipboard          bool   `json:"clipboard"`
	ClipboardWriteOnly bool   `json:"clipboardWriteOnly,omitempty"`
	PositionedWheel    bool   `json:"positionedWheel"`
	HostOS             string `json:"hostOS,omitempty"`
	HostLink           string `json:"hostLink,omitempty"`
	MultiDisplay       bool   `json:"multiDisplay,omitempty"`
	ForegroundGuard    bool   `json:"foregroundGuard,omitempty"`
	MCPFiles           bool   `json:"mcpFiles,omitempty"`
	MCPFileStream      bool   `json:"mcpFileStream,omitempty"`
	MCPWindows         bool   `json:"mcpWindows,omitempty"`
}

// SendFileResult describes a completed file upload to a remote Linzhuo host.
type SendFileResult struct {
	Filename  string
	Size      int64
	SHA256    string
	RemoteDir string
}

// FetchedFile holds a bounded file fetched from a remote Linzhuo host.
type FetchedFile struct {
	Filename string
	Data     []byte
	Size     int64
	SHA256   string
	MimeType string
}

// CapturedFrame holds a decoded screen image ready for MCP image transport
// and the local human monitor preview.
type CapturedFrame struct {
	Data        []byte
	MimeType    string
	Width       int
	Height      int
	FrameWidth  int
	FrameHeight int
	Crop        *CropMeta
	Captured    time.Time
}

// SessionBackend abstracts a live remote control session so MCP tool handlers
// work identically over real Linzhuo WebRTC hosts and fake/loopback test backends.
type SessionBackend interface {
	Device() PublicDevice
	Capabilities() Capabilities
	FrameSize() (width, height int)
	CaptureFrame(ctx context.Context, maxWidth int, format string) (CapturedFrame, error)
	SendInput(ctx context.Context, ev input.Event) error
	ReleaseAll(ctx context.Context) error
	ClipboardRead(ctx context.Context) (string, error)
	ClipboardWrite(ctx context.Context, text string) error
	SendFile(ctx context.Context, filename, localPath string, size int64) (SendFileResult, error)
	FetchFile(ctx context.Context, remotePath string) (FetchedFile, error)
	Close(ctx context.Context) error
}

// Dialer establishes a SessionBackend to a resolved authorized Linzhuo host.
type Dialer func(ctx context.Context, target ResolvedTarget, preset string) (SessionBackend, error)

// WebRTCDialerConfig configures native Go WebRTC connections to Linzhuo hosts.
type WebRTCDialerConfig struct {
	FFmpegPath string
	Redactor   *SecretRedactor
	LogOut     io.Writer
}

// NewWebRTCDialer returns a Dialer using Linzhuo's TLS 1.3 fingerprint-pinned
// signaling and Pion WebRTC media/DataChannel transport.
func NewWebRTCDialer(cfg WebRTCDialerConfig) Dialer {
	if cfg.Redactor == nil {
		cfg.Redactor = NewSecretRedactor()
	}
	if cfg.LogOut == nil {
		cfg.LogOut = io.Discard
	}
	return func(ctx context.Context, target ResolvedTarget, preset string) (SessionBackend, error) {
		return DialWebRTCSession(ctx, target, preset, cfg)
	}
}

// ResolveFFmpegPath locates an FFmpeg binary for H.264 frame decoding, checking
// an explicit flag path first, then PATH, Linzhuo cached runtime directories,
// and the executable's directory.
func ResolveFFmpegPath(explicit string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		if path, err := exec.LookPath(explicit); err == nil {
			return path, nil
		}
		if info, err := os.Stat(explicit); err == nil && !info.IsDir() {
			return explicit, nil
		}
		return "", fmt.Errorf("configured --ffmpeg binary %q was not found", explicit)
	}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		return path, nil
	}

	exeName := "ffmpeg"
	if runtime.GOOS == "windows" {
		exeName = "ffmpeg.exe"
	}
	var candidates []string
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		matches, _ := filepath.Glob(filepath.Join(cacheDir, "Linzhuo", "runtime", "ffmpeg-*", exeName))
		candidates = append(candidates, matches...)
	}
	if runtime.GOOS == "windows" {
		if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
			matches, _ := filepath.Glob(filepath.Join(pd, "Linzhuo", "runtime", "ffmpeg-*", exeName))
			candidates = append(candidates, matches...)
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), exeName))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("ffmpeg binary not found; install ffmpeg in PATH or pass --ffmpeg <path>")
}

// WebRTCSession implements SessionBackend over a real Linzhuo host connection.
type WebRTCSession struct {
	target     ResolvedTarget
	sessionID  string
	ffmpegPath string
	redactor   *SecretRedactor
	logOut     io.Writer

	pc      *webrtc.PeerConnection
	control *webrtc.DataChannel

	ctx    context.Context
	cancel context.CancelFunc

	video *h264GOPBuffer

	mu           sync.RWMutex
	caps         Capabilities
	streamWidth  int
	streamHeight int
	frameWidth   int
	frameHeight  int
	videoSSRC    uint32
	closed       bool

	seq atomic.Uint64

	clipMu      sync.Mutex
	clipPending map[string]*clipboardWaiter

	fetchMu      sync.Mutex
	fetchPending map[string]*fetchFileWaiter

	rpcMu           sync.Mutex
	fgPending       map[string]chan ForegroundStatus
	listFilesPend   map[string]chan listFilesReply
	listWinPend     map[string]chan listWindowsReply
	focusWinPend    map[string]chan focusWindowReply
	displayWaiters  []chan DisplayListResult
	dispResWaiters  []chan displayResultMsg
	latestDisplays  *DisplayListResult
}

type listFilesReply struct {
	res FileListResult
	err error
}

type listWindowsReply struct {
	windows []RemoteWindow
	err     error
}

type focusWindowReply struct {
	window *RemoteWindow
	err    error
}

type displayResultMsg struct {
	OK      bool   `json:"ok"`
	Display string `json:"display"`
	Message string `json:"message"`
}

type fetchFileWaiter struct {
	ch       chan fetchFileReply
	buf      bytes.Buffer
	expected int
	total    int
	activity chan struct{}
}

type fetchFileReply struct {
	file FetchedFile
	err  error
}

type clipboardWaiter struct {
	ch    chan clipboardReply
	parts []string
	total int
	bytes int
}

type clipboardReply struct {
	text string
	err  error
}

// DialWebRTCSession negotiates a TLS 1.3 pinned /connect offer/answer exchange
// with target and waits until the reliable "control" DataChannel opens.
func DialWebRTCSession(ctx context.Context, target ResolvedTarget, preset string, cfg WebRTCDialerConfig) (*WebRTCSession, error) {
	if target.Invite.Token == "" {
		return nil, errors.New("target device has no authorized pairing token")
	}
	if preset == "" {
		preset = "balanced"
	}
	switch preset {
	case "auto", "auto-wifi", "quality", "qhd", "balanced", "wired", "wifi":
	default:
		return nil, fmt.Errorf("invalid stream preset %q", preset)
	}

	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("register WebRTC codecs: %w", err)
	}
	interceptorRegistry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(mediaEngine, interceptorRegistry); err != nil {
		return nil, fmt.Errorf("register WebRTC interceptors: %w", err)
	}
	settings := webrtc.SettingEngine{}
	settings.SetSCTPMaxMessageSize(64 << 10)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	if target.Invite.Address.IsValid() && target.Invite.Address.Addr().IsLoopback() {
		settings.SetIncludeLoopbackCandidate(true)
	}

	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(interceptorRegistry),
		webrtc.WithSettingEngine(settings),
	)
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("create WebRTC peer connection: %w", err)
	}

	sessCtx, sessCancel := context.WithCancel(context.Background())
	s := &WebRTCSession{
		target:      target,
		ffmpegPath:  strings.TrimSpace(cfg.FFmpegPath),
		redactor:    cfg.Redactor,
		logOut:      cfg.LogOut,
		pc:          pc,
		ctx:         sessCtx,
		cancel:      sessCancel,
		video:        newH264GOPBuffer(),
		clipPending:  make(map[string]*clipboardWaiter),
		fetchPending: make(map[string]*fetchFileWaiter),
	}

	cleanupOnError := func() {
		sessCancel()
		_ = pc.Close()
	}

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		cleanupOnError()
		return nil, fmt.Errorf("add video transceiver: %w", err)
	}

	control, err := pc.CreateDataChannel("control", nil)
	if err != nil {
		cleanupOnError()
		return nil, fmt.Errorf("create control data channel: %w", err)
	}
	s.control = control

	controlOpen := make(chan struct{})
	var openOnce sync.Once
	control.OnOpen(func() {
		openOnce.Do(func() { close(controlOpen) })
	})
	control.OnClose(func() {
		s.cancel()
		s.failAllClipboards(errors.New("remote control channel closed"))
		s.failAllFetches(errors.New("remote control channel closed"))
	})
	control.OnMessage(s.onControlMessage)

	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeVideo {
			return
		}
		s.mu.Lock()
		s.videoSSRC = uint32(track.SSRC())
		s.mu.Unlock()
		go s.readVideoTrack(track)
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.cancel()
			s.failAllClipboards(fmt.Errorf("WebRTC connection %s", state.String()))
			s.failAllFetches(fmt.Errorf("WebRTC connection %s", state.String()))
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		cleanupOnError()
		return nil, fmt.Errorf("create WebRTC offer: %w", err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		cleanupOnError()
		return nil, fmt.Errorf("set local WebRTC offer: %w", err)
	}
	gatherTimer := time.NewTimer(8 * time.Second)
	select {
	case <-gathered:
		gatherTimer.Stop()
	case <-gatherTimer.C:
		cleanupOnError()
		return nil, errors.New("ICE candidate gathering timed out")
	case <-ctx.Done():
		gatherTimer.Stop()
		cleanupOnError()
		return nil, ctx.Err()
	}

	answer, err := postSignalingConnect(ctx, target.Invite, signaling.Offer{
		Preset: preset,
		Offer:  *pc.LocalDescription(),
	}, cfg.Redactor)
	if err != nil {
		cleanupOnError()
		return nil, err
	}
	s.sessionID = answer.Session

	if err := pc.SetRemoteDescription(answer.Answer); err != nil {
		_ = s.Close(context.Background())
		return nil, fmt.Errorf("set remote WebRTC answer: %w", err)
	}

	openTimer := time.NewTimer(15 * time.Second)
	defer openTimer.Stop()
	select {
	case <-controlOpen:
	case <-s.ctx.Done():
		_ = s.Close(context.Background())
		return nil, errors.New("remote WebRTC connection closed before control channel opened")
	case <-openTimer.C:
		_ = s.Close(context.Background())
		return nil, errors.New("timed out waiting for WebRTC control DataChannel to open")
	case <-ctx.Done():
		_ = s.Close(context.Background())
		return nil, ctx.Err()
	}

	// Give the host a brief moment to send its initial capabilities message.
	select {
	case <-time.After(120 * time.Millisecond):
	case <-ctx.Done():
	case <-s.ctx.Done():
	}

	return s, nil
}

func postSignalingConnect(ctx context.Context, invite pairing.Invite, offer signaling.Offer, redactor *SecretRedactor) (signaling.Answer, error) {
	body, err := json.Marshal(offer)
	if err != nil {
		return signaling.Answer{}, fmt.Errorf("encode signaling offer: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Authority()+"/connect", bytes.NewReader(body))
	if err != nil {
		return signaling.Answer{}, errors.New("invalid remote host address")
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", "application/json")

	client := newPinnedHTTPClient(invite, 18*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return signaling.Answer{}, errors.New("remote TLS certificate fingerprint does not match stored pairing invite")
		}
		return signaling.Answer{}, fmt.Errorf("failed to connect to %s: %s", invite.Authority(), redactError(redactor, err))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, signaling.MaxBody+1))
	if err != nil {
		return signaling.Answer{}, fmt.Errorf("read connect response: %s", redactError(redactor, err))
	}
	if len(raw) > signaling.MaxBody {
		return signaling.Answer{}, errors.New("host connect response exceeded size limit")
	}
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errBody)
		detail := strings.TrimSpace(errBody.Error)
		if redactor != nil {
			detail = redactor.Redact(detail)
		} else {
			detail = RedactSecrets(detail)
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return signaling.Answer{}, errors.New("host rejected stored pairing authorization (HTTP 401); re-pair this device in Linzhuo desktop")
		case http.StatusConflict:
			return signaling.Answer{}, errors.New("host already has an active remote session (HTTP 409)")
		case http.StatusPreconditionRequired:
			return signaling.Answer{}, errors.New("host requires interactive local LAN approval for each connection (HTTP 428)")
		default:
			if detail != "" {
				return signaling.Answer{}, fmt.Errorf("host rejected connection (HTTP %d): %s", resp.StatusCode, detail)
			}
			return signaling.Answer{}, fmt.Errorf("host rejected connection (HTTP %d)", resp.StatusCode)
		}
	}
	var answer signaling.Answer
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Session == "" || answer.Answer.SDP == "" {
		return signaling.Answer{}, errors.New("host returned invalid WebRTC answer")
	}
	return answer, nil
}

func newPinnedHTTPClient(invite pairing.Invite, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext:         invite.DialContext,
		TLSClientConfig:     invite.TLSConfig(),
		TLSHandshakeTimeout: 4 * time.Second,
		DisableKeepAlives:   true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func redactError(r *SecretRedactor, err error) string {
	if err == nil {
		return ""
	}
	if r != nil {
		return r.Redact(err.Error())
	}
	return RedactSecrets(err.Error())
}

// Device returns the safe PublicDevice associated with this session.
func (s *WebRTCSession) Device() PublicDevice {
	pub := s.target.Public
	pub.State = "connected"
	return pub
}

// Capabilities returns the remote host's reported control capabilities.
func (s *WebRTCSession) Capabilities() Capabilities {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.caps
}

// FrameSize returns the latest captured frame dimensions, falling back to the
// host's advertised video stream dimensions before the first capture.
func (s *WebRTCSession) FrameSize() (int, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.frameWidth > 0 && s.frameHeight > 0 {
		return s.frameWidth, s.frameHeight
	}
	return s.streamWidth, s.streamHeight
}

// CaptureFrame requests a fresh keyframe if needed, snapshots the buffered
// H.264 Annex-B GOP, and decodes the latest frame to JPEG or PNG via FFmpeg.
func (s *WebRTCSession) CaptureFrame(ctx context.Context, maxWidth int, format string) (CapturedFrame, error) {
	if s.ctx.Err() != nil {
		return CapturedFrame{}, errors.New("remote session is closed")
	}
	maxWidth = clampCaptureWidth(maxWidth)
	format = normalizeCaptureFormat(format)

	ffmpegPath, err := ResolveFFmpegPath(s.ffmpegPath)
	if err != nil {
		return CapturedFrame{}, err
	}

	// Request a fresh IDR keyframe when we have no frames yet or the latest GOP
	// is slightly aged, then wait briefly for a fresh frame to land.
	_, prevIDR, prevFrame, haveGOP, lastAt := s.video.Stats()
	if !haveGOP || time.Since(lastAt) > 200*time.Millisecond {
		s.sendPLI()
	}
	waitBudget := 500 * time.Millisecond
	if !haveGOP {
		waitBudget = 4 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, waitBudget)
	_ = s.video.WaitForUpdate(waitCtx, prevIDR, prevFrame, !haveGOP)
	cancel()

	annexB, _, _, ok := s.video.SnapshotAnnexB()
	if !ok || len(annexB) == 0 {
		return CapturedFrame{}, errors.New("no video keyframe received from remote host yet; retry capture_screen")
	}

	frame, err := decodeAnnexBFrame(ctx, ffmpegPath, annexB, maxWidth, format)
	if err != nil {
		return CapturedFrame{}, err
	}
	s.mu.Lock()
	s.frameWidth = frame.Width
	s.frameHeight = frame.Height
	s.mu.Unlock()
	return frame, nil
}

func (s *WebRTCSession) sendPLI() {
	s.mu.RLock()
	ssrc := s.videoSSRC
	s.mu.RUnlock()
	if ssrc == 0 || s.pc == nil {
		return
	}
	_ = s.pc.WriteRTCP([]rtcp.Packet{
		&rtcp.PictureLossIndication{MediaSSRC: ssrc},
	})
}

func (s *WebRTCSession) readVideoTrack(track *webrtc.TrackRemote) {
	// Proactively ask for an initial keyframe as soon as the RTP receiver starts.
	s.sendPLI()
	for {
		pkt, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		s.video.PushPacket(pkt)
	}
}

type wireControlEvent struct {
	Type   string   `json:"type"`
	Code   string   `json:"code,omitempty"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Button *int     `json:"button,omitempty"`
	DeltaX *float64 `json:"deltaX,omitempty"`
	DeltaY *float64 `json:"deltaY,omitempty"`
	Down   *bool    `json:"down,omitempty"`
	Seq    uint64   `json:"seq,omitempty"`
}

// EncodeControlEvent formats an input.Event into the exact JSON schema
// accepted by Linzhuo host's reliable "control" DataChannel.
func EncodeControlEvent(ev input.Event, seq uint64) ([]byte, error) {
	msg := wireControlEvent{Type: ev.Type}
	switch ev.Type {
	case "move":
		x, y := ev.X, ev.Y
		msg.X, msg.Y = &x, &y
		msg.Seq = seq
	case "button":
		x, y := ev.X, ev.Y
		btn := ev.Button
		down := ev.Down
		msg.X, msg.Y = &x, &y
		msg.Button = &btn
		msg.Down = &down
		msg.Seq = seq
	case "wheel":
		dx, dy := ev.DeltaX, ev.DeltaY
		msg.DeltaX, msg.DeltaY = &dx, &dy
		if ev.X >= 0 && ev.Y >= 0 {
			x, y := ev.X, ev.Y
			msg.X, msg.Y = &x, &y
		}
		msg.Seq = seq
	case "key":
		down := ev.Down
		msg.Code = ev.Code
		msg.Down = &down
	case "release":
	default:
		return nil, fmt.Errorf("unsupported input event type %q", ev.Type)
	}
	return json.Marshal(msg)
}

// SendInput transmits one input event over the reliable "control" DataChannel.
func (s *WebRTCSession) SendInput(ctx context.Context, ev input.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return errors.New("remote control channel is not open")
	}
	var seq uint64
	if ev.Type == "move" || ev.Type == "button" || ev.Type == "wheel" {
		seq = s.seq.Add(1)
	}
	payload, err := EncodeControlEvent(ev, seq)
	if err != nil {
		return err
	}
	return s.control.SendText(string(payload))
}

// ReleaseAll instructs the host to release all held keys and mouse buttons.
func (s *WebRTCSession) ReleaseAll(ctx context.Context) error {
	return s.SendInput(ctx, input.Event{Type: "release"})
}

// ClipboardRead reads plain UTF-8 text from the remote host clipboard.
func (s *WebRTCSession) ClipboardRead(ctx context.Context) (string, error) {
	if !s.Capabilities().Clipboard {
		return "", errors.New("remote host does not advertise clipboard support")
	}
	if s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return "", errors.New("remote control channel is not open")
	}
	id := randomClipboardID()
	waiter := s.registerClipboardWaiter(id)
	defer s.unregisterClipboardWaiter(id)

	reqPayload, _ := json.Marshal(map[string]string{"type": "clipboard-read", "id": id})
	if err := s.control.SendText(string(reqPayload)); err != nil {
		return "", err
	}
	return s.awaitClipboard(ctx, waiter)
}

// ClipboardWrite writes UTF-8 text to the remote host via Linzhuo's
// clipboard-paste protocol (splitting into chunks when > 60 KiB).
func (s *WebRTCSession) ClipboardWrite(ctx context.Context, text string) error {
	return s.clipboardWriteInternal(ctx, text, false)
}

// ClipboardWriteOnly places UTF-8 text into the remote host clipboard without
// synthesizing a paste shortcut.
func (s *WebRTCSession) ClipboardWriteOnly(ctx context.Context, text string) error {
	return s.clipboardWriteInternal(ctx, text, true)
}

func (s *WebRTCSession) clipboardWriteInternal(ctx context.Context, text string, writeOnly bool) error {
	if !s.Capabilities().Clipboard {
		return errors.New("remote host does not advertise clipboard support")
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("clipboard text must be valid UTF-8 without NUL bytes")
	}
	if len(text) > maxMCPClipboardWrite {
		return fmt.Errorf("clipboard text exceeds maximum allowed %d bytes", maxMCPClipboardWrite)
	}
	if s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return errors.New("remote control channel is not open")
	}

	id := randomClipboardID()
	waiter := s.registerClipboardWaiter(id)
	defer s.unregisterClipboardWaiter(id)

	single, err := json.Marshal(struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Text      string `json:"text"`
		WriteOnly bool   `json:"writeOnly,omitempty"`
	}{Type: "clipboard-paste", ID: id, Text: text, WriteOnly: writeOnly})
	if err != nil {
		return err
	}
	if len(single) <= clipboardMessageLimit {
		if err := s.control.SendText(string(single)); err != nil {
			return err
		}
	} else {
		if err := sendChunkedClipboardPaste(s.control.SendText, id, text, writeOnly); err != nil {
			return err
		}
	}
	_, err = s.awaitClipboard(ctx, waiter)
	return err
}

// SendFile uploads localPath directly to the remote host's Downloads/Linzhuo
// folder over Linzhuo's existing TLS 1.3 pinned /files/upload endpoint.
func (s *WebRTCSession) SendFile(ctx context.Context, filename, localPath string, size int64) (SendFileResult, error) {
	if s.ctx.Err() != nil {
		return SendFileResult{}, errors.New("remote session is closed")
	}
	if s.sessionID == "" {
		return SendFileResult{}, errors.New("remote session missing session ID for file upload")
	}
	if size < 0 || size > maxMCPSendFileBytes {
		return SendFileResult{}, fmt.Errorf("file size exceeds maximum allowed %d MiB", maxMCPSendFileBytes>>20)
	}
	f, err := os.Open(localPath)
	if err != nil {
		return SendFileResult{}, fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	var body io.Reader = io.TeeReader(io.LimitReader(f, size), hasher)
	if size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+s.target.Invite.Authority()+transfer.UploadPath, body)
	if err != nil {
		return SendFileResult{}, errors.New("invalid remote host upload URL")
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+s.target.Invite.Token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(transfer.SessionHeader, s.sessionID)
	req.Header.Set(transfer.NameHeader, url.PathEscape(filename))
	req.Header.Set(transfer.StreamHeader, "1")

	resp, err := newPinnedHTTPClient(s.target.Invite, 120*time.Second).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return SendFileResult{}, errors.New("remote TLS certificate fingerprint mismatch during file upload")
		}
		return SendFileResult{}, fmt.Errorf("file upload failed: %s", redactError(s.redactor, err))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return SendFileResult{}, fmt.Errorf("read upload response: %s", redactError(s.redactor, err))
	}
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errBody)
		if msg := strings.TrimSpace(s.redactText(errBody.Error)); msg != "" {
			return SendFileResult{}, fmt.Errorf("remote host rejected file upload (HTTP %d): %s", resp.StatusCode, msg)
		}
		return SendFileResult{}, fmt.Errorf("remote host rejected file upload (HTTP %d)", resp.StatusCode)
	}
	var res transfer.Result
	if err := json.Unmarshal(raw, &res); err != nil || strings.TrimSpace(res.Name) == "" {
		return SendFileResult{}, errors.New("remote host returned invalid file upload response")
	}
	return SendFileResult{
		Filename:  res.Name,
		Size:      res.Size,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
		RemoteDir: "Downloads/Linzhuo",
	}, nil
}

// FetchFile retrieves a bounded, security-checked file from the remote host.
// Prefers HTTPS streaming over /mcp/file (up to 128 MiB) when supported and
// falls back seamlessly to the WebRTC control DataChannel (up to 32 MiB).
func (s *WebRTCSession) FetchFile(ctx context.Context, remotePath string) (FetchedFile, error) {
	if s.ctx.Err() != nil {
		return FetchedFile{}, errors.New("remote session is closed")
	}
	if s.Capabilities().MCPFileStream && s.sessionID != "" && s.target.Invite.Token != "" {
		return s.fetchFileViaHTTPS(ctx, remotePath)
	}
	if s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return FetchedFile{}, errors.New("remote control channel is not open")
	}
	id := randomClipboardID()
	w := &fetchFileWaiter{
		ch:       make(chan fetchFileReply, 1),
		activity: make(chan struct{}, 1),
	}
	s.fetchMu.Lock()
	if s.fetchPending == nil {
		s.fetchPending = make(map[string]*fetchFileWaiter)
	}
	s.fetchPending[id] = w
	s.fetchMu.Unlock()
	defer func() {
		s.fetchMu.Lock()
		delete(s.fetchPending, id)
		s.fetchMu.Unlock()
	}()

	reqPayload, err := json.Marshal(map[string]string{
		"type": "mcp-fetch-file",
		"id":   id,
		"path": remotePath,
	})
	if err != nil {
		return FetchedFile{}, err
	}
	if err := s.control.SendText(string(reqPayload)); err != nil {
		return FetchedFile{}, err
	}

	idleTimer := time.NewTimer(20 * time.Second)
	defer idleTimer.Stop()
	for {
		select {
		case reply := <-w.ch:
			return reply.file, reply.err
		case <-w.activity:
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(15 * time.Second)
		case <-idleTimer.C:
			return FetchedFile{}, errors.New("timed out waiting for remote file response")
		case <-ctx.Done():
			return FetchedFile{}, ctx.Err()
		case <-s.ctx.Done():
			return FetchedFile{}, errors.New("remote session closed during file fetch")
		}
	}
}

func (s *WebRTCSession) fetchFileViaHTTPS(ctx context.Context, remotePath string) (FetchedFile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+s.target.Invite.Authority()+"/mcp/file", nil)
	if err != nil {
		return FetchedFile{}, errors.New("invalid remote host file download URL")
	}
	req.Header.Set("Authorization", "Bearer "+s.target.Invite.Token)
	req.Header.Set(transfer.SessionHeader, s.sessionID)
	req.Header.Set("X-Linzhuo-Path", url.PathEscape(remotePath))

	resp, err := newPinnedHTTPClient(s.target.Invite, 120*time.Second).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return FetchedFile{}, errors.New("remote TLS certificate fingerprint mismatch during file fetch")
		}
		return FetchedFile{}, fmt.Errorf("file fetch failed: %s", redactError(s.redactor, err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rawErr, &errBody)
		if msg := strings.TrimSpace(s.redactText(errBody.Error)); msg != "" {
			return FetchedFile{}, fmt.Errorf("remote host rejected file fetch (HTTP %d): %s", resp.StatusCode, msg)
		}
		return FetchedFile{}, fmt.Errorf("remote host rejected file fetch (HTTP %d)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPFetchFileBytes+1))
	if err != nil {
		return FetchedFile{}, fmt.Errorf("read remote file stream: %s", redactError(s.redactor, err))
	}
	if len(data) > maxMCPFetchFileBytes {
		return FetchedFile{}, fmt.Errorf("remote file exceeded maximum %d MiB limit", maxMCPFetchFileBytes>>20)
	}
	rawName := strings.TrimSpace(resp.Header.Get("X-Linzhuo-Filename"))
	filename, _ := url.PathUnescape(rawName)
	if strings.TrimSpace(filename) == "" {
		filename = "fetched-file"
	}
	mimeType := strings.TrimSpace(resp.Header.Get("X-Linzhuo-Mime-Type"))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	sum := sha256.Sum256(data)
	return FetchedFile{
		Filename: filename,
		Data:     data,
		Size:     int64(len(data)),
		SHA256:   hex.EncodeToString(sum[:]),
		MimeType: mimeType,
	}, nil
}

// CheckForeground queries the remote host's foreground sensitive-app guard.
func (s *WebRTCSession) CheckForeground(ctx context.Context) (ForegroundStatus, error) {
	if !s.Capabilities().ForegroundGuard {
		return ForegroundStatus{Supported: false}, nil
	}
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return ForegroundStatus{Supported: false}, nil
	}
	id := randomClipboardID()
	ch := make(chan ForegroundStatus, 1)
	s.rpcMu.Lock()
	if s.fgPending == nil {
		s.fgPending = make(map[string]chan ForegroundStatus)
	}
	s.fgPending[id] = ch
	s.rpcMu.Unlock()
	defer func() {
		s.rpcMu.Lock()
		delete(s.fgPending, id)
		s.rpcMu.Unlock()
	}()

	payload, _ := json.Marshal(map[string]string{"type": "foreground-check", "id": id})
	if err := s.control.SendText(string(payload)); err != nil {
		return ForegroundStatus{Supported: false}, nil
	}
	timer := time.NewTimer(1800 * time.Millisecond)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return ForegroundStatus{Supported: false}, nil
	case <-ctx.Done():
		return ForegroundStatus{Supported: false}, ctx.Err()
	case <-s.ctx.Done():
		return ForegroundStatus{Supported: false}, nil
	}
}

// ListDisplays requests the remote monitor list via the control DataChannel.
func (s *WebRTCSession) ListDisplays(ctx context.Context) (DisplayListResult, error) {
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return DisplayListResult{}, errors.New("remote control channel is not open")
	}
	ch := make(chan DisplayListResult, 1)
	s.rpcMu.Lock()
	s.displayWaiters = append(s.displayWaiters, ch)
	s.rpcMu.Unlock()

	if err := s.control.SendText(`{"type":"display-list"}`); err != nil {
		return DisplayListResult{}, err
	}
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res, nil
	case <-timer.C:
		s.rpcMu.Lock()
		cached := s.latestDisplays
		s.rpcMu.Unlock()
		if cached != nil {
			return *cached, nil
		}
		return DisplayListResult{}, errors.New("timed out waiting for remote display list")
	case <-ctx.Done():
		return DisplayListResult{}, ctx.Err()
	case <-s.ctx.Done():
		return DisplayListResult{}, errors.New("remote session closed")
	}
}

// SwitchDisplay switches the active remote display over the control DataChannel.
func (s *WebRTCSession) SwitchDisplay(ctx context.Context, displayID string) (SwitchDisplayResult, error) {
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return SwitchDisplayResult{}, errors.New("remote control channel is not open")
	}
	resCh := make(chan displayResultMsg, 1)
	listCh := make(chan DisplayListResult, 1)
	s.rpcMu.Lock()
	s.dispResWaiters = append(s.dispResWaiters, resCh)
	s.displayWaiters = append(s.displayWaiters, listCh)
	s.rpcMu.Unlock()

	payload, _ := json.Marshal(map[string]string{"type": "display-set", "display": displayID})
	if err := s.control.SendText(string(payload)); err != nil {
		return SwitchDisplayResult{}, err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case res := <-resCh:
		if !res.OK {
			msg := strings.TrimSpace(s.redactText(res.Message))
			if msg == "" {
				msg = "remote host rejected display switch"
			}
			return SwitchDisplayResult{}, errors.New(msg)
		}
		out := SwitchDisplayResult{
			Display: res.Display,
			Active:  res.Display,
			Message: s.redactText(res.Message),
		}
		select {
		case list := <-listCh:
			if list.Active != "" {
				out.Active = list.Active
			}
			out.Displays = list.Displays
		case <-time.After(1200 * time.Millisecond):
		case <-ctx.Done():
		}
		return out, nil
	case <-timer.C:
		return SwitchDisplayResult{}, errors.New("timed out waiting for display switch confirmation")
	case <-ctx.Done():
		return SwitchDisplayResult{}, ctx.Err()
	case <-s.ctx.Done():
		return SwitchDisplayResult{}, errors.New("remote session closed")
	}
}

// ListWindows returns sanitized visible top-level windows on the remote desktop.
func (s *WebRTCSession) ListWindows(ctx context.Context) ([]RemoteWindow, error) {
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return nil, errors.New("remote control channel is not open")
	}
	id := randomClipboardID()
	ch := make(chan listWindowsReply, 1)
	s.rpcMu.Lock()
	if s.listWinPend == nil {
		s.listWinPend = make(map[string]chan listWindowsReply)
	}
	s.listWinPend[id] = ch
	s.rpcMu.Unlock()
	defer func() {
		s.rpcMu.Lock()
		delete(s.listWinPend, id)
		s.rpcMu.Unlock()
	}()

	payload, _ := json.Marshal(map[string]string{"type": "mcp-list-windows", "id": id})
	if err := s.control.SendText(string(payload)); err != nil {
		return nil, err
	}
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case rep := <-ch:
		return rep.windows, rep.err
	case <-timer.C:
		return nil, errors.New("timed out waiting for remote window list")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, errors.New("remote session closed")
	}
}

// FocusWindow activates a non-sensitive window on the remote desktop.
func (s *WebRTCSession) FocusWindow(ctx context.Context, req FocusWindowRequest) (*RemoteWindow, error) {
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return nil, errors.New("remote control channel is not open")
	}
	id := randomClipboardID()
	ch := make(chan focusWindowReply, 1)
	s.rpcMu.Lock()
	if s.focusWinPend == nil {
		s.focusWinPend = make(map[string]chan focusWindowReply)
	}
	s.focusWinPend[id] = ch
	s.rpcMu.Unlock()
	defer func() {
		s.rpcMu.Lock()
		delete(s.focusWinPend, id)
		s.rpcMu.Unlock()
	}()

	payload, _ := json.Marshal(struct {
		Type          string `json:"type"`
		ID            string `json:"id"`
		WindowID      string `json:"windowId,omitempty"`
		App           string `json:"app,omitempty"`
		TitleContains string `json:"titleContains,omitempty"`
	}{
		Type:          "mcp-focus-window",
		ID:            id,
		WindowID:      req.WindowID,
		App:           req.App,
		TitleContains: req.TitleContains,
	})
	if err := s.control.SendText(string(payload)); err != nil {
		return nil, err
	}
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case rep := <-ch:
		return rep.window, rep.err
	case <-timer.C:
		return nil, errors.New("timed out waiting for focus_window response")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, errors.New("remote session closed")
	}
}

// ListFiles lists non-sensitive entries inside a remote directory.
func (s *WebRTCSession) ListFiles(ctx context.Context, dir string, limit int) (FileListResult, error) {
	if s.ctx.Err() != nil || s.control == nil || s.control.ReadyState() != webrtc.DataChannelStateOpen {
		return FileListResult{}, errors.New("remote control channel is not open")
	}
	id := randomClipboardID()
	ch := make(chan listFilesReply, 1)
	s.rpcMu.Lock()
	if s.listFilesPend == nil {
		s.listFilesPend = make(map[string]chan listFilesReply)
	}
	s.listFilesPend[id] = ch
	s.rpcMu.Unlock()
	defer func() {
		s.rpcMu.Lock()
		delete(s.listFilesPend, id)
		s.rpcMu.Unlock()
	}()

	payload, _ := json.Marshal(struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Dir   string `json:"dir,omitempty"`
		Limit int    `json:"limit,omitempty"`
	}{
		Type:  "mcp-list-files",
		ID:    id,
		Dir:   dir,
		Limit: limit,
	})
	if err := s.control.SendText(string(payload)); err != nil {
		return FileListResult{}, err
	}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case rep := <-ch:
		return rep.res, rep.err
	case <-timer.C:
		return FileListResult{}, errors.New("timed out waiting for remote directory listing")
	case <-ctx.Done():
		return FileListResult{}, ctx.Err()
	case <-s.ctx.Done():
		return FileListResult{}, errors.New("remote session closed")
	}
}

func (s *WebRTCSession) failAllFetches(err error) {
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()
	for id, w := range s.fetchPending {
		select {
		case w.ch <- fetchFileReply{err: err}:
		default:
		}
		delete(s.fetchPending, id)
	}
}

func sendChunkedClipboardPaste(send func(string) error, id, text string, writeOnly bool) error {
	type chunkFrame struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Seq       int    `json:"seq"`
		Total     int    `json:"total"`
		Data      string `json:"data"`
		WriteOnly bool   `json:"writeOnly,omitempty"`
	}
	envelope, _ := json.Marshal(chunkFrame{
		Type: "clipboard-paste-chunk", ID: id, Seq: maxClipboardChunks - 1, Total: maxClipboardChunks, WriteOnly: writeOnly,
	})
	budget := clipboardMessageLimit - len(envelope) - 16
	if budget < 64 {
		return errors.New("clipboard chunk envelope too large")
	}
	chunks := splitUTF8ClipboardChunks(text, budget)
	if len(chunks) > maxClipboardChunks {
		return errors.New("clipboard text exceeds chunk limit")
	}
	for i, part := range chunks {
		frame, _ := json.Marshal(chunkFrame{
			Type:      "clipboard-paste-chunk",
			ID:        id,
			Seq:       i,
			Total:     len(chunks),
			Data:      part,
			WriteOnly: i == 0 && writeOnly,
		})
		if err := send(string(frame)); err != nil {
			return err
		}
	}
	return nil
}

func splitUTF8ClipboardChunks(text string, maxJSONBytes int) []string {
	var out []string
	start, used := 0, 0
	for i, r := range text {
		n := utf8.RuneLen(r)
		switch {
		case r == '"' || r == '\\' || r == '\b' || r == '\t' || r == '\n' || r == '\f' || r == '\r':
			n = 2
		case r < 0x20 || r == '\u2028' || r == '\u2029':
			n = 6
		}
		if used > 0 && used+n > maxJSONBytes {
			out = append(out, text[start:i])
			start, used = i, 0
		}
		used += n
	}
	return append(out, text[start:])
}

func (s *WebRTCSession) registerClipboardWaiter(id string) *clipboardWaiter {
	w := &clipboardWaiter{ch: make(chan clipboardReply, 1)}
	s.clipMu.Lock()
	s.clipPending[id] = w
	s.clipMu.Unlock()
	return w
}

func (s *WebRTCSession) unregisterClipboardWaiter(id string) {
	s.clipMu.Lock()
	delete(s.clipPending, id)
	s.clipMu.Unlock()
}

func (s *WebRTCSession) failAllClipboards(err error) {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	for id, w := range s.clipPending {
		select {
		case w.ch <- clipboardReply{err: err}:
		default:
		}
		delete(s.clipPending, id)
	}
}

func (s *WebRTCSession) awaitClipboard(ctx context.Context, w *clipboardWaiter) (string, error) {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case reply := <-w.ch:
		return reply.text, reply.err
	case <-timer.C:
		return "", errors.New("timed out waiting for remote clipboard response")
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.ctx.Done():
		return "", errors.New("remote session closed during clipboard operation")
	}
}

func (s *WebRTCSession) onControlMessage(msg webrtc.DataChannelMessage) {
	if !msg.IsString {
		return
	}
	var header struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(msg.Data, &header) != nil {
		return
	}
	switch header.Type {
	case "capabilities":
		var c Capabilities
		if json.Unmarshal(msg.Data, &c) == nil {
			s.mu.Lock()
			s.caps = c
			s.mu.Unlock()
		}
	case "stream":
		var st struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		}
		if json.Unmarshal(msg.Data, &st) == nil && st.Width > 0 && st.Height > 0 {
			s.mu.Lock()
			s.streamWidth = st.Width
			s.streamHeight = st.Height
			s.mu.Unlock()
		}
	case "clipboard-result":
		var res struct {
			ID    string  `json:"id"`
			Text  *string `json:"text"`
			Error string  `json:"error"`
		}
		if json.Unmarshal(msg.Data, &res) != nil || res.ID == "" {
			return
		}
		s.clipMu.Lock()
		w := s.clipPending[res.ID]
		delete(s.clipPending, res.ID)
		s.clipMu.Unlock()
		if w == nil {
			return
		}
		if res.Error != "" {
			w.ch <- clipboardReply{err: errors.New(s.redactText(res.Error))}
			return
		}
		text := ""
		if res.Text != nil {
			text = *res.Text
		}
		w.ch <- clipboardReply{text: text}
	case "clipboard-result-chunk":
		var chunk struct {
			ID    string `json:"id"`
			Seq   int    `json:"seq"`
			Total int    `json:"total"`
			Data  string `json:"data"`
		}
		if json.Unmarshal(msg.Data, &chunk) != nil || chunk.ID == "" {
			return
		}
		s.clipMu.Lock()
		w := s.clipPending[chunk.ID]
		if w == nil {
			s.clipMu.Unlock()
			return
		}
		if chunk.Total <= 0 || chunk.Total > maxClipboardChunks || chunk.Seq != len(w.parts) || (w.total != 0 && w.total != chunk.Total) {
			delete(s.clipPending, chunk.ID)
			s.clipMu.Unlock()
			w.ch <- clipboardReply{err: errors.New("invalid clipboard chunk sequence from host")}
			return
		}
		w.total = chunk.Total
		w.bytes += len(chunk.Data)
		if w.bytes > input.MaxClipboardBytes {
			delete(s.clipPending, chunk.ID)
			s.clipMu.Unlock()
			w.ch <- clipboardReply{err: errors.New("remote clipboard exceeded maximum size")}
			return
		}
		w.parts = append(w.parts, chunk.Data)
		done := len(w.parts) == w.total
		var full string
		if done {
			full = strings.Join(w.parts, "")
			delete(s.clipPending, chunk.ID)
		}
		s.clipMu.Unlock()
		if done {
			w.ch <- clipboardReply{text: full}
		}
	case "mcp-fetch-file-chunk":
		var chunk struct {
			ID    string `json:"id"`
			Seq   int    `json:"seq"`
			Total int    `json:"total"`
			Data  string `json:"data"`
		}
		if json.Unmarshal(msg.Data, &chunk) != nil || chunk.ID == "" {
			return
		}
		s.fetchMu.Lock()
		w := s.fetchPending[chunk.ID]
		if w == nil {
			s.fetchMu.Unlock()
			return
		}
		if chunk.Total <= 0 || chunk.Total > maxMCPFetchChunks || chunk.Seq != w.expected || (w.total != 0 && w.total != chunk.Total) {
			delete(s.fetchPending, chunk.ID)
			s.fetchMu.Unlock()
			w.ch <- fetchFileReply{err: errors.New("invalid remote file chunk sequence")}
			return
		}
		raw, decErr := base64.StdEncoding.DecodeString(chunk.Data)
		if decErr != nil {
			delete(s.fetchPending, chunk.ID)
			s.fetchMu.Unlock()
			w.ch <- fetchFileReply{err: errors.New("invalid base64 in remote file chunk")}
			return
		}
		if w.buf.Len()+len(raw) > maxMCPDataChannelFetchBytes {
			delete(s.fetchPending, chunk.ID)
			s.fetchMu.Unlock()
			w.ch <- fetchFileReply{err: fmt.Errorf("remote file exceeded maximum %d MiB limit", maxMCPDataChannelFetchBytes>>20)}
			return
		}
		w.total = chunk.Total
		w.expected = chunk.Seq + 1
		_, _ = w.buf.Write(raw)
		select {
		case w.activity <- struct{}{}:
		default:
		}
		s.fetchMu.Unlock()
	case "mcp-fetch-file-done":
		var done struct {
			ID       string `json:"id"`
			OK       bool   `json:"ok"`
			Filename string `json:"filename"`
			Size     int64  `json:"size"`
			SHA256   string `json:"sha256"`
			MimeType string `json:"mimeType"`
			Error    string `json:"error"`
		}
		if json.Unmarshal(msg.Data, &done) != nil || done.ID == "" {
			return
		}
		s.fetchMu.Lock()
		w := s.fetchPending[done.ID]
		delete(s.fetchPending, done.ID)
		s.fetchMu.Unlock()
		if w == nil {
			return
		}
		if !done.OK {
			errMsg := strings.TrimSpace(s.redactText(done.Error))
			if errMsg == "" {
				errMsg = "remote host failed to fetch file"
			}
			w.ch <- fetchFileReply{err: errors.New(errMsg)}
			return
		}
		if w.total > 0 && w.expected != w.total {
			w.ch <- fetchFileReply{err: errors.New("remote file transfer incomplete")}
			return
		}
		data := append([]byte(nil), w.buf.Bytes()...)
		sum := sha256.Sum256(data)
		gotSHA := hex.EncodeToString(sum[:])
		if wantSHA := strings.ToLower(strings.TrimSpace(done.SHA256)); wantSHA != "" && wantSHA != gotSHA {
			w.ch <- fetchFileReply{err: errors.New("remote file SHA-256 verification failed")}
			return
		}
		w.ch <- fetchFileReply{file: FetchedFile{
			Filename: done.Filename,
			Data:     data,
			Size:     int64(len(data)),
			SHA256:   gotSHA,
			MimeType: done.MimeType,
		}}
	case "foreground-check-result":
		var res struct {
			ID        string `json:"id"`
			Sensitive bool   `json:"sensitive"`
			App       string `json:"app"`
			Category  string `json:"category"`
		}
		if json.Unmarshal(msg.Data, &res) != nil || res.ID == "" {
			return
		}
		s.rpcMu.Lock()
		ch := s.fgPending[res.ID]
		delete(s.fgPending, res.ID)
		s.rpcMu.Unlock()
		if ch != nil {
			ch <- ForegroundStatus{Supported: true, Sensitive: res.Sensitive, App: res.App, Category: res.Category}
		}
	case "displays":
		var payload struct {
			Active           string        `json:"active"`
			CanSwitchDisplay bool          `json:"canSwitchDisplay"`
			Displays         []DisplayInfo `json:"displays"`
		}
		if json.Unmarshal(msg.Data, &payload) != nil {
			return
		}
		out := DisplayListResult{
			Active:           payload.Active,
			CanSwitchDisplay: payload.CanSwitchDisplay && len(payload.Displays) > 1,
			Displays:         payload.Displays,
		}
		s.rpcMu.Lock()
		s.latestDisplays = &out
		waiters := s.displayWaiters
		s.displayWaiters = nil
		s.rpcMu.Unlock()
		for _, ch := range waiters {
			select {
			case ch <- out:
			default:
			}
		}
	case "display-result":
		var res displayResultMsg
		if json.Unmarshal(msg.Data, &res) != nil {
			return
		}
		s.rpcMu.Lock()
		waiters := s.dispResWaiters
		s.dispResWaiters = nil
		s.rpcMu.Unlock()
		for _, ch := range waiters {
			select {
			case ch <- res:
			default:
			}
		}
	case "mcp-list-windows-result":
		var res struct {
			ID      string         `json:"id"`
			OK      bool           `json:"ok"`
			Windows []RemoteWindow `json:"windows"`
			Error   string         `json:"error"`
		}
		if json.Unmarshal(msg.Data, &res) != nil || res.ID == "" {
			return
		}
		s.rpcMu.Lock()
		ch := s.listWinPend[res.ID]
		delete(s.listWinPend, res.ID)
		s.rpcMu.Unlock()
		if ch != nil {
			if !res.OK {
				ch <- listWindowsReply{err: errors.New(s.redactText(res.Error))}
			} else {
				ch <- listWindowsReply{windows: res.Windows}
			}
		}
	case "mcp-focus-window-result":
		var res struct {
			ID     string        `json:"id"`
			OK     bool          `json:"ok"`
			Window *RemoteWindow `json:"window"`
			Error  string        `json:"error"`
		}
		if json.Unmarshal(msg.Data, &res) != nil || res.ID == "" {
			return
		}
		s.rpcMu.Lock()
		ch := s.focusWinPend[res.ID]
		delete(s.focusWinPend, res.ID)
		s.rpcMu.Unlock()
		if ch != nil {
			if !res.OK {
				ch <- focusWindowReply{err: errors.New(s.redactText(res.Error))}
			} else {
				ch <- focusWindowReply{window: res.Window}
			}
		}
	case "mcp-list-files-result":
		var res struct {
			ID        string `json:"id"`
			OK        bool   `json:"ok"`
			Dir       string `json:"dir"`
			Truncated bool   `json:"truncated"`
			Error     string `json:"error"`
			Entries   []struct {
				Name    string `json:"name"`
				Path    string `json:"path"`
				IsDir   bool   `json:"isDir"`
				Size    int64  `json:"size"`
				ModTime string `json:"modTime"`
			} `json:"entries"`
		}
		if json.Unmarshal(msg.Data, &res) != nil || res.ID == "" {
			return
		}
		s.rpcMu.Lock()
		ch := s.listFilesPend[res.ID]
		delete(s.listFilesPend, res.ID)
		s.rpcMu.Unlock()
		if ch != nil {
			if !res.OK {
				ch <- listFilesReply{err: errors.New(s.redactText(res.Error))}
			} else {
				entries := make([]RemoteFileEntry, len(res.Entries))
				for i, e := range res.Entries {
					entries[i] = RemoteFileEntry{
						Name:    e.Name,
						Path:    e.Path,
						IsDir:   e.IsDir,
						Size:    e.Size,
						ModTime: e.ModTime,
					}
				}
				ch <- listFilesReply{res: FileListResult{Dir: res.Dir, Entries: entries, Truncated: res.Truncated}}
			}
		}
	}
}

func (s *WebRTCSession) redactText(text string) string {
	if s.redactor != nil {
		return s.redactor.Redact(text)
	}
	return RedactSecrets(text)
}

// Close releases remote inputs, tears down WebRTC, and notifies /disconnect.
func (s *WebRTCSession) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sessionID := s.sessionID
	s.mu.Unlock()

	if s.control != nil && s.control.ReadyState() == webrtc.DataChannelStateOpen {
		_ = s.control.SendText(`{"type":"release"}`)
	}
	s.cancel()
	s.failAllClipboards(errors.New("remote session disconnected"))
	s.failAllFetches(errors.New("remote session disconnected"))

	var closeErr error
	if s.pc != nil {
		closeErr = s.pc.Close()
	}

	if sessionID != "" {
		discCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		body, _ := json.Marshal(signaling.Disconnect{Session: sessionID})
		if req, err := http.NewRequestWithContext(discCtx, http.MethodPost, "https://"+s.target.Invite.Authority()+"/disconnect", bytes.NewReader(body)); err == nil {
			req.Header.Set("Authorization", "Bearer "+s.target.Invite.Token)
			req.Header.Set("Content-Type", "application/json")
			if resp, err := newPinnedHTTPClient(s.target.Invite, 3*time.Second).Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	return closeErr
}

func randomClipboardID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "mcp-" + hex.EncodeToString(b[:])
}

// --- RFC 6184 H.264 RTP depacketizer and rolling GOP buffer ---

var annexBStartCode = []byte{0x00, 0x00, 0x00, 0x01}

type h264GOPBuffer struct {
	mu       sync.Mutex
	notify   chan struct{}
	sps      []byte
	pps      []byte
	gop      [][]byte // completed access units starting from the latest IDR
	gopBytes int
	curAU    [][]byte // NALUs accumulating for the in-progress RTP timestamp
	curTS    uint32
	hasCurTS bool
	curIsIDR bool
	hasIDR   bool

	// FU-A reassembly state.
	fuaActive bool
	fuaBuf    []byte
	fuaSeq    uint16

	idrSeq   uint64
	frameSeq uint64
	lastAt   time.Time
}

func newH264GOPBuffer() *h264GOPBuffer {
	return &h264GOPBuffer{notify: make(chan struct{})}
}

// PushPacket consumes one H.264 RTP packet (Single NAL, STAP-A, or FU-A).
func (b *h264GOPBuffer) PushPacket(pkt *rtp.Packet) {
	if pkt == nil || len(pkt.Payload) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.hasCurTS && pkt.Timestamp != b.curTS {
		b.commitCurrentAULocked()
	}
	b.curTS = pkt.Timestamp
	b.hasCurTS = true

	payload := pkt.Payload
	nalType := payload[0] & 0x1F

	switch {
	case nalType >= 1 && nalType <= 23:
		b.resetFUALocked()
		b.pushNALULocked(payload)
	case nalType == 24: // STAP-A
		b.resetFUALocked()
		off := 1
		for off+2 <= len(payload) {
			n := int(binary.BigEndian.Uint16(payload[off : off+2]))
			off += 2
			if n == 0 || off+n > len(payload) {
				break
			}
			b.pushNALULocked(payload[off : off+n])
			off += n
		}
	case nalType == 28: // FU-A
		if len(payload) < 2 {
			b.resetFUALocked()
			return
		}
		fuIndicator := payload[0]
		fuHeader := payload[1]
		startBit := fuHeader&0x80 != 0
		endBit := fuHeader&0x40 != 0
		origType := fuHeader & 0x1F

		if startBit {
			b.fuaActive = true
			b.fuaSeq = pkt.SequenceNumber
			b.fuaBuf = append(b.fuaBuf[:0], (fuIndicator&0xE0)|origType)
			b.fuaBuf = append(b.fuaBuf, payload[2:]...)
		} else if b.fuaActive {
			if pkt.SequenceNumber != b.fuaSeq+1 {
				// Packet loss mid-fragment; discard partial NALU cleanly.
				b.resetFUALocked()
				return
			}
			b.fuaSeq = pkt.SequenceNumber
			b.fuaBuf = append(b.fuaBuf, payload[2:]...)
		} else {
			return
		}
		if endBit && b.fuaActive {
			completed := make([]byte, len(b.fuaBuf))
			copy(completed, b.fuaBuf)
			b.resetFUALocked()
			b.pushNALULocked(completed)
		}
	default:
		b.resetFUALocked()
	}

	if pkt.Marker {
		b.commitCurrentAULocked()
	}
}

func (b *h264GOPBuffer) resetFUALocked() {
	b.fuaActive = false
	b.fuaBuf = b.fuaBuf[:0]
}

func (b *h264GOPBuffer) pushNALULocked(nal []byte) {
	if len(nal) == 0 {
		return
	}
	nalType := nal[0] & 0x1F
	if nalType == 9 || nalType == 12 { // AUD / filler
		return
	}
	copied := make([]byte, len(nal))
	copy(copied, nal)

	switch nalType {
	case 7: // SPS
		b.sps = copied
	case 8: // PPS
		b.pps = copied
	case 5: // IDR slice
		b.curIsIDR = true
		b.curAU = append(b.curAU, copied)
	default:
		b.curAU = append(b.curAU, copied)
	}
}

func (b *h264GOPBuffer) commitCurrentAULocked() {
	if len(b.curAU) == 0 {
		b.curIsIDR = false
		return
	}
	var auBytes bytes.Buffer
	for _, nal := range b.curAU {
		auBytes.Write(annexBStartCode)
		auBytes.Write(nal)
	}
	frameData := auBytes.Bytes()
	isIDR := b.curIsIDR
	b.curAU = nil
	b.curIsIDR = false

	if isIDR {
		b.gop = [][]byte{frameData}
		b.gopBytes = len(frameData)
		b.hasIDR = true
		b.idrSeq++
		b.frameSeq++
		b.lastAt = time.Now()
		b.broadcastLocked()
		return
	}
	if !b.hasIDR {
		return
	}
	if len(b.gop) < maxGOPFrames && b.gopBytes+len(frameData) <= maxGOPBytes {
		b.gop = append(b.gop, frameData)
		b.gopBytes += len(frameData)
		b.frameSeq++
		b.lastAt = time.Now()
		b.broadcastLocked()
	}
}

func (b *h264GOPBuffer) broadcastLocked() {
	close(b.notify)
	b.notify = make(chan struct{})
}

func (b *h264GOPBuffer) Stats() (frames int, idrSeq, frameSeq uint64, ok bool, lastAt time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ok = b.hasIDR && len(b.sps) > 0 && len(b.pps) > 0 && len(b.gop) > 0
	return len(b.gop), b.idrSeq, b.frameSeq, ok, b.lastAt
}

func (b *h264GOPBuffer) WaitForUpdate(ctx context.Context, sinceIDR, sinceFrame uint64, needIDR bool) error {
	for {
		b.mu.Lock()
		ready := b.hasIDR && len(b.sps) > 0 && len(b.pps) > 0 && len(b.gop) > 0
		updated := ready && ((needIDR && b.idrSeq > sinceIDR) || (!needIDR && (b.idrSeq > sinceIDR || b.frameSeq > sinceFrame)))
		ch := b.notify
		b.mu.Unlock()
		if updated {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// SnapshotAnnexB returns a self-contained Annex-B H.264 stream (SPS + PPS +
// latest IDR + subsequent P-frames) suitable for FFmpeg decoding.
func (b *h264GOPBuffer) SnapshotAnnexB() ([]byte, uint64, uint64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasIDR || len(b.sps) == 0 || len(b.pps) == 0 || len(b.gop) == 0 {
		return nil, b.idrSeq, b.frameSeq, false
	}
	total := len(annexBStartCode)*2 + len(b.sps) + len(b.pps) + b.gopBytes
	out := make([]byte, 0, total)
	out = append(out, annexBStartCode...)
	out = append(out, b.sps...)
	out = append(out, annexBStartCode...)
	out = append(out, b.pps...)
	for _, au := range b.gop {
		out = append(out, au...)
	}
	return out, b.idrSeq, b.frameSeq, true
}

func clampCaptureWidth(w int) int {
	if w <= 0 {
		return defaultCaptureMaxWidth
	}
	if w < minCaptureMaxWidth {
		return minCaptureMaxWidth
	}
	if w > maxCaptureMaxWidth {
		return maxCaptureMaxWidth
	}
	return w
}

func normalizeCaptureFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "png":
		return "png"
	default:
		return "jpeg"
	}
}

func decodeAnnexBFrame(ctx context.Context, ffmpegPath string, annexB []byte, maxWidth int, format string) (CapturedFrame, error) {
	if len(annexB) == 0 {
		return CapturedFrame{}, errors.New("empty H.264 Annex-B buffer")
	}
	maxWidth = clampCaptureWidth(maxWidth)
	format = normalizeCaptureFormat(format)

	ext := "jpg"
	mimeType := "image/jpeg"
	if format == "png" {
		ext = "png"
		mimeType = "image/png"
	}

	tmp, err := os.CreateTemp("", "linzhuo-mcp-frame-*."+ext)
	if err != nil {
		return CapturedFrame{}, fmt.Errorf("create temp frame file: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	vf := fmt.Sprintf("scale='min(%d,iw)':-2:flags=lanczos", maxWidth)
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "h264", "-i", "pipe:0",
		"-vf", vf,
		"-update", "1",
	}
	if format == "jpeg" {
		args = append(args, "-q:v", "4")
	}
	args = append(args, "-y", tmpPath)

	decCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(decCtx, ffmpegPath, args...)
	cmd.Stdin = bytes.NewReader(annexB)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return CapturedFrame{}, fmt.Errorf("ffmpeg decode failed: %w (%s)", err, msg)
		}
		return CapturedFrame{}, fmt.Errorf("ffmpeg decode failed: %w", err)
	}

	imgBytes, err := os.ReadFile(tmpPath)
	if err != nil || len(imgBytes) == 0 {
		return CapturedFrame{}, errors.New("ffmpeg produced no decoded image frame")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return CapturedFrame{}, fmt.Errorf("decoded frame has invalid image header: %w", err)
	}
	return CapturedFrame{
		Data:     imgBytes,
		MimeType: mimeType,
		Width:    cfg.Width,
		Height:   cfg.Height,
		Captured: time.Now(),
	}, nil
}

// --- Coordinate and keyboard translation helpers ---

// TranslateCoordinates converts either normalized [0, 1] or pixel coordinates
// (relative to frameW x frameH) into Linzhuo normalized [0, 1] coordinates.
func TranslateCoordinates(x, y float64, space string, frameW, frameH int) (float64, float64, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return 0, 0, errors.New("coordinates must be finite numbers")
	}
	if x < 0 || y < 0 {
		return 0, 0, errors.New("coordinates must be non-negative")
	}
	mode := strings.ToLower(strings.TrimSpace(space))
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "normalized":
		if x > 1 || y > 1 {
			return 0, 0, errors.New("normalized coordinates must be within [0, 1]")
		}
		return x, y, nil
	case "pixels":
		if frameW <= 0 || frameH <= 0 {
			return 0, 0, errors.New("pixel coordinates require a captured screen frame first; call capture_screen or pass normalized [0, 1] coordinates")
		}
		return clampUnit(x / float64(frameW)), clampUnit(y / float64(frameH)), nil
	case "auto":
		if x <= 1 && y <= 1 {
			return x, y, nil
		}
		if frameW <= 0 || frameH <= 0 {
			return 0, 0, errors.New("pixel coordinates (>1) require known frame dimensions; call capture_screen first or pass normalized [0, 1] coordinates")
		}
		return clampUnit(x / float64(frameW)), clampUnit(y / float64(frameH)), nil
	default:
		return 0, 0, fmt.Errorf("invalid coordinate_space %q (expected auto, normalized, or pixels)", space)
	}
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// KeyStroke describes a single physical key code and whether ShiftLeft is needed.
type KeyStroke struct {
	Code  string
	Shift bool
}

var keyNameAliases = map[string]string{
	"escape": "Escape", "esc": "Escape",
	"enter": "Enter", "return": "Enter",
	"tab":   "Tab",
	"space": "Space", "spacebar": "Space",
	"backspace": "Backspace", "bs": "Backspace",
	"delete": "Delete", "del": "Delete",
	"insert": "Insert", "ins": "Insert",
	"home": "Home", "end": "End",
	"pageup": "PageUp", "pgup": "PageUp",
	"pagedown": "PageDown", "pgdn": "PageDown",
	"up": "ArrowUp", "arrowup": "ArrowUp",
	"down": "ArrowDown", "arrowdown": "ArrowDown",
	"left": "ArrowLeft", "arrowleft": "ArrowLeft",
	"right": "ArrowRight", "arrowright": "ArrowRight",
	"ctrl": "ControlLeft", "control": "ControlLeft", "lctrl": "ControlLeft", "controlleft": "ControlLeft",
	"rctrl": "ControlRight", "controlright": "ControlRight",
	"alt": "AltLeft", "option": "AltLeft", "lalt": "AltLeft", "altleft": "AltLeft",
	"ralt": "AltRight", "altright": "AltRight", "altgr": "AltRight",
	"shift": "ShiftLeft", "lshift": "ShiftLeft", "shiftleft": "ShiftLeft",
	"rshift": "ShiftRight", "shiftright": "ShiftRight",
	"meta": "MetaLeft", "win": "MetaLeft", "windows": "MetaLeft", "super": "MetaLeft", "cmd": "MetaLeft", "command": "MetaLeft", "lmeta": "MetaLeft", "metaleft": "MetaLeft",
	"rmeta": "MetaRight", "rwin": "MetaRight", "rcmd": "MetaRight", "metaright": "MetaRight",
	"capslock": "CapsLock", "caps": "CapsLock",
	"numlock": "NumLock", "scrolllock": "ScrollLock",
	"printscreen": "PrintScreen", "prtsc": "PrintScreen",
	"pause":       "Pause",
	"contextmenu": "ContextMenu", "menu": "ContextMenu",
	"minus": "Minus", "equal": "Equal", "equals": "Equal",
	"bracketleft": "BracketLeft", "bracketright": "BracketRight",
	"backslash": "Backslash", "semicolon": "Semicolon",
	"quote": "Quote", "backquote": "Backquote",
	"comma": "Comma", "period": "Period", "slash": "Slash",
	"numpadenter": "NumpadEnter", "numpadadd": "NumpadAdd", "numpadsubtract": "NumpadSubtract",
	"numpadmultiply": "NumpadMultiply", "numpaddivide": "NumpadDivide", "numpaddecimal": "NumpadDecimal",
	"numpad0": "Numpad0", "numpad1": "Numpad1", "numpad2": "Numpad2", "numpad3": "Numpad3", "numpad4": "Numpad4",
	"numpad5": "Numpad5", "numpad6": "Numpad6", "numpad7": "Numpad7", "numpad8": "Numpad8", "numpad9": "Numpad9",
	"f1": "F1", "f2": "F2", "f3": "F3", "f4": "F4", "f5": "F5", "f6": "F6",
	"f7": "F7", "f8": "F8", "f9": "F9", "f10": "F10", "f11": "F11", "f12": "F12",
	"f13": "F13", "f14": "F14", "f15": "F15", "f16": "F16", "f17": "F17", "f18": "F18",
	"f19": "F19", "f20": "F20", "f21": "F21", "f22": "F22", "f23": "F23", "f24": "F24",
}

var asciiKeyMap = map[rune]KeyStroke{
	' ':  {Code: "Space"},
	'\t': {Code: "Tab"},
	'\n': {Code: "Enter"},
	'\r': {Code: "Enter"},
	'-':  {Code: "Minus"},
	'_':  {Code: "Minus", Shift: true},
	'=':  {Code: "Equal"},
	'+':  {Code: "Equal", Shift: true},
	'[':  {Code: "BracketLeft"},
	'{':  {Code: "BracketLeft", Shift: true},
	']':  {Code: "BracketRight"},
	'}':  {Code: "BracketRight", Shift: true},
	'\\': {Code: "Backslash"},
	'|':  {Code: "Backslash", Shift: true},
	';':  {Code: "Semicolon"},
	':':  {Code: "Semicolon", Shift: true},
	'\'': {Code: "Quote"},
	'"':  {Code: "Quote", Shift: true},
	'`':  {Code: "Backquote"},
	'~':  {Code: "Backquote", Shift: true},
	',':  {Code: "Comma"},
	'<':  {Code: "Comma", Shift: true},
	'.':  {Code: "Period"},
	'>':  {Code: "Period", Shift: true},
	'/':  {Code: "Slash"},
	'?':  {Code: "Slash", Shift: true},
	'!':  {Code: "Digit1", Shift: true},
	'@':  {Code: "Digit2", Shift: true},
	'#':  {Code: "Digit3", Shift: true},
	'$':  {Code: "Digit4", Shift: true},
	'%':  {Code: "Digit5", Shift: true},
	'^':  {Code: "Digit6", Shift: true},
	'&':  {Code: "Digit7", Shift: true},
	'*':  {Code: "Digit8", Shift: true},
	'(':  {Code: "Digit9", Shift: true},
	')':  {Code: "Digit0", Shift: true},
}

// CharToKeyStroke maps a single US-QWERTY ASCII rune to a Linzhuo physical key
// code and Shift state. Returns ok=false for non-ASCII or unsupported runes.
func CharToKeyStroke(r rune) (KeyStroke, bool) {
	if r >= 'a' && r <= 'z' {
		return KeyStroke{Code: fmt.Sprintf("Key%c", r-'a'+'A')}, true
	}
	if r >= 'A' && r <= 'Z' {
		return KeyStroke{Code: fmt.Sprintf("Key%c", r), Shift: true}, true
	}
	if r >= '0' && r <= '9' {
		return KeyStroke{Code: fmt.Sprintf("Digit%c", r)}, true
	}
	st, ok := asciiKeyMap[r]
	return st, ok
}

// ResolveKeyCode translates human-friendly key names (e.g. "Enter", "Ctrl",
// "Win", "ArrowUp", "a", "F5") or W3C KeyboardEvent.code strings ("KeyA",
// "ControlLeft") into Linzhuo's DataChannel key code.
func ResolveKeyCode(name string) (KeyStroke, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return KeyStroke{}, false
	}
	lower := strings.ToLower(trimmed)
	if code, ok := keyNameAliases[lower]; ok {
		return KeyStroke{Code: code}, true
	}
	// Accept W3C KeyA..KeyZ and Digit0..Digit9 directly.
	if len(trimmed) == 4 && strings.EqualFold(trimmed[:3], "key") {
		c := trimmed[3]
		if c >= 'a' && c <= 'z' {
			c = c - 'a' + 'A'
		}
		if c >= 'A' && c <= 'Z' {
			return KeyStroke{Code: fmt.Sprintf("Key%c", c)}, true
		}
	}
	if len(trimmed) == 6 && strings.EqualFold(trimmed[:5], "digit") && trimmed[5] >= '0' && trimmed[5] <= '9' {
		return KeyStroke{Code: "Digit" + string(trimmed[5])}, true
	}
	runes := []rune(trimmed)
	if len(runes) == 1 {
		r := runes[0]
		// For standalone key names like "C" in a hotkey, avoid implicit Shift
		// unless it's a shifted symbol; treat single letters as unshifted key codes.
		if r >= 'A' && r <= 'Z' {
			return KeyStroke{Code: fmt.Sprintf("Key%c", r)}, true
		}
		return CharToKeyStroke(r)
	}
	return KeyStroke{}, false
}

// ParseHotkeyCombo converts either an explicit key list (["Ctrl", "Shift", "T"])
// or a "+"-delimited combo string ("Ctrl+Shift+T") into Linzhuo physical key codes.
func ParseHotkeyCombo(combo string, keys []string) ([]string, error) {
	raw := keys
	if len(raw) == 0 && strings.TrimSpace(combo) != "" {
		parts := strings.Split(combo, "+")
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				raw = append(raw, s)
			}
		}
	}
	if len(raw) == 0 {
		return nil, errors.New("hotkey requires non-empty keys array or '+'-delimited key string")
	}
	if len(raw) > 8 {
		return nil, errors.New("hotkey cannot contain more than 8 simultaneous keys")
	}
	codes := make([]string, 0, len(raw))
	for _, token := range raw {
		stroke, ok := ResolveKeyCode(token)
		if !ok {
			return nil, fmt.Errorf("unsupported key %q in hotkey", token)
		}
		codes = append(codes, stroke.Code)
	}
	return codes, nil
}
