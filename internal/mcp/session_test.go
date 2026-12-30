package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type fakeSession struct {
	mu            sync.Mutex
	device        PublicDevice
	caps          Capabilities
	frameW        int
	frameH        int
	events        []input.Event
	releases      int
	clipboardText string
	writtenClip   []string
	sentFiles     []SendFileResult
	fetchFile     FetchedFile
	fetchErr      error
	sendFileErr   error
	closed        bool
}

func newFakeSession(dev PublicDevice) *fakeSession {
	return &fakeSession{
		device: dev,
		caps:   Capabilities{Clipboard: true, PositionedWheel: true, HostOS: "windows", ForegroundGuard: true, MCPFiles: true},
		frameW: 1280,
		frameH: 720,
		fetchFile: FetchedFile{
			Filename: "remote-note.txt",
			Data:     []byte("fetched remote content"),
			Size:     int64(len("fetched remote content")),
			MimeType: "text/plain",
		},
	}
}

func (f *fakeSession) Device() PublicDevice {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.device
	d.State = "connected"
	return d
}

func (f *fakeSession) Capabilities() Capabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.caps
}

func (f *fakeSession) FrameSize() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.frameW, f.frameH
}

func (f *fakeSession) CaptureFrame(_ context.Context, maxWidth int, format string) (CapturedFrame, error) {
	f.mu.Lock()
	w, h := f.frameW, f.frameH
	f.mu.Unlock()
	if maxWidth > 0 && maxWidth < w {
		h = (h * maxWidth) / w
		w = maxWidth
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 40, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	mimeType := "image/jpeg"
	if format == "png" {
		mimeType = "image/png"
		if err := png.Encode(&buf, img); err != nil {
			return CapturedFrame{}, err
		}
	} else {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
			return CapturedFrame{}, err
		}
	}
	return CapturedFrame{
		Data:     buf.Bytes(),
		MimeType: mimeType,
		Width:    w,
		Height:   h,
		Captured: time.Now(),
	}, nil
}

func (f *fakeSession) SendInput(_ context.Context, ev input.Event) error {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) ReleaseAll(_ context.Context) error {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) ClipboardRead(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboardText, nil
}

func (f *fakeSession) ClipboardWrite(_ context.Context, text string) error {
	f.mu.Lock()
	f.clipboardText = text
	f.writtenClip = append(f.writtenClip, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) SendFile(_ context.Context, filename, localPath string, size int64) (SendFileResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendFileErr != nil {
		return SendFileResult{}, f.sendFileErr
	}
	raw, err := os.ReadFile(localPath)
	if err != nil {
		return SendFileResult{}, err
	}
	sum := sha256.Sum256(raw)
	res := SendFileResult{
		Filename:  filename,
		Size:      size,
		SHA256:    hex.EncodeToString(sum[:]),
		RemoteDir: "Downloads/Linzhuo",
	}
	f.sentFiles = append(f.sentFiles, res)
	return res, nil
}

func (f *fakeSession) FetchFile(_ context.Context, _ string) (FetchedFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fetchErr != nil {
		return FetchedFile{}, f.fetchErr
	}
	out := f.fetchFile
	out.Data = append([]byte(nil), f.fetchFile.Data...)
	if out.SHA256 == "" {
		sum := sha256.Sum256(out.Data)
		out.SHA256 = hex.EncodeToString(sum[:])
	}
	out.Size = int64(len(out.Data))
	return out, nil
}

func (f *fakeSession) Close(_ context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) snapshotEvents() []input.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]input.Event, len(f.events))
	copy(out, f.events)
	return out
}

func (f *fakeSession) releaseCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releases
}

