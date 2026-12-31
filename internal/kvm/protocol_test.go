package kvm

import (
	"bufio"
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestOppositeEdgeAndValidation(t *testing.T) {
	cases := []struct {
		edge Edge
		want Edge
	}{
		{EdgeLeft, EdgeRight},
		{EdgeRight, EdgeLeft},
		{EdgeTop, EdgeBottom},
		{EdgeBottom, EdgeTop},
		{Edge("diagonal"), ""},
	}
	for _, tc := range cases {
		if got := OppositeEdge(tc.edge); got != tc.want {
			t.Fatalf("OppositeEdge(%q) = %q, want %q", tc.edge, got, tc.want)
		}
		wantValid := tc.want != ""
		if tc.edge.Valid() != wantValid {
			t.Fatalf("Edge(%q).Valid() = %v, want %v", tc.edge, tc.edge.Valid(), wantValid)
		}
	}
}

func TestEncodeDecodeRoundTripAllMessages(t *testing.T) {
	messages := []Message{
		{Type: TypeHello, Caller: "Studio-PC", Version: ProtocolVersion},
		{Type: TypeReady, Left: -1920, Top: 0, Width: 3840, Height: 1080, OS: "windows"},
		{Type: TypeEnter, Edge: EdgeLeft, Ratio: 0.42, ClipboardText: "hello world"},
		{Type: TypeMoveRel, DX: 12, DY: -7},
		{Type: TypeButton, Button: "left", Down: true},
		{Type: TypeButton, Button: "forward", Down: false},
		{Type: TypeWheel, DX: 0, DY: -120.5},
		{Type: TypeKey, Code: "KeyA", Down: true},
		{Type: TypeClipboard, Text: "synced clipboard"},
		{Type: TypeReturn, Edge: EdgeLeft, Ratio: 0.75, ClipboardText: "from remote"},
		{Type: TypeLeave, Reason: "hotkey_pause"},
		{Type: TypePing, Seq: 9},
		{Type: TypePong, Seq: 9},
	}

	var buf bytes.Buffer
	for _, msg := range messages {
		if err := EncodeMessage(&buf, msg); err != nil {
			t.Fatalf("EncodeMessage(%s): %v", msg.Type, err)
		}
	}

	reader := bufio.NewReader(&buf)
	for i, want := range messages {
		got, err := DecodeMessage(reader)
		if err != nil {
			t.Fatalf("DecodeMessage[%d](%s): %v", i, want.Type, err)
		}
		if got != want {
			t.Fatalf("DecodeMessage[%d] = %+v, want %+v", i, got, want)
		}
	}
}

func TestSecretRedaction(t *testing.T) {
	raw := "Connect via lanremote://192.168.1.10:48731?fp=aaaa&token=SUPERSECRETTOKEN1234567890 " +
		"or linzhuo-hub://192.168.1.10:48739?fp=bbbb#deadbeef0123456789abcdef " +
		"with Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456"

	redacted, changed := RedactSecrets(raw)
	if !changed {
		t.Fatal("expected RedactSecrets to report changes")
	}
	for _, secret := range []string{"SUPERSECRETTOKEN1234567890", "deadbeef0123456789abcdef", "abcdefghijklmnopqrstuvwxyz123456"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("redacted output still contains secret %q: %s", secret, redacted)
		}
	}

	var buf bytes.Buffer
	if err := EncodeMessage(&buf, Message{Type: TypeClipboard, Text: raw}); err != nil {
		t.Fatalf("EncodeMessage clipboard: %v", err)
	}
	if strings.Contains(buf.String(), "SUPERSECRETTOKEN1234567890") {
		t.Fatalf("encoded wire frame leaked pairing token: %s", buf.String())
	}
	decoded, err := DecodeMessage(bufio.NewReader(&buf))
	if err != nil {
		t.Fatalf("DecodeMessage: %v", err)
	}
	if strings.Contains(decoded.Text, "SUPERSECRETTOKEN1234567890") {
		t.Fatalf("decoded clipboard still contained token: %s", decoded.Text)
	}
}

func TestSizeCapsAndInvalidFrames(t *testing.T) {
	oversizedClip := strings.Repeat("a", MaxClipboardBytes+1)
	var buf bytes.Buffer
	if err := EncodeMessage(&buf, Message{Type: TypeClipboard, Text: oversizedClip}); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for oversized clipboard, got %v", err)
	}

	oversizedLine := bytes.Repeat([]byte("x"), MaxMessageBytes+16)
	oversizedLine = append(oversizedLine, '\n')
	if _, err := DecodeMessage(bufio.NewReader(bytes.NewReader(oversizedLine))); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for oversized wire line, got %v", err)
	}

	invalidCases := []Message{
		{Type: "unknown"},
		{Type: TypeEnter, Edge: Edge("invalid"), Ratio: 0.5},
		{Type: TypeEnter, Edge: EdgeLeft, Ratio: math.NaN()},
		{Type: TypeButton, Button: "side99", Down: true},
		{Type: TypeKey, Code: "", Down: true},
		{Type: TypeReady, Width: 0, Height: 1080},
		{Type: TypeMoveRel, DX: 999999, DY: 0},
		{Type: TypeWheel, DX: 0, DY: 99999},
	}
	for _, msg := range invalidCases {
		buf.Reset()
		if err := EncodeMessage(&buf, msg); err == nil {
			t.Fatalf("expected validation error for %+v", msg)
		}
	}
}
