package input

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsClipboardSymbols(t *testing.T) {
	for _, procedure := range []*syscall.LazyProc{
		openClipboard, closeClipboard, emptyClipboard, getClipboardData, setClipboardData, clipboardSequence,
		countClipboardFormats, enumClipboardFormats, getClipboardFormatName, registerClipboardFormat, availableClipboardFormat,
		getClipboardOwner, getWindowThreadProcessId, createClipboardWindow, destroyClipboardWindow, getAsyncKeyState,
		setLastErrorClipboard, globalAlloc, globalFree, globalSize, globalLock, globalUnlock, moveMemory,
	} {
		if err := procedure.Find(); err != nil {
			t.Errorf("%s: %v", procedure.Name, err)
		}
	}
	for _, procedure := range []*windows.LazyProc{
		helperOpenInputDesktop, helperCloseDesktop, helperGetUserObjectInfo, helperQuerySessionInfo,
	} {
		if err := procedure.Find(); err != nil {
			t.Errorf("%s: %v", procedure.Name, err)
		}
	}
}

func TestWindowsSendInputABI(t *testing.T) {
	// WinUser.h: INPUT aligns its union and ULONG_PTR to the pointer size.
	var packet winInput
	var key winKeyboardInput
	wantSize, wantUnion, wantMouseExtra, wantKeyExtra := uintptr(28), uintptr(4), uintptr(20), uintptr(12)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		wantSize, wantUnion, wantMouseExtra, wantKeyExtra = 40, 8, 24, 16
	}
	if unsafe.Sizeof(packet) != wantSize || unsafe.Offsetof(packet.data) != wantUnion ||
		unsafe.Offsetof(packet.data.extraInfo) != wantMouseExtra || unsafe.Offsetof(key.extraInfo) != wantKeyExtra {
		t.Fatalf("unexpected INPUT layout: size=%d union=%d mouseExtra=%d keyExtra=%d",
			unsafe.Sizeof(packet), unsafe.Offsetof(packet.data), unsafe.Offsetof(packet.data.extraInfo), unsafe.Offsetof(key.extraInfo))
	}
}

func TestClipboardChordKeepsHeldControl(t *testing.T) {
	for _, ctrlHeld := range []bool{true, false} {
		packets := winClipboardChord(vkC, ctrlHeld)
		wantKeys := []uint16{vkLeftControl, vkC, vkC, vkLeftControl}
		wantScans := []uint16{scanLeftControl, scanC, scanC, scanLeftControl}
		if ctrlHeld {
			wantKeys = []uint16{vkC, vkC}
			wantScans = []uint16{scanC, scanC}
		}
		if len(packets) != len(wantKeys) {
			t.Fatalf("held Ctrl=%v: got %d packets, want %d", ctrlHeld, len(packets), len(wantKeys))
		}
		for i, packet := range packets {
			key := *(*winKeyboardInput)(unsafe.Pointer(&packet.data))
			if packet.kind != winKeyboard || key.virtualKey != wantKeys[i] || key.scan != wantScans[i] || (key.flags&winKeyUp != 0) != (i >= len(packets)/2) {
				t.Fatalf("held Ctrl=%v: unexpected packet %d: %+v", ctrlHeld, i, key)
			}
		}
	}
}

func TestClipboardCtrlHeldTracksControllerMapOnly(t *testing.T) {
	c := &Controller{keys: map[string]bool{}}
	if held, err := c.clipboardCtrlHeld("KeyC", vkC); err != nil || held {
		t.Fatalf("empty map: got held=%v err=%v, want false nil", held, err)
	}
	c.keys["ControlLeft"] = true
	if held, err := c.clipboardCtrlHeld("KeyC", vkC); err != nil || !held {
		t.Fatalf("ControlLeft held: got held=%v err=%v, want true nil", held, err)
	}
	delete(c.keys, "ControlLeft")
	c.keys["ShiftLeft"] = true
	if _, err := c.clipboardCtrlHeld("KeyC", vkC); err == nil {
		t.Fatal("ShiftLeft held: expected error")
	}
	delete(c.keys, "ShiftLeft")
	c.keys["KeyC"] = true
	if _, err := c.clipboardCtrlHeld("KeyC", vkC); err == nil {
		t.Fatal("KeyC held: expected error")
	}
}

func TestClipboardPartialSendReleasesOnlySynthesizedKeys(t *testing.T) {
	for sent, want := range []int{4, 3, 2, 3, 4} {
		if got := pendingClipboardRelease(sent, 2); got != want {
			t.Errorf("sent %d of 4: releases start at %d, want %d", sent, got, want)
		}
	}
	for sent, want := range []int{2, 1, 2} {
		if got := pendingClipboardRelease(sent, 1); got != want {
			t.Errorf("sent %d of 2: releases start at %d, want %d", sent, got, want)
		}
	}
}

