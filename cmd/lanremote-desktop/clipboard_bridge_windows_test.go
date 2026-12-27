package main

import (
	"context"
	"strings"
	"testing"

	"lanremote/internal/input"
)

type fakeClipboardBridge struct{ reads, writes int }

func (f *fakeClipboardBridge) ClipboardPasteSnapshot(_ context.Context, consumed uint32) (uint32, string, string, error) {
	f.reads++
	if consumed == 12 {
		return 12, "unchanged", "", nil
	}
	return 12, "text", "新内容", nil
}

func (f *fakeClipboardBridge) ClipboardWriteIfCurrent(_ context.Context, text string, expected uint32) (bool, uint32, error) {
	f.writes++
	if text != "新内容" || expected != 12 {
		return true, 12, nil
	}
	return false, 13, nil
}

func TestClipboardBridgeWindowsActions(t *testing.T) {
	var fake fakeClipboardBridge
	for _, tc := range []struct{ action, payload, want string }{
		{"paste-snapshot", "", `{"seq":"12","kind":"text","text":"新内容"}`},
		{"paste-snapshot", "12", `{"seq":"12","kind":"unchanged"}`},
		{"write-if-current", `{"expectedSeq":"12","text":"新内容"}`, `{"seq":"13","skipped":false}`},
		{"write-if-current", `{"expectedSeq":"11","text":"新内容"}`, `{"seq":"12","skipped":true}`},
		{"write-if-current", `{"expectedSeq":"","text":"新内容"}`, `{"seq":"","skipped":true}`},
		{"write-if-current", `{"expectedSeq":"0","text":"新内容"}`, `{"seq":"","skipped":true}`},
	} {
		got, err := clipboardTextAction(t.Context(), &fake, tc.action, tc.payload)
		if err != nil || got != tc.want {
			t.Fatalf("%s returned an unexpected bridge response", tc.action)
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
	if fake.reads != 2 || fake.writes != 2 {
		t.Fatalf("unexpected bridge calls: reads=%d writes=%d", fake.reads, fake.writes)
	}
}
