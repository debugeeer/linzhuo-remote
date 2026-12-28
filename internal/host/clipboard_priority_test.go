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
	zeroValid           bool
}

func (c *priorityClipboard) ClipboardZeroSeqValid() bool { return c.zeroValid }
func (c *priorityClipboard) ClipboardSeq() uint64       { return c.seq }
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

// Windows reports sequence 0 until the first copy after boot. A paste from
// the controller must still be written there, and the reply must carry 0.
func TestClipboardPriorityZeroSequenceAtBoot(t *testing.T) {
	for _, tc := range []struct {
		name      string
		zeroValid bool
		current   uint64
		keep      bool
	}{
		{"windows unchanged since boot", true, 0, false},
		{"windows first copy after focus", true, 1, true},
		{"untracked platform", false, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{ctx: t.Context()}
			s.recordClipboardSnapshot("focus", 0)
			device := &priorityClipboard{seq: tc.current, zeroValid: tc.zeroValid}
			var result clipboardResult
			s.runClipboard(device, "clipboard-paste", []byte(`{"anchor":"focus","text":"old"}`), &result)
			if result.Error != "" || device.overwritten == tc.keep || device.native != tc.keep {
				t.Fatalf("device %+v, result %+v", device, result)
			}
			if !tc.keep && (result.Seq == nil || *result.Seq != 0) {
				t.Fatalf("zero sequence was not reported: %+v", result.Seq)
			}
		})
	}
}

func TestClipboardSeqValueOmitsUntrackedZero(t *testing.T) {
	if clipboardSeqValue(&priorityClipboard{}, 0) != nil {
		t.Fatal("untracked zero must stay unknown")
	}
	if v := clipboardSeqValue(&priorityClipboard{zeroValid: true}, 0); v == nil || *v != 0 {
		t.Fatal("Windows zero must be reported")
	}
	if v := clipboardSeqValue(&priorityClipboard{}, 7); v == nil || *v != 7 {
		t.Fatal("nonzero sequence must be reported")
	}
}