func TestMouseReleaseMovesToFinalPositionFirst(t *testing.T) {
	packets := winButtonPackets(Event{X: 1, Y: 0.5, Button: 0}, true)
	if len(packets) != 2 || packets[0].data.flags != winMove|winAbsolute|winMoveNoCoalesce ||
		packets[0].data.x != 65535 || packets[0].data.y != 32768 || packets[1].data.flags != winButtons[0][1] {
		t.Fatalf("positioned button release packets = %+v", packets)
	}
	packets = winButtonPackets(Event{Button: 0}, false)
	if len(packets) != 1 || packets[0].data.flags != winButtons[0][1] {
		t.Fatalf("disconnect button release packets = %+v", packets)
	}
}

func TestEncodeWinDropFiles(t *testing.T) {
	buf, err := encodeWinDropFiles([]string{`C:\Users\demo\report.pdf`, `C:\Users\demo\图片.png`})
	if err != nil {
		t.Fatal(err)
	}
	header := *(*dropFilesHeader)(unsafe.Pointer(&buf[0]))
	if header.pFiles != 20 || header.fWide != 1 {
		t.Fatalf("unexpected DROPFILES header: %+v", header)
	}
	// Must end with double-null UTF-16LE terminator (4 zero bytes).
	if len(buf) < 24 || buf[len(buf)-1] != 0 || buf[len(buf)-2] != 0 || buf[len(buf)-3] != 0 || buf[len(buf)-4] != 0 {
		t.Fatalf("DROPFILES payload missing double-null UTF-16 terminator")
	}
	if _, err := encodeWinDropFiles([]string{`relative\file.txt`}); err == nil {
		t.Fatal("accepted relative path in CF_HDROP")
	}
}

func TestWinDropFilesRoundTripAboveFormerCountLimit(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for i := range 48 {
		path := filepath.Join(dir, fmt.Sprintf("文件-%02d.txt", i))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	raw, err := encodeWinDropFiles(paths)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeWinDropFiles(context.Background(), raw)
	if err != nil || !slices.Equal(got, paths) {
		t.Fatalf("decoded %d of %d clipboard paths: %v", len(got), len(paths), err)
	}
}

func TestWinDropFilesKeepFoldersAndMixedSelection(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "资料 📁")
	file := filepath.Join(dir, "说明.txt")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{
		{folder},
		{file, folder, filepath.Join(dir, "已移动")},
	} {
		raw, err := encodeWinDropFiles(paths)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeWinDropFiles(context.Background(), raw)
		if err != nil || !slices.Equal(got, paths) {
			t.Fatalf("clipboard selection = %q, %v, want %q", got, err, paths)
		}
	}
}

