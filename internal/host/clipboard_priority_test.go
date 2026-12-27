package host

import (
	"context"
	"strconv"
	"testing"
)

type priorityClipboard struct {
	clipboardDevice
	seq, checked        uint64
	native, overwritten bool
	lateChange          bool
}

func (c *priorityClipboard) ClipboardSeq() uint64 { return c.seq }
func (c *priorityClipboard) ClipboardSendPaste(context.Context) error {
	c.native = true
	return nil
}
func (c *priorityClipboard) ClipboardPaste(context.Context, string) error {
	c.overwritten = true
	return nil
}
func (c *priorityClipboard) ClipboardPasteIfUnchanged(_ context.Context, _ string, expected uint64) (bool, error) {
	c.checked = expected
	c.native, c.overwritten = c.lateChange, !c.lateChange
	return c.native, nil
}

func TestClipboardPriorityOnSameDesktop(t *testing.T) {
	for _, tc := range []struct {
		name             string
		current, checked uint64
		keep             bool
	}{
		{"unchanged", 17, 17, false},
		{"dictated", 18, 0, true},
		{"late", 17, 17, true},
		{"unavailable", 0, 0, true},
		{"expired", 17, 0, true},
		{"missing", 17, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{ctx: t.Context()}
			if tc.name != "missing" {
				s.recordClipboardSnapshot("focus", 17)
			}
			if tc.name == "expired" {
				for n := 0; n < maxClipboardSnapshots; n++ {
					s.recordClipboardSnapshot(strconv.Itoa(n), 18)
				}
			}
			device := &priorityClipboard{seq: tc.current, lateChange: tc.name == "late"}
			var result clipboardResult
			s.runClipboard(device, "clipboard-paste", []byte(`{"anchor":"focus","text":"old"}`), &result)
			if result.Error != "" || device.checked != tc.checked || device.overwritten == tc.keep || device.native != tc.keep || result.UsedRemote != tc.keep {
				t.Fatalf("device %+v, result %+v", device, result)
			}
		})
	}
}
