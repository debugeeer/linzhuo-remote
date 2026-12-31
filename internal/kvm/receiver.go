package kvm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"runtime"
	"strings"
	"sync"
	"time"

	"lanremote/internal/input"
)

// ReceiverInput is the minimal host input surface required to inject KVM events.
// Optional display bounds and clipboard sync are discovered via type assertion.
type ReceiverInput interface {
	Apply(input.Event) error
	ReleaseAll()
}

type receiverDisplayBoundsSetter interface {
	SetDisplayBounds(input.DisplayBounds)
}

type receiverClipboard interface {
	ClipboardRead(ctx context.Context) (string, error)
	ClipboardWrite(ctx context.Context, text string) error
}

type receiverImageClipboard interface {
	ClipboardReadImage(ctx context.Context) ([]byte, error)
	ClipboardWriteImage(ctx context.Context, png []byte) error
}

// ReceiverOptions customizes ServeStream for production hosts and unit tests.
type ReceiverOptions struct {
	BoundsFn    func() ScreenBounds
	OSName      string
	ReadTimeout time.Duration
	Logger      *log.Logger
}

// ServeStream handles one authenticated hijacked Borderless KVM NDJSON stream
// on the receiving host. It guarantees all held keys and buttons are released
// and display bounds are restored before returning.
func ServeStream(ctx context.Context, conn net.Conn, rw *bufio.ReadWriter, dev ReceiverInput, opts ReceiverOptions) error {
	if conn == nil || dev == nil {
		return errors.New("kvm receiver requires non-nil connection and input device")
	}
	if rw == nil {
		rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	}
	boundsFn := opts.BoundsFn
	if boundsFn == nil {
		boundsFn = VirtualScreenBounds
	}
	osName := opts.OSName
	if osName == "" {
		osName = runtime.GOOS
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = ReceiverReadTimeout
	}

	// Ensure cancellation tears down a blocked Read immediately.
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()
	defer conn.Close()

	var (
		writeMu           sync.Mutex
		detector          ReturnDetector
		entered           bool
		peerSupportsImage bool

		clipMu        sync.Mutex
		syncClipboard = true
		lastTextHash  string
		lastImageHash string
	)

	imgClip, hasImgClip := dev.(receiverImageClipboard)

	sendMsg := func(msg Message) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		timeout := 2 * time.Second
		if msg.hasImagePayload() {
			timeout = 10 * time.Second
		}
		_ = conn.SetWriteDeadline(time.Now().Add(timeout))
		if err := EncodeMessage(rw.Writer, msg); err != nil {
			return err
		}
		return rw.Writer.Flush()
	}

	isSyncClipboard := func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return syncClipboard
	}

	setSyncClipboard := func(enabled bool) {
		clipMu.Lock()
		syncClipboard = enabled
		clipMu.Unlock()
	}

	workerCtx, workerCancel := context.WithCancel(ctx)
	imgWorker := newClipboardImageWorker(
		workerCtx,
		func(opCtx context.Context, job imageWriteJob) {
			if !hasImgClip || !isSyncClipboard() || opCtx.Err() != nil {
				return
			}
			raw, imgHash, err := DecodeAndValidateClipboardPNG(job.b64)
			if err != nil {
				return
			}
			if job.hash != "" && !strings.EqualFold(job.hash, imgHash) {
				return
			}

			clipMu.Lock()
			if !syncClipboard || imgHash == lastImageHash {
				clipMu.Unlock()
				return
			}
			clipMu.Unlock()

			if err := imgClip.ClipboardWriteImage(opCtx, raw); err != nil {
				return
			}

			clipMu.Lock()
			lastImageHash = imgHash
			lastTextHash = ""
			clipMu.Unlock()
		},
		func(opCtx context.Context, job imageSendJob) {
			if !hasImgClip || !isSyncClipboard() || opCtx.Err() != nil {
				return
			}
			raw, err := imgClip.ClipboardReadImage(opCtx)
			if err != nil || len(raw) == 0 || opCtx.Err() != nil {
				return
			}
			b64, imgHash, err := ValidateAndEncodeClipboardPNG(raw)
			if err != nil || opCtx.Err() != nil {
				return
			}

			clipMu.Lock()
			if !syncClipboard || imgHash == lastImageHash {
				clipMu.Unlock()
				return
			}
			clipMu.Unlock()

			if err := sendMsg(Message{
				Type:               TypeClipboardImage,
				ClipboardImage:     b64,
				ClipboardImageHash: imgHash,
			}); err != nil {
				return
			}

			clipMu.Lock()
			lastImageHash = imgHash
			if job.textEmpty {
				lastTextHash = ""
			}
			clipMu.Unlock()
		},
	)
	defer func() {
		workerCancel()
		_ = conn.Close()
		<-imgWorker.Done()
	}()

	releaseInput := func() {
		if entered {
			dev.ReleaseAll()
			if setter, ok := dev.(receiverDisplayBoundsSetter); ok {
				setter.SetDisplayBounds(input.DisplayBounds{})
			}
			entered = false
		}
		detector.Leave()
	}
	defer releaseInput()

	applyVirtualBounds := func(b ScreenBounds) {
		setter, ok := dev.(receiverDisplayBoundsSetter)
		if !ok || !b.Valid() {
			return
		}
		if osName == "windows" {
			setter.SetDisplayBounds(input.DisplayBounds{
				Left:          b.Left,
				Top:           b.Top,
				Width:         b.Width,
				Height:        b.Height,
				VirtualLeft:   b.Left,
				VirtualTop:    b.Top,
				VirtualWidth:  b.Width,
				VirtualHeight: b.Height,
			})
		}
	}

	writeClipboard := func(text string) {
		if text == "" || !isSyncClipboard() {
			return
		}
		clip, ok := dev.(receiverClipboard)
		if !ok {
			return
		}
		clean, err := SanitizeClipboardText(text)
		if err != nil || clean == "" {
			return
		}
		h := hashClipboardText(clean)
		cctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		err = clip.ClipboardWrite(cctx, clean)
		cancel()
		if err == nil {
			clipMu.Lock()
			lastTextHash = h
			lastImageHash = ""
			clipMu.Unlock()
		}
	}

	readOutboundClipboardText := func() (toSend string, textChanged bool, textEmpty bool) {
		if !isSyncClipboard() {
			return "", false, false
		}
		clip, ok := dev.(receiverClipboard)
		if !ok {
			return "", false, true
		}
		cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		text, err := clip.ClipboardRead(cctx)
		cancel()
		if err != nil {
			return "", false, false
		}
		clean, err := SanitizeClipboardText(text)
		if err != nil {
			return "", false, false
		}
		clipMu.Lock()
		defer clipMu.Unlock()
		if clean == "" {
			lastTextHash = ""
			return "", false, true
		}
		h := hashClipboardText(clean)
		if h == lastTextHash {
			return "", false, false
		}
		lastTextHash = h
		lastImageHash = ""
		return clean, true, false
	}

	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		msg, err := DecodeMessage(rw.Reader)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}

		switch msg.Type {
		case TypeHello:
			peerSupportsImage = msg.ClipboardImageSupported
			b := boundsFn()
			if !b.Valid() {
				b = ScreenBounds{Width: 1920, Height: 1080}
			}
			if err := sendMsg(Message{
				Type:                    TypeReady,
				Width:                   b.Width,
				Height:                  b.Height,
				Left:                    b.Left,
				Top:                     b.Top,
				OS:                      osName,
				ClipboardImageSupported: hasImgClip,
			}); err != nil {
				return err
			}

		case TypePing:
			if err := sendMsg(Message{Type: TypePong, Seq: msg.Seq}); err != nil {
				return err
			}

		case TypeEnter:
			setSyncClipboard(!msg.NoClipboardSync)
			imgWorker.cancelPendingSend()
			b := boundsFn()
			if !b.Valid() {
				b = ScreenBounds{Width: 1920, Height: 1080}
			}
			applyVirtualBounds(b)
			_, _, nx, ny := detector.Enter(b, msg.Edge, msg.Ratio)
			entered = true
			_ = dev.Apply(input.Event{Type: "move", X: nx, Y: ny})
			if isSyncClipboard() {
				if msg.ClipboardText != "" {
					writeClipboard(msg.ClipboardText)
				}
				if msg.ClipboardImage != "" && hasImgClip {
					imgWorker.enqueueWrite(imageWriteJob{
						b64:  msg.ClipboardImage,
						hash: msg.ClipboardImageHash,
					})
				}
			}

		case TypeLeave:
			wasEntered := entered
			releaseInput()
			if msg.NoClipboardSync {
				setSyncClipboard(false)
			}
			if isSyncClipboard() {
				if msg.ClipboardImage != "" && hasImgClip {
					imgWorker.enqueueWrite(imageWriteJob{
						b64:  msg.ClipboardImage,
						hash: msg.ClipboardImageHash,
					})
				} else if wasEntered && peerSupportsImage && hasImgClip && msg.Reason != "shutdown" && msg.Reason != "config_changed" {
					_, textChanged, textEmpty := readOutboundClipboardText()
					if !textChanged {
						imgWorker.enqueueSend(imageSendJob{textEmpty: textEmpty})
					}
				}
			}

		case TypeMoveRel:
			if !entered {
				continue
			}
			dx, dy := msg.MoveDelta()
			nx, ny, triggered, returnRatio := detector.MoveRel(dx, dy)
			_ = dev.Apply(input.Event{Type: "move", X: nx, Y: ny})
			if triggered {
				retEdge := detector.ReturnEdge()
				releaseInput()
				var (
					clipText    string
					textChanged bool
					textEmpty   bool
				)
				if isSyncClipboard() {
					clipText, textChanged, textEmpty = readOutboundClipboardText()
				}
				if err := sendMsg(Message{
					Type:          TypeReturn,
					Edge:          retEdge,
					Ratio:         returnRatio,
					ClipboardText: clipText,
				}); err != nil {
					return err
				}
				if isSyncClipboard() && !textChanged && peerSupportsImage && hasImgClip {
					imgWorker.enqueueSend(imageSendJob{textEmpty: textEmpty})
				}
			}

		case TypeButton:
			if !entered {
				continue
			}
			btnIdx, ok := mapWireButton(msg.Button)
			if !ok {
				continue
			}
			nx, ny := detector.NormalizedPosition()
			_ = dev.Apply(input.Event{
				Type:   "button",
				Button: btnIdx,
				Down:   msg.Down,
				X:      nx,
				Y:      ny,
			})

		case TypeWheel:
			if !entered {
				continue
			}
			_ = dev.Apply(input.Event{
				Type:   "wheel",
				DeltaX: msg.DX,
				DeltaY: msg.DY,
			})

		case TypeKey:
			if !entered {
				continue
			}
			_ = dev.Apply(input.Event{
				Type: "key",
				Code: msg.Code,
				Down: msg.Down,
			})

		case TypeClipboard:
			writeClipboard(msg.Text)

		case TypeClipboardImage:
			if isSyncClipboard() && hasImgClip && msg.ClipboardImage != "" {
				imgWorker.enqueueWrite(imageWriteJob{
					b64:  msg.ClipboardImage,
					hash: msg.ClipboardImageHash,
				})
			}
		}
	}
}

func mapWireButton(button string) (int, bool) {
	switch button {
	case "left":
		return 0, true
	case "middle":
		return 1, true
	case "right":
		return 2, true
	default:
		// back / forward are accepted on the wire but ignored if input.Controller
		// only models the 3 primary mouse buttons.
		return -1, false
	}
}
