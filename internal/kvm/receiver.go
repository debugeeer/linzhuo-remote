package kvm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"runtime"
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
		writeMu  sync.Mutex
		detector ReturnDetector
		entered  bool
	)

	sendMsg := func(msg Message) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err := EncodeMessage(rw.Writer, msg); err != nil {
			return err
		}
		return rw.Writer.Flush()
	}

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
		if text == "" {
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
		cctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		defer cancel()
		_ = clip.ClipboardWrite(cctx, clean)
	}

	readClipboard := func() string {
		clip, ok := dev.(receiverClipboard)
		if !ok {
			return ""
		}
		cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		text, err := clip.ClipboardRead(cctx)
		if err != nil || text == "" {
			return ""
		}
		clean, err := SanitizeClipboardText(text)
		if err != nil {
			return ""
		}
		return clean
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
			b := boundsFn()
			if !b.Valid() {
				b = ScreenBounds{Width: 1920, Height: 1080}
			}
			if err := sendMsg(Message{
				Type:   TypeReady,
				Width:  b.Width,
				Height: b.Height,
				Left:   b.Left,
				Top:    b.Top,
				OS:     osName,
			}); err != nil {
				return err
			}

		case TypePing:
			if err := sendMsg(Message{Type: TypePong, Seq: msg.Seq}); err != nil {
				return err
			}

		case TypeEnter:
			b := boundsFn()
			if !b.Valid() {
				b = ScreenBounds{Width: 1920, Height: 1080}
			}
			applyVirtualBounds(b)
			_, _, nx, ny := detector.Enter(b, msg.Edge, msg.Ratio)
			entered = true
			_ = dev.Apply(input.Event{Type: "move", X: nx, Y: ny})
			if msg.ClipboardText != "" {
				writeClipboard(msg.ClipboardText)
			}

		case TypeLeave:
			releaseInput()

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
				clipText := readClipboard()
				if err := sendMsg(Message{
					Type:          TypeReturn,
					Edge:          retEdge,
					Ratio:         returnRatio,
					ClipboardText: clipText,
				}); err != nil {
					return err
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
