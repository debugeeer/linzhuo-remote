package kvm

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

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
	pngBytes := makeTestPNG(t, 4, 4, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	pngB64, pngHash, err := ValidateAndEncodeClipboardPNG(pngBytes)
	if err != nil {
		t.Fatalf("ValidateAndEncodeClipboardPNG: %v", err)
	}

	messages := []Message{
		{Type: TypeHello, Caller: "Studio-PC", Version: ProtocolVersion, ClipboardImageSupported: true},
		{Type: TypeReady, Left: -1920, Top: 0, Width: 3840, Height: 1080, OS: "windows", ClipboardImageSupported: true},
		{Type: TypeEnter, Edge: EdgeLeft, Ratio: 0.42, ClipboardText: "hello world"},
		{Type: TypeEnter, Edge: EdgeRight, Ratio: 0.5, ClipboardImage: pngB64, ClipboardImageHash: pngHash, NoClipboardSync: true},
		{Type: TypeMoveRel, DX: 12, DY: -7},
		{Type: TypeButton, Button: "left", Down: true},
		{Type: TypeButton, Button: "forward", Down: false},
		{Type: TypeWheel, DX: 0, DY: -120.5},
		{Type: TypeKey, Code: "KeyA", Down: true},
		{Type: TypeClipboard, Text: "synced clipboard"},
		{Type: TypeClipboardImage, ClipboardImage: pngB64, ClipboardImageHash: pngHash},
		{Type: TypeReturn, Edge: EdgeLeft, Ratio: 0.75, ClipboardText: "from remote"},
		{Type: TypeReturn, Edge: EdgeRight, Ratio: 0.25, ClipboardImage: pngB64, ClipboardImageHash: pngHash},
		{Type: TypeLeave, Reason: "hotkey_pause"},
		{Type: TypeLeave, Reason: "manual_return", ClipboardImage: pngB64, ClipboardImageHash: pngHash},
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

	// Non-image JSON frame exceeding MaxMessageBytes must still be rejected.
	oversizedNonImage := append([]byte(`{"type":"ping","seq":1}`), bytes.Repeat([]byte(" "), MaxMessageBytes)...)
	oversizedNonImage = append(oversizedNonImage, '\n')
	if _, err := DecodeMessage(bufio.NewReader(bytes.NewReader(oversizedNonImage))); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for oversized non-image frame, got %v", err)
	}

	// Any wire line exceeding MaxFrameBytes (24 MiB) must be rejected cleanly.
	oversizedLine := bytes.Repeat([]byte("x"), MaxFrameBytes+16)
	oversizedLine = append(oversizedLine, '\n')
	if _, err := DecodeMessage(bufio.NewReader(bytes.NewReader(oversizedLine))); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for oversized wire line, got %v", err)
	}

	validPNG := makeTestPNG(t, 4, 4, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	validB64, _, err := ValidateAndEncodeClipboardPNG(validPNG)
	if err != nil {
		t.Fatalf("ValidateAndEncodeClipboardPNG: %v", err)
	}

	invalidCases := []Message{
		{Type: "unknown"},
		{Type: TypeEnter, Edge: Edge("invalid"), Ratio: 0.5},
		{Type: TypeEnter, Edge: EdgeLeft, Ratio: math.NaN()},
		{Type: TypeEnter, Edge: EdgeLeft, Ratio: 0.5, ClipboardImageHash: strings.Repeat("a", 64)},
		{Type: TypeButton, Button: "side99", Down: true},
		{Type: TypeKey, Code: "", Down: true},
		{Type: TypeReady, Width: 0, Height: 1080},
		{Type: TypeMoveRel, DX: 999999, DY: 0},
		{Type: TypeWheel, DX: 0, DY: 99999},
		{Type: TypeClipboardImage},
		{Type: TypeClipboardImage, ClipboardImage: "not-valid-base64!!!"},
		{Type: TypeClipboardImage, ClipboardImage: base64.StdEncoding.EncodeToString([]byte("not a png"))},
		{Type: TypeClipboardImage, ClipboardImage: validB64, ClipboardImageHash: strings.Repeat("0", 64)},
	}
	for _, msg := range invalidCases {
		buf.Reset()
		if err := EncodeMessage(&buf, msg); err == nil {
			t.Fatalf("expected validation error for %+v", msg)
		}
	}
}