func (f *fakeSession) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func TestCaptureMouseKeyboardClipboardTools(t *testing.T) {
	srv, err := NewServer(ServerConfig{
		MonitorAddr: "127.0.0.1:0",
		Resolver:    &DeviceResolver{Redactor: NewSecretRedactor()},
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	fake := newFakeSession(PublicDevice{ID: "112233445566", Name: "DevBox", Address: "192.168.1.9:48731", Paired: true})
	srv.AttachSession(fake)

	// 1. capture_screen returns valid MCP image block + dimension metadata block.
	res, _ := srv.CallTool(context.Background(), "capture_screen", json.RawMessage(`{"max_width":640,"format":"png"}`))
	if res.IsError || len(res.Content) != 2 {
		t.Fatalf("unexpected capture_screen result: %+v", res)
	}
	if res.Content[0].Type != "image" || res.Content[0].MimeType != "image/png" {
		t.Fatalf("expected PNG image block, got: type=%q mime=%q", res.Content[0].Type, res.Content[0].MimeType)
	}
	rawImg, err := base64.StdEncoding.DecodeString(res.Content[0].Data)
	if err != nil {
		t.Fatalf("invalid base64 image: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(rawImg))
	if err != nil || format != "png" || cfg.Width != 640 || cfg.Height != 360 {
		t.Fatalf("decoded image mismatch: format=%q %dx%d err=%v", format, cfg.Width, cfg.Height, err)
	}
	if !strings.Contains(res.Content[1].Text, `"width": 640`) || !strings.Contains(res.Content[1].Text, `"height": 360`) {
		t.Errorf("capture_screen metadata missing dimensions:\n%s", res.Content[1].Text)
	}

	// 2. mouse_action with pixel coordinates relative to latest frame (640x360) -> (320, 180) == (0.5, 0.5).
	res, _ = srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"click","x":320,"y":180}`))
	if res.IsError {
		t.Fatalf("mouse_action click failed: %s", res.Content[0].Text)
	}
	events := fake.snapshotEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 events for click (move, down, up), got %d: %+v", len(events), events)
	}
	if events[1].Type != "button" || events[1].Button != 0 || !events[1].Down || math.Abs(events[1].X-0.5) > 1e-6 || math.Abs(events[1].Y-0.5) > 1e-6 {
		t.Errorf("unexpected click button-down event: %+v", events[1])
	}
	if events[2].Type != "button" || events[2].Down {
		t.Errorf("unexpected click button-up event: %+v", events[2])
	}

	// Verify right_click, double_click, drag, and scroll.
	fake.mu.Lock()
	fake.events = nil
	fake.mu.Unlock()
	if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"right_click","x":0.25,"y":0.75}`)); r.IsError {
		t.Fatalf("right_click failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"double_click","x":0.1,"y":0.2}`)); r.IsError {
		t.Fatalf("double_click failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"drag","x":0.1,"y":0.1,"end_x":0.9,"end_y":0.9}`)); r.IsError {
		t.Fatalf("drag failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(context.Background(), "mouse_action", json.RawMessage(`{"action":"scroll","x":0.5,"y":0.5,"delta_y":240}`)); r.IsError {
		t.Fatalf("scroll failed: %s", r.Content[0].Text)
	}
	allMouse := fake.snapshotEvents()
	var hasRight, hasWheel bool
	for _, ev := range allMouse {
		if ev.Type == "button" && ev.Button == 2 && ev.Down {
			hasRight = true
		}
		if ev.Type == "wheel" && ev.DeltaY == 240 && ev.X == 0.5 && ev.Y == 0.5 {
			hasWheel = true
		}
	}
	if !hasRight || !hasWheel {
		t.Errorf("expected right_click and wheel events, got hasRight=%v hasWheel=%v", hasRight, hasWheel)
	}

	// 3. Verify EncodeControlEvent emits explicit x=0, y=0 for Linzhuo host positionedEvent.
	wire, err := EncodeControlEvent(input.Event{Type: "button", Button: 0, X: 0, Y: 0, Down: true}, 42)
	if err != nil {
		t.Fatal(err)
	}
	wireStr := string(wire)
	if !strings.Contains(wireStr, `"x":0`) || !strings.Contains(wireStr, `"y":0`) || !strings.Contains(wireStr, `"seq":42`) || !strings.Contains(wireStr, `"down":true`) {
		t.Errorf("EncodeControlEvent omitted zero fields: %s", wireStr)
	}

	// 4. keyboard_action: press_key, hotkey, ASCII type_text, and Unicode type_text (clipboard fallback).
	fake.mu.Lock()
	fake.events = nil
	fake.mu.Unlock()
	if r, _ := srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"press_key","key":"Enter"}`)); r.IsError {
		t.Fatalf("press_key failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"hotkey","keys":["Ctrl","Shift","T"]}`)); r.IsError {
		t.Fatalf("hotkey failed: %s", r.Content[0].Text)
	}
	if r, _ := srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"type_text","text":"Hi!"}`)); r.IsError {
		t.Fatalf("type_text ASCII failed: %s", r.Content[0].Text)
	}
	kbEvents := fake.snapshotEvents()
	// Check hotkey order: ControlLeft down, ShiftLeft down, KeyT down, KeyT up, ShiftLeft up, ControlLeft up.
	if len(kbEvents) < 8 {
		t.Fatalf("expected >=8 keyboard events, got %d: %+v", len(kbEvents), kbEvents)
	}
	if kbEvents[0].Code != "Enter" || !kbEvents[0].Down || kbEvents[1].Code != "Enter" || kbEvents[1].Down {
		t.Errorf("unexpected Enter events: %+v", kbEvents[:2])
	}
	if kbEvents[2].Code != "ControlLeft" || !kbEvents[2].Down ||
		kbEvents[3].Code != "ShiftLeft" || !kbEvents[3].Down ||
		kbEvents[4].Code != "KeyT" || !kbEvents[4].Down ||
		kbEvents[5].Code != "KeyT" || kbEvents[5].Down ||
		kbEvents[6].Code != "ShiftLeft" || kbEvents[6].Down ||
		kbEvents[7].Code != "ControlLeft" || kbEvents[7].Down {
		t.Errorf("unexpected hotkey sequence: %+v", kbEvents[2:8])
	}

	// Non-ASCII text automatically uses Linzhuo clipboard-paste when clipboard capability is present.
	res, _ = srv.CallTool(context.Background(), "keyboard_action", json.RawMessage(`{"action":"type_text","text":"你好，邻桌"}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, "clipboard_paste") {
		t.Fatalf("expected non-ASCII type_text to use clipboard_paste, got: %+v", res)
	}
	if fake.clipboardText != "你好，邻桌" {
		t.Errorf("expected remote clipboard text to match Unicode input, got %q", fake.clipboardText)
	}

	// 5. send_file & fetch_file with atomic non-overwriting local saves.
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "upload.txt")
	if err := os.WriteFile(srcFile, []byte("hello remote"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendArgs, _ := json.Marshal(map[string]any{"local_path": srcFile})
	res, _ = srv.CallTool(context.Background(), "send_file", sendArgs)
	if res.IsError || !strings.Contains(res.Content[0].Text, `"filename": "upload.txt"`) {
		t.Fatalf("send_file failed: %+v", res)
	}

	outDir := t.TempDir()
	fetchArgs, _ := json.Marshal(map[string]any{"remote_path": "latest-download", "local_dir": outDir})
	res1, _ := srv.CallTool(context.Background(), "fetch_file", fetchArgs)
	if res1.IsError {
		t.Fatalf("first fetch_file failed: %s", res1.Content[0].Text)
	}
	res2, _ := srv.CallTool(context.Background(), "fetch_file", fetchArgs)
	if res2.IsError {
		t.Fatalf("second fetch_file failed: %s", res2.Content[0].Text)
	}
	var m1, m2 map[string]any
	_ = json.Unmarshal([]byte(res1.Content[0].Text), &m1)
	_ = json.Unmarshal([]byte(res2.Content[0].Text), &m2)
	if m1["filename"] != "remote-note.txt" || m2["filename"] != "remote-note (2).txt" {
		t.Fatalf("expected unique non-overwriting filenames, got %v and %v", m1["filename"], m2["filename"])
	}
	gotBody, err := os.ReadFile(m2["saved_path"].(string))
	if err != nil || string(gotBody) != "fetched remote content" {
		t.Fatalf("fetched file content mismatch: %q err=%v", string(gotBody), err)
	}
}

func TestH264GOPBufferAndFFmpegDecode(t *testing.T) {
	// 1. Unit test RFC 6184 Single NAL, STAP-A, FU-A reassembly and seq-gap recovery.
	buf := newH264GOPBuffer()
	sps := []byte{0x67, 0x42, 0xE0, 0x1E, 0xAA}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x65}, bytes.Repeat([]byte{0x5A}, 30)...)

	// Pack SPS+PPS into a STAP-A packet.
	var stapA bytes.Buffer
	stapA.WriteByte(24) // STAP-A
	_ = binary.Write(&stapA, binary.BigEndian, uint16(len(sps)))
	stapA.Write(sps)
	_ = binary.Write(&stapA, binary.BigEndian, uint16(len(pps)))
	stapA.Write(pps)
	buf.PushPacket(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1, Timestamp: 1000}, Payload: stapA.Bytes()})

	// Split IDR into 2 FU-A fragments.
	fuIndicator := (idr[0] & 0xE0) | 28
	nalType := idr[0] & 0x1F
	body := idr[1:]
	mid := len(body) / 2
	frag1 := append([]byte{fuIndicator, 0x80 | nalType}, body[:mid]...)
	frag2 := append([]byte{fuIndicator, 0x40 | nalType}, body[mid:]...)
	buf.PushPacket(&rtp.Packet{Header: rtp.Header{SequenceNumber: 2, Timestamp: 1000}, Payload: frag1})
	buf.PushPacket(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3, Timestamp: 1000, Marker: true}, Payload: frag2})

	annexB, idrSeq, frameSeq, ok := buf.SnapshotAnnexB()
	if !ok || idrSeq != 1 || frameSeq != 1 {
		t.Fatalf("SnapshotAnnexB failed: ok=%v idrSeq=%d frameSeq=%d", ok, idrSeq, frameSeq)
	}
	wantAnnexB := bytes.Join([][]byte{sps, pps, idr}, annexBStartCode)
	wantAnnexB = append(append([]byte{}, annexBStartCode...), wantAnnexB...)
	if !bytes.Equal(annexB, wantAnnexB) {
		t.Fatalf("reassembled Annex-B mismatch: got %d bytes, want %d bytes", len(annexB), len(wantAnnexB))
	}

	// Simulate dropped FU-A packet mid-fragment (seq gap 10 -> 12): must NOT corrupt GOP.
	buf.PushPacket(&rtp.Packet{Header: rtp.Header{SequenceNumber: 10, Timestamp: 4000}, Payload: []byte{0x41&0xE0 | 28, 0x81, 0x11, 0x22}})
	buf.PushPacket(&rtp.Packet{Header: rtp.Header{SequenceNumber: 12, Timestamp: 4000, Marker: true}, Payload: []byte{0x41&0xE0 | 28, 0x41, 0x33, 0x44}})
	_, _, frameSeqAfterGap, _ := buf.SnapshotAnnexB()
	if frameSeqAfterGap != 1 {
		t.Errorf("corrupted FU-A with seq gap should have been discarded, frameSeq=%d", frameSeqAfterGap)
	}

	// 2. End-to-end FFmpeg decode test if ffmpeg is installed locally.
	ffmpegPath, err := ResolveFFmpegPath("")
	if err != nil {
		t.Skipf("ffmpeg unavailable, skipping real H.264 decode check: %v", err)
	}
	genCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	genCmd := exec.CommandContext(genCtx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc=duration=0.1:size=640x360:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-profile:v", "baseline",
		"-frames:v", "1", "-f", "h264", "pipe:1",
	)
	h264Raw, err := genCmd.Output()
	if err != nil || len(h264Raw) == 0 {
		t.Skipf("libx264 test stream generation unavailable: %v", err)
	}

	// Parse Annex-B NALUs and feed them through h264GOPBuffer as RFC 6184 RTP packets.
	realBuf := newH264GOPBuffer()
	nals := splitAnnexBNALUs(h264Raw)
	var seq uint16 = 100
	for i, nal := range nals {
		isLast := i == len(nals)-1
		if len(nal) <= 1000 {
			realBuf.PushPacket(&rtp.Packet{
				Header:  rtp.Header{SequenceNumber: seq, Timestamp: 9000, Marker: isLast},
				Payload: nal,
			})
			seq++
			continue
		}
		// Fragment larger NALU via FU-A to exercise real keyframe fragmentation.
		fuInd := (nal[0] & 0xE0) | 28
		nType := nal[0] & 0x1F
		rem := nal[1:]
		first := true
		for len(rem) > 0 {
			chunk := min(len(rem), 900)
			lastFrag := chunk == len(rem)
			hdr := nType
			if first {
				hdr |= 0x80
			}
			if lastFrag {
				hdr |= 0x40
			}
			pktPayload := make([]byte, 2+chunk)
			pktPayload[0] = fuInd
			pktPayload[1] = hdr
			copy(pktPayload[2:], rem[:chunk])
			realBuf.PushPacket(&rtp.Packet{
				Header:  rtp.Header{SequenceNumber: seq, Timestamp: 9000, Marker: isLast && lastFrag},
				Payload: pktPayload,
			})
			seq++
			rem = rem[chunk:]
			first = false
		}
	}

	snapAnnexB, _, _, ok := realBuf.SnapshotAnnexB()
	if !ok {
		t.Fatalf("realBuf did not assemble decodable Annex-B GOP from %d NALUs", len(nals))
	}
	frame, err := decodeAnnexBFrame(context.Background(), ffmpegPath, snapAnnexB, 480, "jpeg")
	if err != nil {
		t.Fatalf("decodeAnnexBFrame failed: %v", err)
	}
	if frame.MimeType != "image/jpeg" || frame.Width != 480 || frame.Height != 270 || len(frame.Data) < 500 {
		t.Fatalf("unexpected decoded JPEG frame: mime=%q %dx%d bytes=%d", frame.MimeType, frame.Width, frame.Height, len(frame.Data))
	}
}

