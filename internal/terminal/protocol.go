package terminal

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode/utf8"
)

const (
	// ProtocolVersion is negotiated on POST /terminal/stream.
	ProtocolVersion = 1

	// StreamPath is the HTTPS POST endpoint upgraded to the NDJSON terminal stream.
	StreamPath = "/terminal/stream"

	// UpgradeHeaderValue identifies the Zero-SSH remote terminal upgrade protocol.
	UpgradeHeaderValue = "linzhuo-term"

	// ContentTypeNDJSON is used on both upgrade request and response headers.
	ContentTypeNDJSON = "application/x-ndjson"

	// MaxFrameBytes bounds a single NDJSON wire frame to prevent memory exhaustion.
	MaxFrameBytes = 256 << 10

	// MaxChunkBytes bounds raw payload bytes carried in a single stdin or stdout frame.
	MaxChunkBytes = 64 << 10

	// Terminal geometry defaults and safety clamps.
	DefaultCols uint16 = 100
	DefaultRows uint16 = 30
	MinCols     uint16 = 20
	MaxCols     uint16 = 500
	MinRows     uint16 = 5
	MaxRows     uint16 = 200

	// HeartbeatInterval is how often the client emits ping frames.
	HeartbeatInterval = 10 * time.Second

	// HeartbeatTimeout is the maximum silence tolerated before closing a stream.
	HeartbeatTimeout = 35 * time.Second

	// HostReadTimeout bounds host-side idle reads between client heartbeats.
	HostReadTimeout = 45 * time.Second
)

// NDJSON frame types exchanged over /terminal/stream.
const (
	TypeOpen   = "open"
	TypeStdin  = "stdin"
	TypeStdout = "stdout"
	TypeResize = "resize"
	TypeExit   = "exit"
	TypePing   = "ping"
	TypePong   = "pong"
)

// Payload encodings supported on stdin and stdout frames.
const (
	EncodingUTF8   = ""
	EncodingBase64 = "base64"
)

// ErrFrameTooLarge is returned when an incoming or outgoing wire frame exceeds MaxFrameBytes.
var ErrFrameTooLarge = errors.New("terminal frame exceeds maximum allowed size")

// ErrInvalidFrame is returned when a wire frame is malformed or violates protocol invariants.
var ErrInvalidFrame = errors.New("invalid terminal wire frame")

// Frame is the single NDJSON envelope exchanged over /terminal/stream.
type Frame struct {
	Type     string `json:"type"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Data     string `json:"data,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Code     int    `json:"code,omitempty"`
	Error    string `json:"error,omitempty"`
	Seq      uint64 `json:"seq,omitempty"`
}

// ClampSize normalizes terminal columns and rows into safe bounds.
func ClampSize(cols, rows int) (uint16, uint16) {
	if cols <= 0 {
		cols = int(DefaultCols)
	}
	if rows <= 0 {
		rows = int(DefaultRows)
	}
	if cols < int(MinCols) {
		cols = int(MinCols)
	}
	if cols > int(MaxCols) {
		cols = int(MaxCols)
	}
	if rows < int(MinRows) {
		rows = int(MinRows)
	}
	if rows > int(MaxRows) {
		rows = int(MaxRows)
	}
	return uint16(cols), uint16(rows)
}

// MakeDataFrame builds a stdin or stdout frame, using plain UTF-8 when the
// payload is valid UTF-8 and falling back to base64 for arbitrary binary or
// split multibyte sequences so zero bytes are ever corrupted.
func MakeDataFrame(frameType string, raw []byte) Frame {
	if utf8.Valid(raw) {
		return Frame{
			Type: frameType,
			Data: string(raw),
		}
	}
	return Frame{
		Type:     frameType,
		Data:     base64.StdEncoding.EncodeToString(raw),
		Encoding: EncodingBase64,
	}
}

// PayloadBytes decodes Data according to Encoding (plain UTF-8 or base64).
func (f Frame) PayloadBytes() ([]byte, error) {
	switch f.Encoding {
	case "", "utf8", "utf-8":
		if len(f.Data) > MaxChunkBytes {
			return nil, fmt.Errorf("%w: payload exceeds %d bytes", ErrFrameTooLarge, MaxChunkBytes)
		}
		return []byte(f.Data), nil
	case EncodingBase64:
		decoded, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid base64 payload: %v", ErrInvalidFrame, err)
		}
		if len(decoded) > MaxChunkBytes {
			return nil, fmt.Errorf("%w: decoded payload exceeds %d bytes", ErrFrameTooLarge, MaxChunkBytes)
		}
		return decoded, nil
	default:
		return nil, fmt.Errorf("%w: unsupported encoding %q", ErrInvalidFrame, f.Encoding)
	}
}

// EncodeFrame validates and writes a single NDJSON frame to w.
func EncodeFrame(w io.Writer, frame Frame) error {
	if err := validateFrame(&frame); err != nil {
		return err
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(raw)+1 > MaxFrameBytes {
		return fmt.Errorf("%w: encoded frame is %d bytes", ErrFrameTooLarge, len(raw)+1)
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// DecodeFrame reads one bounded NDJSON line from r and validates it.
func DecodeFrame(r *bufio.Reader) (Frame, error) {
	line, err := readLineBounded(r, MaxFrameBytes)
	if err != nil {
		return Frame{}, err
	}
	var frame Frame
	if err := json.Unmarshal(line, &frame); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if err := validateFrame(&frame); err != nil {
		return Frame{}, err
	}
	return frame, nil
}

func readLineBounded(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxBytes {
			return nil, ErrFrameTooLarge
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

func validateFrame(frame *Frame) error {
	switch frame.Type {
	case TypeOpen, TypeResize:
		cols, rows := ClampSize(frame.Cols, frame.Rows)
		frame.Cols = int(cols)
		frame.Rows = int(rows)
		return nil
	case TypeStdin, TypeStdout:
		_, err := frame.PayloadBytes()
		return err
	case TypeExit:
		if len(frame.Error) > 1024 {
			frame.Error = frame.Error[:1024]
		}
		return nil
	case TypePing, TypePong:
		return nil
	default:
		return fmt.Errorf("%w: unknown frame type %q", ErrInvalidFrame, frame.Type)
	}
}
