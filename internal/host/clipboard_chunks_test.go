package host

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lanremote/internal/input"
)

func TestClipboardResultChunkRoundTrip(t *testing.T) {
	for name, text := range map[string]string{
		"unicode": strings.Repeat("邻桌😀🌙", 20000),
		"escapes": strings.Repeat("\x01\x1f\b\t\n\f\r\"\\<>&\u2028\u2029", 16384),
		"limit":   strings.Repeat("\n", input.MaxClipboardBytes),
	} {
		t.Run(name, func(t *testing.T) {
			clipSeq := uint64(1234567890)
			result := clipboardResult{
				Type: "clipboard-result", ID: strings.Repeat("x", 64), Text: &text, Seq: &clipSeq,
			}
			var decoded strings.Builder
			var next, total int
			sendClipboardTextChunks(func(raw string) error {
				if len(raw) > clipboardMessageLimit {
					t.Fatalf("frame %d: %d bytes", next, len(raw))
				}
				var frame clipboardResultChunk
				if err := json.Unmarshal([]byte(raw), &frame); err != nil {
					t.Fatal(err)
				}
				if next == 0 {
					total = frame.Total
				}
				if frame.Type != "clipboard-result-chunk" || frame.ID != result.ID ||
					frame.Seq != next || frame.Total != total || frame.ClipboardSeq == nil || *frame.ClipboardSeq != clipSeq {
					t.Fatalf("invalid metadata on frame %d", next)
				}
				next++
				decoded.WriteString(frame.Data)
				return nil
			}, result)
			if next != total || total < 2 || total > maxClipboardChunks || decoded.String() != text {
				t.Fatalf("text did not round-trip (%d/%d frames)", next, total)
			}
		})
	}
}

func TestClipboardResultChunkOverflowReportsOnlyError(t *testing.T) {
	text := strings.Repeat("\x01", input.MaxClipboardBytes)
	result := clipboardResult{Type: "clipboard-result", ID: "test", Text: &text}
	var sent int
	sendClipboardTextChunks(func(raw string) error {
		sent++
		var reply clipboardResult
		if err := json.Unmarshal([]byte(raw), &reply); err != nil || reply.Type != result.Type ||
			reply.ID != result.ID || reply.Text != nil || !strings.Contains(reply.Error, "256") {
			t.Fatal("expected a single error instead of partial text")
		}
		return nil
	}, result)
	if sent != 1 {
		t.Fatalf("sent %d replies", sent)
	}
}

func TestClipboardResultChunksStopOnSendFailure(t *testing.T) {
	text := strings.Repeat("a", 2*clipboardMessageLimit)
	sent := 0
	sendClipboardTextChunks(func(string) error {
		sent++
		return errors.New("disconnected")
	}, clipboardResult{ID: "test", Text: &text})
	if sent != 1 {
		t.Fatalf("sent %d frames", sent)
	}
}
