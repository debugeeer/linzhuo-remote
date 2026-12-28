package main

import (
	"context"
	"strings"
	"testing"

	"lanremote/internal/input"
)

type fakeClipboardBridge struct {
	reads, writes int
	seq           uint32
}

func (f *fakeClipboardBridge) ClipboardPasteSnapshot(_ context.Context, consumed uint32, known bool) (uint32, string, string, error) {
	f.reads++
	if known && consumed == f.seq {
		return f.seq, "unchanged", "", nil
	}
	return f.seq, "text", "新内容", nil
}

func (f *fakeClipboardBridge) ClipboardWriteIfCurrent(_ context.Context, text string, expected uint32) (bool, uint32, error) {
	f.writes++
	if text != "新内容" || expected != f.seq {
		return true, f.seq, nil
	}
	return false, f.seq + 1, nil
}

func TestClipboardBridgeWindowsActions(t *testing.T) {
	fake := fakeClipboardBridge{seq: 12}
	for _, tc := range []struct{ action, payload, want string }{
		{"paste-snapshot", "", `{"seq":"12","kind":"text","text":"新内容"}`},
		{"paste-snapshot", "12", `{"seq":"12","kind":"unchanged"}`},
		{"write-if-current", `{"expectedSeq":"12","text":"新内容"}`, `{"seq":"13","skipped":false}`},
		{"write-if-current", `{"expectedSeq":"11","text":"新内容"}`, `{"seq":"12","skipped":true}`},
		{"write-if-current", `{"expectedSeq":"","text":"新内容"}`, `{"seq":"","skipped":true}`},
		{"write-if-current", `{"expectedSeq":"0","text":"新内容"}`, `{"seq":"12","skipped":true}`},
	} {
		got, err := clipboardTextAction(t.Context(), &fake, tc.action, tc.payload)
		if err != nil || got != tc.want {
			t.Fatalf("%s %s returned %s", tc.action, tc.payload, got)
		}
	}
	for _, payload := range []string{
		`{"expectedSeq":"1","text":null}`, `{"text":"private"}`,
		`{"expectedSeq":"4294967296","text":"private"}`,
		`{"expectedSeq":"private","text":"private"}`,
		`{"expectedSeq":"12","text":"` + strings.Repeat("x", input.MaxClipboardBytes+1) + `"}`,
	} {
		got, err := clipboardTextAction(t.Context(), &fake, "write-if-current", payload)
		if err == nil || got != "" || strings.Contains(err.Error(), "private") {
			t.Fatal("accepted or echoed malformed clipboard input")
		}
	}
	if fake.reads != 2 || fake.writes != 3 {
		t.Fatalf("unexpected bridge calls: reads=%d writes=%d", fake.reads, fake.writes)
	}
}

// After a reboot Windows reports sequence 0 until something is copied.
// The bridge must report it, accept it back as consumed and allow a write.
func TestClipboardBridgeZeroSequenceAtBoot(t *testing.T) {
	fake := fakeClipboardBridge{seq: 0}
	for _, tc := range []struct{ action, payload, want string }{
		{"paste-snapshot", "", `{"seq":"0","kind":"text","text":"新内容"}`},
		{"paste-snapshot", "0", `{"seq":"0","kind":"unchanged"}`},
		{"write-if-current", `{"expectedSeq":"0","text":"新内容"}`, `{"seq":"1","skipped":false}`},
	} {
		got, err := clipboardTextAction(t.Context(), &fake, tc.action, tc.payload)
		if err != nil || got != tc.want {
			t.Fatalf("%s %s returned %s err=%v", tc.action, tc.payload, got, err)
		}
	}
}