func TestClipboardPNGValidateEncodeDecode(t *testing.T) {
	// 1. Valid PNG roundtrip and SHA-256 verification.
	raw := makeTestPNG(t, 16, 12, color.RGBA{R: 0x11, G: 0x88, B: 0xee, A: 0xff})
	wantSum := sha256.Sum256(raw)
	wantHex := hex.EncodeToString(wantSum[:])

	b64, gotHex, err := ValidateAndEncodeClipboardPNG(raw)
	if err != nil {
		t.Fatalf("ValidateAndEncodeClipboardPNG(valid): %v", err)
	}
	if gotHex != wantHex {
		t.Fatalf("encode sha256 = %q, want %q", gotHex, wantHex)
	}
	decoded, decHex, err := DecodeAndValidateClipboardPNG(b64)
	if err != nil {
		t.Fatalf("DecodeAndValidateClipboardPNG(valid): %v", err)
	}
	if decHex != wantHex {
		t.Fatalf("decode sha256 = %q, want %q", decHex, wantHex)
	}
	if !bytes.Equal(decoded, raw) {
		t.Fatalf("decoded PNG bytes differ from original")
	}

	// 2. Reject invalid magic bytes and ensure clipboard bytes never leak in errors.
	const secretSentinel = "SUPER_SECRET_CLIPBOARD_BYTES_12345"
	badMagic := []byte("\xff\xd8\xff\xe0" + secretSentinel)
	if _, _, err := ValidateAndEncodeClipboardPNG(badMagic); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected ErrInvalidMessage for invalid magic, got %v", err)
	} else if strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("error leaked clipboard bytes: %v", err)
	}
	if _, _, err := DecodeAndValidateClipboardPNG(base64.StdEncoding.EncodeToString(badMagic)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected ErrInvalidMessage for decoded invalid magic, got %v", err)
	} else if strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("decode error leaked clipboard bytes: %v", err)
	}

	// 3. Reject invalid base64 without leaking input.
	badB64 := "!!!_" + secretSentinel + "_!!!"
	if _, _, err := DecodeAndValidateClipboardPNG(badB64); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected ErrInvalidMessage for corrupt base64, got %v", err)
	} else if strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("base64 error leaked clipboard bytes: %v", err)
	}

	// 4. Reject corrupt PNG (valid PNG magic header followed by garbage/truncated IHDR).
	corruptPNG := append([]byte(nil), pngMagicHeader...)
	corruptPNG = append(corruptPNG, []byte("corrupt-ihdr-payload-"+secretSentinel)...)
	if _, _, err := ValidateAndEncodeClipboardPNG(corruptPNG); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected ErrInvalidMessage for corrupt PNG, got %v", err)
	} else if strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("corrupt PNG error leaked clipboard bytes: %v", err)
	}
	if _, _, err := DecodeAndValidateClipboardPNG(base64.StdEncoding.EncodeToString(corruptPNG)); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("expected ErrInvalidMessage for decoded corrupt PNG, got %v", err)
	}

	// 5. Reject > 16 MiB oversize PNG before encoding or decoding.
	oversizeRaw := make([]byte, MaxClipboardImageBytes+1)
	copy(oversizeRaw, raw)
	if _, _, err := ValidateAndEncodeClipboardPNG(oversizeRaw); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for >16 MiB raw PNG, got %v", err)
	}
	oversizeB64 := strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxClipboardImageBytes)+4)
	if _, _, err := DecodeAndValidateClipboardPNG(oversizeB64); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for >16 MiB base64 PNG, got %v", err)
	}
}
