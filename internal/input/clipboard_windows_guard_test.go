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
			})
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