func TestWinDropFilesRejectPartialSelection(t *testing.T) {
	raw, err := encodeWinDropFiles([]string{t.TempDir(), t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	assertInvalid := func(data []byte) {
		t.Helper()
		if got, err := decodeWinDropFiles(context.Background(), data); err != errClipboardFileList || got != nil {
			t.Fatalf("expected invalid list, got %q, %v", got, err)
		}
	}
	assertInvalid(raw[:len(raw)-2])
	assertInvalid(raw[:len(raw)-6])
	// A lone high surrogate must not be replaced by U+FFFD in the source path.
	raw[len(raw)-6], raw[len(raw)-5] = 0, 0xd8
	assertInvalid(raw)
}

func TestReadWinClipboardSettledFallback(t *testing.T) {
	origDirect := readWinClipboardSnapshotAllFn
	userClipboardMu.Lock()
	origHelper := userSessionClipboardReader
	userClipboardMu.Unlock()
	t.Cleanup(func() {
		readWinClipboardSnapshotAllFn = origDirect
		userClipboardMu.Lock()
		userSessionClipboardReader = origHelper
		userClipboardMu.Unlock()
	})

	setHelper := func(fn func(context.Context) ([]string, string, []byte, string, error)) {
		userClipboardMu.Lock()
		userSessionClipboardReader = fn
		userClipboardMu.Unlock()
	}

	// 1. Direct read finds files -> helper must not run.
	called := 0
	readWinClipboardSnapshotAllFn = func(context.Context) ([]string, string, []byte, bool, error) {
		return []string{`C:\a.txt`}, "", nil, false, nil
	}
	setHelper(func(context.Context) ([]string, string, []byte, string, error) {
		called++
		return []string{`C:\wrong.txt`}, "", nil, "ok", nil
	})
	files, text, err := readWinClipboardSettled(context.Background())
	if err != nil || !slices.Equal(files, []string{`C:\a.txt`}) || text != "" || called != 0 {
		t.Fatalf("direct files case: got files=%q text=%q err=%v called=%d", files, text, err, called)
	}

	// 2. Direct read sees empty (e.g. LocalSystem count=0) -> helper returns files.
	readWinClipboardSnapshotAllFn = func(context.Context) ([]string, string, []byte, bool, error) {
		return nil, "", nil, true, nil
	}
	setHelper(func(context.Context) ([]string, string, []byte, string, error) {
		called++
		return []string{`D:\docs\demo.pdf`}, "", nil, "ok(limited:files=1)", nil
	})
	files, text, err = readWinClipboardSettled(context.Background())
	if err != nil || !slices.Equal(files, []string{`D:\docs\demo.pdf`}) || text != "" || called != 1 {
		t.Fatalf("empty fallback case: got files=%q text=%q err=%v called=%d", files, text, err, called)
	}

	// 3. Direct read hits Win32 access error -> helper still recovers files.
	readWinClipboardSnapshotAllFn = func(context.Context) ([]string, string, []byte, bool, error) {
		return nil, "", nil, false, errors.New("get clipboard files: access denied")
	}
	files, text, err = readWinClipboardSettled(context.Background())
	if err != nil || !slices.Equal(files, []string{`D:\docs\demo.pdf`}) || text != "" || called != 2 {
		t.Fatalf("error fallback case: got files=%q text=%q err=%v called=%d", files, text, err, called)
	}

	// 4. Direct read sees empty -> helper returns PNG screenshot image.
	samplePNG := makeTestPNG(t, 2, 2, func(x, y int) color.NRGBA {
		return color.NRGBA{R: 255, G: 0, B: 0, A: 255}
	})
	readWinClipboardSnapshotAllFn = func(context.Context) ([]string, string, []byte, bool, error) {
		return nil, "", nil, true, nil
	}
	setHelper(func(context.Context) ([]string, string, []byte, string, error) {
		called++
		return nil, "", samplePNG, "ok(limited:image=68)", nil
	})
	files, text, imgPNG, err := readWinClipboardSettledAll(context.Background())
	if err != nil || len(files) != 0 || text != "" || len(imgPNG) != len(samplePNG) || called != 3 {
		t.Fatalf("image fallback case: got files=%q text=%q img=%d err=%v called=%d", files, text, len(imgPNG), err, called)
	}

	// 5. Context canceled must not invoke helper.
	readWinClipboardSnapshotAllFn = func(context.Context) ([]string, string, []byte, bool, error) {
		return nil, "", nil, false, context.Canceled
	}
	files, text, err = readWinClipboardSettled(context.Background())
	if !errors.Is(err, context.Canceled) || files != nil || text != "" || called != 3 {
		t.Fatalf("canceled case: got files=%q text=%q err=%v called=%d", files, text, err, called)
	}
}

func TestSessionAllowsClipboardHelper(t *testing.T) {
	unlocked := helperSessionInfoPrefix{level: 1, sessionID: 1, state: windows.WTSActive, flags: clipboardSessionUnlocked}
	locked := helperSessionInfoPrefix{level: 1, sessionID: 1, state: windows.WTSActive, flags: 0}
	disconnected := helperSessionInfoPrefix{level: 1, sessionID: 1, state: windows.WTSDisconnected, flags: clipboardSessionUnlocked}

	if !sessionAllowsClipboardHelper(1, 1, "Default", unlocked, true) {
		t.Fatal("expected unlocked active console Default desktop to be allowed")
	}
	if !sessionAllowsClipboardHelper(1, 1, "default", helperSessionInfoPrefix{}, false) {
		t.Fatal("expected active Default desktop without WTSInfoEx to be allowed")
	}
	if sessionAllowsClipboardHelper(0, 0, "Default", unlocked, true) {
		t.Fatal("session 0 must not be allowed")
	}
	if sessionAllowsClipboardHelper(2, 1, "Default", unlocked, true) {
		t.Fatal("mismatched console session must not be allowed")
	}
	if sessionAllowsClipboardHelper(1, 1, "Winlogon", unlocked, true) {
		t.Fatal("Winlogon desktop must not be allowed")
	}
	if sessionAllowsClipboardHelper(1, 1, "Default", locked, true) {
		t.Fatal("locked session must not be allowed")
	}
	if sessionAllowsClipboardHelper(1, 1, "Default", disconnected, true) {
		t.Fatal("disconnected session must not be allowed")
	}
}

func TestRecentUserClipboardDiagMatchesSeq(t *testing.T) {
	recordUserClipboardDiag(153, "empty(limited:count=0)")
	if got := recentUserClipboardDiag(153); got != "empty(limited:count=0)" {
		t.Fatalf("same seq diag = %q, want empty(limited:count=0)", got)
	}
	if got := recentUserClipboardDiag(154); got != "" {
		t.Fatalf("different seq diag = %q, want empty", got)
	}
}