func splitAnnexBNALUs(data []byte) [][]byte {
	var out [][]byte
	i := 0
	for i < len(data) {
		start := -1
		startLen := 0
		for j := i; j+3 < len(data); j++ {
			if data[j] == 0 && data[j+1] == 0 && data[j+2] == 1 {
				start, startLen = j, 3
				break
			}
			if j+3 < len(data) && data[j] == 0 && data[j+1] == 0 && data[j+2] == 0 && data[j+3] == 1 {
				start, startLen = j, 4
				break
			}
		}
		if start < 0 {
			break
		}
		nalStart := start + startLen
		next := len(data)
		for j := nalStart; j+2 < len(data); j++ {
			if data[j] == 0 && data[j+1] == 0 && (data[j+2] == 1 || (j+3 < len(data) && data[j+2] == 0 && data[j+3] == 1)) {
				next = j
				break
			}
		}
		if nalStart < next {
			out = append(out, data[nalStart:next])
		}
		i = next
	}
	return out
}

// TestWebRTCLoopbackSignalingAndControlChannel verifies DialWebRTCSession
// end-to-end against a real TLS 1.3 fingerprint-pinned /connect & /disconnect
// host peer over loopback WebRTC DataChannel.
func TestWebRTCLoopbackSignalingAndControlChannel(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().(*net.TCPAddr).AddrPort()
	invite, cert, err := pairing.New(addr)
	if err != nil {
		t.Fatal(err)
	}

	gotEvents := make(chan string, 16)
	disconnected := make(chan string, 1)
	var hostPC *webrtc.PeerConnection
	var hostPCMu sync.Mutex

	mux := http.NewServeMux()
	mux.HandleFunc("POST /connect", func(w http.ResponseWriter, r *http.Request) {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(invite.Token)) != 1 {
			signaling.Error(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req signaling.Offer
		if err := signaling.ReadJSON(w, r, &req); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		se := webrtc.SettingEngine{}
		se.SetIncludeLoopbackCandidate(true)
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		me := &webrtc.MediaEngine{}
		_ = me.RegisterDefaultCodecs()
		api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se))
		pc, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		hostPCMu.Lock()
		hostPC = pc
		hostPCMu.Unlock()

		pc.OnDataChannel(func(dc *webrtc.DataChannel) {
			if dc.Label() != "control" {
				return
			}
			dc.OnOpen(func() {
				_ = dc.SendText(`{"type":"capabilities","clipboard":true,"positionedWheel":true,"hostOS":"windows"}`)
				_ = dc.SendText(`{"type":"stream","width":1920,"height":1080,"fps":30}`)
			})
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				if !msg.IsString {
					return
				}
				raw := string(msg.Data)
				var hdr struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Text string `json:"text"`
				}
				_ = json.Unmarshal(msg.Data, &hdr)
				switch hdr.Type {
				case "clipboard-read":
					reply, _ := json.Marshal(map[string]any{"type": "clipboard-result", "id": hdr.ID, "text": "loopback-clip-value"})
					_ = dc.SendText(string(reply))
				case "clipboard-paste":
					reply, _ := json.Marshal(map[string]any{"type": "clipboard-result", "id": hdr.ID})
					_ = dc.SendText(string(reply))
					gotEvents <- raw
				case "mcp-fetch-file":
					data := []byte("loopback-fetched-file-bytes")
					sum := sha256.Sum256(data)
					chunk, _ := json.Marshal(map[string]any{
						"type": "mcp-fetch-file-chunk", "id": hdr.ID, "seq": 0, "total": 1,
						"data": base64.StdEncoding.EncodeToString(data),
					})
					done, _ := json.Marshal(map[string]any{
						"type": "mcp-fetch-file-done", "id": hdr.ID, "ok": true,
						"filename": "loop.txt", "size": len(data), "sha256": hex.EncodeToString(sum[:]), "mimeType": "text/plain",
					})
					_ = dc.SendText(string(chunk))
					_ = dc.SendText(string(done))
				default:
					gotEvents <- raw
				}
			})
		})

		if err := pc.SetRemoteDescription(req.Offer); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		ans, err := pc.CreateAnswer(nil)
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		gathered := webrtc.GatheringCompletePromise(pc)
		if err := pc.SetLocalDescription(ans); err != nil {
			signaling.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		<-gathered
		signaling.JSON(w, http.StatusOK, signaling.Answer{Session: "sess-loopback-1", Answer: *pc.LocalDescription()})
	})
	mux.HandleFunc("POST /files/upload", func(w http.ResponseWriter, r *http.Request) {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(invite.Token)) != 1 {
			signaling.Error(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		body, _ := io.ReadAll(r.Body)
		signaling.JSON(w, http.StatusOK, transfer.Result{Name: name, Size: int64(len(body))})
	})
	mux.HandleFunc("POST /disconnect", func(w http.ResponseWriter, r *http.Request) {
		var req signaling.Disconnect
		_ = signaling.ReadJSON(w, r, &req)
		select {
		case disconnected <- req.Session:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})

	httpSrv := signaling.Server(mux)
	httpSrv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	go func() { _ = httpSrv.ServeTLS(listener, "", "") }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		hostPCMu.Lock()
		pc := hostPC
		hostPCMu.Unlock()
		if pc != nil {
			_ = pc.Close()
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	target := ResolvedTarget{
		Public: PublicDevice{
			ID:      SafeDeviceID(invite.Fingerprint),
			Name:    "Loopback-Host",
			Address: invite.Authority(),
			Paired:  true,
			State:   "ready",
		},
		Invite: invite,
	}

	sess, err := DialWebRTCSession(ctx, target, "balanced", WebRTCDialerConfig{Redactor: NewSecretRedactor()})
	if err != nil {
		t.Fatalf("DialWebRTCSession failed: %v", err)
	}

	// Verify capabilities & stream dimensions were received on DataChannel open.
	if !sess.Capabilities().Clipboard {
		t.Errorf("expected Clipboard capability=true from loopback host")
	}
	if w, h := sess.FrameSize(); w != 1920 || h != 1080 {
		t.Errorf("FrameSize() = %dx%d, want 1920x1080", w, h)
	}

	// Verify input event transmission over real WebRTC DataChannel.
	if err := sess.SendInput(ctx, input.Event{Type: "move", X: 0.25, Y: 0.75}); err != nil {
		t.Fatalf("SendInput move failed: %v", err)
	}
	select {
	case ev := <-gotEvents:
		if !strings.Contains(ev, `"type":"move"`) || !strings.Contains(ev, `"x":0.25`) {
			t.Errorf("unexpected move DataChannel payload: %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for move event on loopback host")
	}

	// Verify clipboard_read and clipboard_write over real DataChannel.
	clip, err := sess.ClipboardRead(ctx)
	if err != nil || clip != "loopback-clip-value" {
		t.Fatalf("ClipboardRead = (%q, %v), want loopback-clip-value", clip, err)
	}
	if err := sess.ClipboardWrite(ctx, "hello-loopback"); err != nil {
		t.Fatalf("ClipboardWrite failed: %v", err)
	}
	select {
	case ev := <-gotEvents:
		if !strings.Contains(ev, `"type":"clipboard-paste"`) || !strings.Contains(ev, "hello-loopback") {
			t.Errorf("unexpected clipboard-paste payload: %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for clipboard-paste event")
	}

	// Verify direct SendFile and FetchFile over loopback TLS /files/upload + WebRTC DataChannel.
	directSrc := filepath.Join(t.TempDir(), "direct.txt")
	if err := os.WriteFile(directSrc, []byte("direct-upload-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendRes, err := sess.SendFile(ctx, "direct.txt", directSrc, int64(len("direct-upload-bytes")))
	if err != nil || sendRes.Filename != "direct.txt" || sendRes.Size != int64(len("direct-upload-bytes")) {
		t.Fatalf("direct SendFile failed: res=%+v err=%v", sendRes, err)
	}
	fetched, err := sess.FetchFile(ctx, "latest-download")
	if err != nil || fetched.Filename != "loop.txt" || string(fetched.Data) != "loopback-fetched-file-bytes" {
		t.Fatalf("direct FetchFile failed: res=%+v err=%v", fetched, err)
	}

	// Verify Close sends release and calls /disconnect with the negotiated session ID.
	if err := sess.Close(ctx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	select {
	case sid := <-disconnected:
		if sid != "sess-loopback-1" {
			t.Errorf("/disconnect session=%q, want sess-loopback-1", sid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for /disconnect notification")
	}
}

func TestSplitUTF8ClipboardChunksAndKeyMapping(t *testing.T) {
	// Ensure chunk splitting never breaks multi-byte UTF-8 runes and reassembles identically.
	sample := strings.Repeat("邻桌Linzhuo\"\\\n", 400)
	chunks := splitUTF8ClipboardChunks(sample, 128)
	if len(chunks) < 10 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	if strings.Join(chunks, "") != sample {
		t.Fatalf("reassembled clipboard chunks did not match original text")
	}

	// Verify representative key alias & hotkey mappings.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"Enter", "Enter"},
		{"Return", "Enter"},
		{"Esc", "Escape"},
		{"Ctrl", "ControlLeft"},
		{"Win", "MetaLeft"},
		{"Cmd", "MetaLeft"},
		{"ArrowUp", "ArrowUp"},
		{"f12", "F12"},
		{"a", "KeyA"},
		{"KeyZ", "KeyZ"},
		{"5", "Digit5"},
	} {
		st, ok := ResolveKeyCode(tc.in)
		if !ok || st.Code != tc.want {
			t.Errorf("ResolveKeyCode(%q) = (%+v, %v), want code %q", tc.in, st, ok, tc.want)
		}
	}

	combo, err := ParseHotkeyCombo("Ctrl+Alt+Delete", nil)
	if err != nil {
		t.Fatalf("ParseHotkeyCombo failed: %v", err)
	}
	if strings.Join(combo, "+") != "ControlLeft+AltLeft+Delete" {
		t.Errorf("ParseHotkeyCombo = %v, want [ControlLeft AltLeft Delete]", combo)
	}
}
