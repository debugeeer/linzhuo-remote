package kvm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// ProtocolVersion is negotiated in hello messages over the hijacked stream.
	ProtocolVersion = 1

	// StreamPath is the HTTPS POST endpoint upgraded to the NDJSON KVM stream.
	StreamPath = "/kvm/stream"

	// UpgradeHeaderValue identifies the Borderless KVM HTTP/1.1 upgrade protocol.
	UpgradeHeaderValue = "linzhuo-kvm"

	// ContentTypeNDJSON is used on both upgrade request and response headers.
	ContentTypeNDJSON = "application/x-ndjson"

	// MaxClipboardBytes bounds text clipboard payloads synced across machines.
	MaxClipboardBytes = 256 << 10

	// MaxMessageBytes bounds a single NDJSON wire frame to prevent OOM attacks.
	MaxMessageBytes = 320 << 10

	// HeartbeatInterval is how often the controller sends ping frames.
	HeartbeatInterval = 500 * time.Millisecond

	// HeartbeatTimeout is the maximum silence before snapping back to Local.
	HeartbeatTimeout = 1500 * time.Millisecond

	// ReceiverReadTimeout bounds how long a host receiver waits without any frame.
	ReceiverReadTimeout = 5 * time.Second
)

// Message type identifiers carried over the NDJSON stream.
const (
	TypeHello     = "hello"
	TypeReady     = "ready"
	TypeEnter     = "enter"
	TypeLeave     = "leave"
	TypeMoveRel   = "move_rel"
	TypeButton    = "button"
	TypeWheel     = "wheel"
	TypeKey       = "key"
	TypeClipboard = "clipboard"
	TypeReturn    = "return"
	TypePing      = "ping"
	TypePong      = "pong"
)

// Edge represents one boundary of a desktop screen.
type Edge string

const (
	EdgeLeft   Edge = "left"
	EdgeRight  Edge = "right"
	EdgeTop    Edge = "top"
	EdgeBottom Edge = "bottom"
)

// AllEdges lists every valid screen boundary in canonical display order.
var AllEdges = []Edge{EdgeTop, EdgeLeft, EdgeRight, EdgeBottom}

// Valid reports whether e is one of the four cardinal screen boundaries.
func (e Edge) Valid() bool {
	switch e {
	case EdgeLeft, EdgeRight, EdgeTop, EdgeBottom:
		return true
	default:
		return false
	}
}

// OppositeEdge returns the complementary screen boundary on an adjacent monitor.
func OppositeEdge(edge Edge) Edge {
	switch edge {
	case EdgeLeft:
		return EdgeRight
	case EdgeRight:
		return EdgeLeft
	case EdgeTop:
		return EdgeBottom
	case EdgeBottom:
		return EdgeTop
	default:
		return ""
	}
}

// ValidButton reports whether button is a supported wire mouse button name.
func ValidButton(button string) bool {
	switch button {
	case "left", "right", "middle", "back", "forward":
		return true
	default:
		return false
	}
}

// ErrMessageTooLarge is returned when an incoming or outgoing wire frame
// exceeds MaxMessageBytes or MaxClipboardBytes.
var ErrMessageTooLarge = errors.New("kvm message exceeds maximum allowed size")

// ErrInvalidMessage is returned when a wire frame is malformed or violates invariants.
var ErrInvalidMessage = errors.New("invalid kvm wire message")

// Message is the single NDJSON envelope exchanged over /kvm/stream.
// Fields are selectively populated depending on Type.
type Message struct {
	Type          string  `json:"type"`
	Caller        string  `json:"caller,omitempty"`
	Version       int     `json:"version,omitempty"`
	Width         int     `json:"width,omitempty"`
	Height        int     `json:"height,omitempty"`
	Left          int     `json:"left,omitempty"`
	Top           int     `json:"top,omitempty"`
	OS            string  `json:"os,omitempty"`
	Edge          Edge    `json:"edge,omitempty"`
	Ratio         float64 `json:"ratio,omitempty"`
	ClipboardText string  `json:"clipboardText,omitempty"`
	Reason        string  `json:"reason,omitempty"`
	DX            float64 `json:"dx,omitempty"`
	DY            float64 `json:"dy,omitempty"`
	Button        string  `json:"button,omitempty"`
	Down          bool    `json:"down,omitempty"`
	Code          string  `json:"code,omitempty"`
	Text          string  `json:"text,omitempty"`
	Seq           uint64  `json:"seq,omitempty"`
}

// MoveDelta returns integer pixel deltas for move_rel messages.
func (m Message) MoveDelta() (int, int) {
	return int(math.Round(m.DX)), int(math.Round(m.DY))
}

