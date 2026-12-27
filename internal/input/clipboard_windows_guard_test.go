//go:build windows

package input

import (
	"errors"
	"strings"
	"testing"
)

// Deliberately exercise only the locked decision with fake callbacks.
func TestWindowsClipboardGuardedTextPaste(t *testing.T) {
	failedWrite := errors.New("write failed")
	for _, tc := range []struct {
		name              string
		expected, current uint32
		useRemote         bool
		writeErr          error
	}{
		{"unchanged", 12, 12, false, nil},
		{"changed while opening", 12, 13, true, nil},
		{"sequence unavailable", 12, 0, true, nil},
		{"sequence wrapped", ^uint32(0), 1, true, nil},
		{"legacy paste", 0, 13, false, nil},
		{"write failed", 12, 12, false, failedWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			used, err := replaceWinClipboardTextLocked(tc.expected, func() uint32 {
				calls = append(calls, "check")
				return tc.current
			}, func() error {
				calls = append(calls, "write")
				return tc.writeErr
			}, nil)
			want := "check write"
			if tc.useRemote {
				want = "check"
			} else if tc.expected == 0 {
				want = "write"
			}
			if strings.Join(calls, " ") != want || used != tc.useRemote || !errors.Is(err, tc.writeErr) {
				t.Fatalf("calls=%q usedRemote=%v err=%v", calls, used, err)
			}
		})
	}
}

func TestWindowsClipboardPasteSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name            string
		consumed, seq   uint32
		plain, wantRead bool
	}{
		{"consumed", 8, 8, true, false},
		{"new dictation", 8, 9, true, true},
		{"unknown sequence", 0, 0, true, true},
		{"files or image", 8, 9, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.seq
			reads := 0
			seq, units, err := readWinPasteSnapshotLocked(tc.consumed, func() uint32 { return current }, func() bool {
				if current != 0 && current == tc.consumed {
					t.Fatal("probed an already consumed entry")
				}
				return tc.plain
			}, func() ([]uint16, error) {
				reads++
				current++ // delayed rendering
				return encodeWinClipboard("新文本\n第二行")
			})
			if err != nil || seq != current || (units != nil) != tc.wantRead || reads > 1 {
				t.Fatalf("seq=%d reads=%d err=%v", seq, reads, err)
			}
			if tc.wantRead {
				if text, err := decodeWinClipboard(units); err != nil || text != "新文本\n第二行" {
					t.Fatal("unexpected snapshot")
				}
			}
		})
	}
}

func TestWindowsClipboardConditionalWrite(t *testing.T) {
	for _, start := range []uint32{0, 18, 19} {
		current := start
		var observed uint32
		skipped, err := replaceWinClipboardTextLocked(18, func() uint32 { return current }, func() error {
			if current != 18 {
				t.Fatal("overwrote a newer or unknown entry")
			}
			current = 20
			return nil
		}, &observed)
		if err != nil || skipped != (start != 18) || observed != current || (!skipped && observed != 20) {
			t.Fatalf("start=%d observed=%d skipped=%v err=%v", start, observed, skipped, err)
		}
	}
}
