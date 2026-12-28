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
		guard             bool
		expected, current uint32
		useRemote         bool
		writeErr          error
	}{
		{"unchanged", true, 12, 12, false, nil},
		{"changed while opening", true, 12, 13, true, nil},
		{"sequence reset", true, 12, 0, true, nil},
		{"sequence wrapped", true, ^uint32(0), 1, true, nil},
		{"zero since boot unchanged", true, 0, 0, false, nil},
		{"zero since boot then copied", true, 0, 1, true, nil},
		{"legacy paste", false, 0, 13, false, nil},
		{"write failed", true, 12, 12, false, failedWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			used, err := replaceWinClipboardTextLocked(tc.guard, tc.expected, func() uint32 {
				calls = append(calls, "check")
				return tc.current
			}, func() error {
				calls = append(calls, "write")
				return tc.writeErr
			}, nil)
			want := "check write"
			if tc.useRemote {
				want = "check"
			} else if !tc.guard {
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
		known           bool
		plain, wantRead bool
	}{
		{"consumed", 8, 8, true, true, false},
		{"new dictation", 8, 9, true, true, true},
		{"nothing consumed yet at boot", 0, 0, false, true, true},
		{"consumed zero at boot", 0, 0, true, true, false},
		{"files or image", 8, 9, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.seq
			reads := 0
			seq, units, err := readWinPasteSnapshotLocked(tc.consumed, tc.known, func() uint32 { return current }, func() bool {
				if tc.known && current == tc.consumed {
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
		skipped, err := replaceWinClipboardTextLocked(true, 18, func() uint32 { return current }, func() error {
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

// A freshly booted Windows desktop reports sequence 0 until the first copy.
// Writing a peer's text at that point must succeed and advance the sequence.
func TestWindowsClipboardConditionalWriteAtBoot(t *testing.T) {
	current := uint32(0)
	var observed uint32
	skipped, err := replaceWinClipboardTextLocked(true, 0, func() uint32 { return current }, func() error {
		current = 1
		return nil
	}, &observed)
	if err != nil || skipped || observed != 1 {
		t.Fatalf("observed=%d skipped=%v err=%v", observed, skipped, err)
	}
}

func TestWindowsClipboardPasteSnapshotFastPath(t *testing.T) {
	for _, tc := range []struct {
		name          string
		consumed, seq uint32
		known         bool
		wantOpen      bool
	}{
		{"unchanged skips open", 12, 12, true, false},
		{"nothing consumed opens", 0, 12, false, true},
		{"unknown at boot opens", 0, 0, false, true},
		{"consumed zero at boot skips open", 0, 0, true, false},
		{"changed sequence opens", 12, 13, true, true},
		{"reset sequence opens", 12, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := false
			seq, units, err := readWinPasteSnapshotFast(tc.consumed, tc.known, func() uint32 { return tc.seq }, func() (uint32, []uint16, error) {
				opened = true
				return tc.seq, nil, nil
			})
			if err != nil || opened != tc.wantOpen || seq != tc.seq || units != nil {
				t.Fatalf("opened=%v seq=%d units=%v err=%v", opened, seq, units, err)
			}
		})
	}
}

func TestWindowsClipboardPasteSnapshotNoTextIsOther(t *testing.T) {
	current := uint32(21)
	seq, units, err := readWinPasteSnapshotLocked(20, true, func() uint32 { return current }, func() bool {
		return true
	}, func() ([]uint16, error) {
		current = 22
		return nil, errClipboardNoText
	})
	if err != nil || seq != 22 || units != nil {
		t.Fatalf("seq=%d units=%v err=%v", seq, units, err)
	}
}