var (
	reLinzhuoLink = regexp.MustCompile(`(?i)\b(?:lanremote|linzhuo-hub)://[^\s"'<>]+`)
	reBearerToken = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`)
	reTokenParam  = regexp.MustCompile(`(?i)([?&](?:token|access_token|secret|key)=)[^&\s"'<>]{8,}`)
)

// RedactSecrets strips Linzhuo pairing URLs, Hub links, and Bearer tokens
// from text before it can cross the KVM wire or touch logs.
func RedactSecrets(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	out := reLinzhuoLink.ReplaceAllString(text, "[REDACTED]")
	out = reBearerToken.ReplaceAllString(out, "Bearer [REDACTED]")
	out = reTokenParam.ReplaceAllString(out, "${1}[REDACTED]")
	return out, out != text
}

// SanitizeClipboardText validates UTF-8, strips NUL bytes, redacts pairing
// tokens and secrets, and enforces MaxClipboardBytes.
func SanitizeClipboardText(text string) (string, error) {
	if text == "" {
		return "", nil
	}
	if !utf8.ValidString(text) {
		return "", fmt.Errorf("%w: clipboard text is not valid UTF-8", ErrInvalidMessage)
	}
	if strings.ContainsRune(text, 0) {
		text = strings.ReplaceAll(text, "\x00", "")
	}
	text, _ = RedactSecrets(text)
	if len(text) > MaxClipboardBytes {
		return "", fmt.Errorf("%w: clipboard text exceeds %d bytes", ErrMessageTooLarge, MaxClipboardBytes)
	}
	return text, nil
}

// PrepareOutboundMessage validates and sanitizes a message before wire encoding.
func PrepareOutboundMessage(msg Message) (Message, error) {
	if err := validateMessage(&msg, true); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// EncodeMessage validates, sanitizes, and writes msg as a single NDJSON line.
func EncodeMessage(w io.Writer, msg Message) error {
	clean, err := PrepareOutboundMessage(msg)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	if len(raw)+1 > MaxMessageBytes {
		return fmt.Errorf("%w: encoded frame is %d bytes", ErrMessageTooLarge, len(raw)+1)
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// DecodeMessage reads one bounded NDJSON line from r and validates it.
func DecodeMessage(r *bufio.Reader) (Message, error) {
	line, err := readLineBounded(r, MaxMessageBytes)
	if err != nil {
		return Message{}, err
	}
	var msg Message
	if err := json.Unmarshal(line, &msg); err != nil {
		return Message{}, fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}
	if err := validateMessage(&msg, true); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func readLineBounded(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxBytes {
			return nil, ErrMessageTooLarge
		}
		buf = append(buf, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return nil, io.EOF
			}
			break
		}
		return nil, err
	}
	return buf, nil
}

func validateMessage(msg *Message, sanitizeClipboard bool) error {
	switch msg.Type {
	case TypeHello:
		if msg.Version <= 0 {
			msg.Version = ProtocolVersion
		}
		if len(msg.Caller) > 128 {
			msg.Caller = msg.Caller[:128]
		}
		return nil
	case TypeReady:
		if msg.Width <= 0 || msg.Height <= 0 || msg.Width > 32768 || msg.Height > 32768 {
			return fmt.Errorf("%w: invalid ready screen dimensions", ErrInvalidMessage)
		}
		return nil
	case TypeEnter:
		if !msg.Edge.Valid() {
			return fmt.Errorf("%w: invalid enter edge %q", ErrInvalidMessage, msg.Edge)
		}
		if math.IsNaN(msg.Ratio) || math.IsInf(msg.Ratio, 0) {
			return fmt.Errorf("%w: non-finite enter ratio", ErrInvalidMessage)
		}
		msg.Ratio = clamp01(msg.Ratio)
		if sanitizeClipboard && msg.ClipboardText != "" {
			clean, err := SanitizeClipboardText(msg.ClipboardText)
			if err != nil {
				return err
			}
			msg.ClipboardText = clean
		}
		return nil
	case TypeLeave:
		if len(msg.Reason) > 128 {
			msg.Reason = msg.Reason[:128]
		}
		return nil
	case TypeMoveRel:
		if math.IsNaN(msg.DX) || math.IsInf(msg.DX, 0) || math.IsNaN(msg.DY) || math.IsInf(msg.DY, 0) {
			return fmt.Errorf("%w: non-finite move_rel delta", ErrInvalidMessage)
		}
		const maxDelta = 32768
		if math.Abs(msg.DX) > maxDelta || math.Abs(msg.DY) > maxDelta {
			return fmt.Errorf("%w: move_rel delta out of range", ErrInvalidMessage)
		}
		return nil
	case TypeButton:
		if !ValidButton(msg.Button) {
			return fmt.Errorf("%w: unsupported button %q", ErrInvalidMessage, msg.Button)
		}
		return nil
	case TypeWheel:
		if math.IsNaN(msg.DX) || math.IsInf(msg.DX, 0) || math.IsNaN(msg.DY) || math.IsInf(msg.DY, 0) {
			return fmt.Errorf("%w: non-finite wheel delta", ErrInvalidMessage)
		}
		const maxWheel = 10000
		if math.Abs(msg.DX) > maxWheel || math.Abs(msg.DY) > maxWheel {
			return fmt.Errorf("%w: wheel delta out of range", ErrInvalidMessage)
		}
		return nil
	case TypeKey:
		if msg.Code == "" || len(msg.Code) > 64 {
			return fmt.Errorf("%w: invalid key code", ErrInvalidMessage)
		}
		return nil
	case TypeClipboard:
		if sanitizeClipboard {
			clean, err := SanitizeClipboardText(msg.Text)
			if err != nil {
				return err
			}
			msg.Text = clean
		}
		return nil
	case TypeReturn:
		if !msg.Edge.Valid() {
			return fmt.Errorf("%w: invalid return edge %q", ErrInvalidMessage, msg.Edge)
		}
		if math.IsNaN(msg.Ratio) || math.IsInf(msg.Ratio, 0) {
			return fmt.Errorf("%w: non-finite return ratio", ErrInvalidMessage)
		}
		msg.Ratio = clamp01(msg.Ratio)
		if sanitizeClipboard && msg.ClipboardText != "" {
			clean, err := SanitizeClipboardText(msg.ClipboardText)
			if err != nil {
				return err
			}
			msg.ClipboardText = clean
		}
		return nil
	case TypePing, TypePong:
		return nil
	default:
		return fmt.Errorf("%w: unknown message type %q", ErrInvalidMessage, msg.Type)
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
