package input

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	cfDIB             = 8
	cfUnicodeText     = 13
	cfHDrop           = 15
	cfDIBV5           = 17
	gmemMoveable      = 0x0002
	hwndMessage       = ^uintptr(2) // HWND(-3)
	clipboardRetry    = 15 * time.Millisecond
	clipboardWait     = 700 * time.Millisecond
	clipboardCopyWait = 1500 * time.Millisecond
	clipboardSettle   = 250 * time.Millisecond
	vkControl         = 0x11
	vkLeftControl     = 0xa2
	vkC               = 0x43
	vkV               = 0x56
	scanLeftControl   = 0x1d
	scanC             = 0x2e
	scanV             = 0x2f
)

type dropFilesHeader struct {
	pFiles uint32
	ptX    int32
	ptY    int32
	fNC    uint32
	fWide  uint32
}

var (
	clipboardUser32          = syscall.NewLazyDLL("user32.dll")
	clipboardKernel          = syscall.NewLazyDLL("kernel32.dll")
	openClipboard            = clipboardUser32.NewProc("OpenClipboard")
	closeClipboard           = clipboardUser32.NewProc("CloseClipboard")
	emptyClipboard           = clipboardUser32.NewProc("EmptyClipboard")
	getClipboardData         = clipboardUser32.NewProc("GetClipboardData")
	setClipboardData         = clipboardUser32.NewProc("SetClipboardData")
	clipboardSequence        = clipboardUser32.NewProc("GetClipboardSequenceNumber")
	countClipboardFormats    = clipboardUser32.NewProc("CountClipboardFormats")
	enumClipboardFormats     = clipboardUser32.NewProc("EnumClipboardFormats")
	getClipboardFormatName   = clipboardUser32.NewProc("GetClipboardFormatNameW")
	registerClipboardFormat  = clipboardUser32.NewProc("RegisterClipboardFormatW")
	availableClipboardFormat = clipboardUser32.NewProc("IsClipboardFormatAvailable")
	getClipboardOwner        = clipboardUser32.NewProc("GetClipboardOwner")
	getWindowThreadProcessId = clipboardUser32.NewProc("GetWindowThreadProcessId")
	createClipboardWindow    = clipboardUser32.NewProc("CreateWindowExW")
	destroyClipboardWindow   = clipboardUser32.NewProc("DestroyWindow")
	getAsyncKeyState         = clipboardUser32.NewProc("GetAsyncKeyState")
	setLastErrorClipboard    = clipboardKernel.NewProc("SetLastError")
	globalAlloc              = clipboardKernel.NewProc("GlobalAlloc")
	globalFree               = clipboardKernel.NewProc("GlobalFree")
	globalSize               = clipboardKernel.NewProc("GlobalSize")
	globalLock               = clipboardKernel.NewProc("GlobalLock")
	globalUnlock             = clipboardKernel.NewProc("GlobalUnlock")
	moveMemory               = clipboardKernel.NewProc("RtlMoveMemory")

	clipboardOwnerClass  = [...]uint16{'S', 'T', 'A', 'T', 'I', 'C', 0}
	clipboardPNGName     = [...]uint16{'P', 'N', 'G', 0}
	clipboardImagePNGName = [...]uint16{'i', 'm', 'a', 'g', 'e', '/', 'p', 'n', 'g', 0}
	clipboardGate        = make(chan struct{}, 1)
	errClipboardNoText   = errors.New("the Windows clipboard contains no plain text")
	errClipboardNoFiles  = errors.New("the Windows clipboard contains no files")
	errClipboardFileList = errors.New("剪贴板文件列表无效，请重新复制")
	clipboardModifiers   = [...]struct {
		code string
		vk   uint16
	}{
		{"ShiftLeft", 0xa0}, {"ShiftRight", 0xa1},
		{"AltLeft", 0xa4}, {"AltRight", 0xa5},
		{"MetaLeft", 0x5b}, {"MetaRight", 0x5c},
	}
)

// ClipboardAvailable reports whether the host can request text clipboard operations.
func (*Controller) ClipboardAvailable() bool { return true }

// ClipboardSeq returns the lock-free Windows clipboard sequence number.
// It increments whenever any process modifies the clipboard.
func (*Controller) ClipboardSeq() uint64 {
	return uint64(clipboardSequenceNumber())
}

// ClipboardZeroSeqValid reports that sequence 0 is a real Windows value: the
// clipboard has not changed since boot. It must not be read as "unknown".
func (*Controller) ClipboardZeroSeqValid() bool { return true }

// ClipboardHasFiles reports without opening the clipboard whether CF_HDROP is present.
func (*Controller) ClipboardHasFiles() bool {
	available, _, _ := availableClipboardFormat.Call(cfHDrop)
	return available != 0
}

// ClipboardHasImage reports without opening the clipboard whether a screenshot
// or bitmap image format is available without competing plain text (e.g. Excel cells).
func (*Controller) ClipboardHasImage() bool {
	if available, _, _ := availableClipboardFormat.Call(cfUnicodeText); available != 0 {
		return false
	}
	return winClipboardHasImageFormat()
}

func winClipboardFormatID(name *uint16) uintptr {
	if registerClipboardFormat.Find() != nil {
		return 0
	}
	id, _, _ := registerClipboardFormat.Call(uintptr(unsafe.Pointer(name)))
	return id
}

func winClipboardHasImageFormat() bool {
	for _, fmtID := range winImageFormatOrder() {
		if fmtID == 0 {
			continue
		}
		if available, _, _ := availableClipboardFormat.Call(fmtID); available != 0 {
			return true
		}
	}
	return false
}

func winImageFormatOrder() [4]uintptr {
	return [4]uintptr{
		winClipboardFormatID(&clipboardPNGName[0]),
		winClipboardFormatID(&clipboardImagePNGName[0]),
		cfDIBV5,
		cfDIB,
	}
}

// ClipboardSendPaste sends Ctrl+V to the focused window without modifying the clipboard.
func (c *Controller) ClipboardSendPaste(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ctrlHeld, err := c.clipboardCtrlHeld("KeyV", vkV)
	if err != nil {
		return err
	}
	return c.sendClipboardChord(vkV, ctrlHeld)
}

// ClipboardRead reads the current plain text once.
// Returns "", nil when the clipboard is empty or holds non-text formats (such as images).
func (*Controller) ClipboardRead(ctx context.Context) (string, error) {
	if err := acquireWinClipboard(ctx); err != nil {
		return "", err
	}
	text, err := readWinClipboard(ctx)
	releaseWinClipboard()
	if errors.Is(err, errClipboardNoText) {
		if helper := currentUserClipboardReader(); helper != nil {
			_, uText, _, _, uErr := helper(ctx)
			if uErr != nil {
				return "", uErr
			}
			return uText, nil
		}
		return "", nil
	}
	return text, err
}

// ClipboardPasteSnapshot copies the selected text and sequence under one
// OpenClipboard. Conversion to UTF-8 happens after releasing the clipboard.
//
// Windows reports sequence 0 until the first clipboard change after boot.
// That is a valid value, not an error. known=false means the caller has not
// consumed any sequence yet.
func (c *Controller) ClipboardPasteSnapshot(ctx context.Context, consumed uint32, known bool) (seq uint32, kind, text string, err error) {
	seq, units, err := c.readWinPasteSnapshot(ctx, consumed, known)
	if err != nil {
		return 0, "", "", err
	}
	if known && seq == consumed {
		return seq, "unchanged", "", nil
	}
	if units == nil {
		return seq, "other", "", nil
	}
	text, err = decodeWinClipboard(units)
	if err != nil {
		return 0, "", "", err
	}
	if text == "" {
		return seq, "other", "", nil
	}
	return seq, "text", text, nil
}

func (c *Controller) readWinPasteSnapshot(ctx context.Context, consumed uint32, known bool) (uint32, []uint16, error) {
	return readWinPasteSnapshotFast(consumed, known, clipboardSequenceNumber, func() (uint32, []uint16, error) {
		if err := acquireWinClipboard(ctx); err != nil {
			return 0, nil, err
		}
		defer releaseWinClipboard()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := waitOpenClipboard(ctx, 0); err != nil {
			return 0, nil, err
		}
		defer closeClipboard.Call()
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		return readWinPasteSnapshotLocked(consumed, known, clipboardSequenceNumber, func() bool {
			// Files take precedence. As in ClipboardHasImage, a bitmap with
			// Unicode text (e.g. a copied spreadsheet cell) is treated as text.
			available, _, _ := availableClipboardFormat.Call(cfUnicodeText)
			return available != 0 && !c.ClipboardHasFiles()
		}, readWinClipboardUnitsLocked)
	})
}

// An unchanged sequence needs no OpenClipboard. This keeps a busy clipboard
// owner from turning a repeated Ctrl+V into an error.
func readWinPasteSnapshotFast(consumed uint32, known bool, sequence func() uint32, openAndRead func() (uint32, []uint16, error)) (uint32, []uint16, error) {
	if known && sequence() == consumed {
		return consumed, nil, nil
	}
	return openAndRead()
}

func readWinPasteSnapshotLocked(consumed uint32, known bool, sequence func() uint32, plainText func() bool, read func() ([]uint16, error)) (uint32, []uint16, error) {
	seq := sequence()
	if (known && seq == consumed) || !plainText() {
		return seq, nil, nil
	}
	units, err := read()
	if errors.Is(err, errClipboardNoText) {
		return sequence(), nil, nil
	}
	// Delayed rendering may advance the sequence during GetClipboardData.
	return sequence(), units, err
}

// ClipboardWrite replaces the clipboard with the supplied plain text.
func (*Controller) ClipboardWrite(ctx context.Context, text string) error {
	units, err := encodeWinClipboard(text)
	if err != nil {
		return err
	}
	return setLocalClipboard(ctx, units)
}

// ClipboardWriteIfCurrent writes only if the sequence still equals expected
// (0 included: no change since boot). Callers without a sequence must not
// call it. Return the observed sequence before releasing the clipboard.
func (*Controller) ClipboardWriteIfCurrent(ctx context.Context, text string, expected uint32) (skipped bool, seq uint32, err error) {
	units, err := encodeWinClipboard(text)
	if err != nil {
		return false, 0, err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return false, 0, err
	}
	defer releaseWinClipboard()
	skipped, err = writeWinClipboard(ctx, units, true, expected, &seq)
	return skipped, seq, err
}

func (*Controller) ClipboardWriteReport(ctx context.Context, text string) error {
	units, err := encodeLocalReport(text)
	if err != nil {
		return err
	}
	return setLocalClipboard(ctx, units)
}

func setLocalClipboard(ctx context.Context, units []uint16) error {
	if err := acquireWinClipboard(ctx); err != nil {
		return err
	}
	defer releaseWinClipboard()
	_, err := writeWinClipboard(ctx, units, false, 0, nil)
	return err
}

// ClipboardPaste replaces the clipboard and sends Ctrl+V to the focused window.
func (c *Controller) ClipboardPaste(ctx context.Context, text string) error {
	_, err := c.pasteWinClipboardText(ctx, text, false, 0)
	return err
}

// ClipboardPasteIfUnchanged preserves newer text copied on the controlled PC.
// Sequence 0 is valid (no change since boot). A changed sequence selects the
// existing clipboard for the same native paste.
func (c *Controller) ClipboardPasteIfUnchanged(ctx context.Context, text string, expected uint64) (usedRemote bool, err error) {
	if expected != uint64(uint32(expected)) {
		return false, errors.New("invalid Windows clipboard sequence")
	}
	return c.pasteWinClipboardText(ctx, text, true, uint32(expected))
}

func (c *Controller) pasteWinClipboardText(ctx context.Context, text string, guard bool, expected uint32) (bool, error) {
	units, err := encodeWinClipboard(text)
	if err != nil {
		return false, err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return false, err
	}
	defer releaseWinClipboard()

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.clipboardCtrlHeld("KeyV", vkV); err != nil {
		return false, err
	}
	useRemote, err := writeWinClipboard(ctx, units, guard, expected, nil)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ctrlHeld, err := c.clipboardCtrlHeld("KeyV", vkV)
	if err != nil {
		return false, err
	}
	return useRemote, c.sendClipboardChord(vkV, ctrlHeld)
}

// ClipboardCopy sends Ctrl+C to the focused window and returns newly copied text.
func (c *Controller) ClipboardCopy(ctx context.Context) (string, error) {
	text, _, err := c.ClipboardCopyAny(ctx)
	return text, err
}

// ClipboardReadFiles reads file and folder paths from Windows CF_HDROP.
// Returns nil, nil when the clipboard does not contain files.
func (*Controller) ClipboardReadFiles(ctx context.Context) ([]string, error) {
	if err := acquireWinClipboard(ctx); err != nil {
		return nil, err
	}
	files, err := readWinClipboardFiles(ctx)
	releaseWinClipboard()
	if errors.Is(err, errClipboardNoFiles) {
		if helper := currentUserClipboardReader(); helper != nil {
			uFiles, _, _, _, uErr := helper(ctx)
			if uErr != nil {
				return nil, uErr
			}
			return uFiles, nil
		}
		return nil, nil
	}
	return files, err
}

// ClipboardWriteFiles replaces the Windows clipboard with CF_HDROP file paths.
func (*Controller) ClipboardWriteFiles(ctx context.Context, paths []string) error {
	payload, err := encodeWinDropFiles(paths)
	if err != nil {
		return err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return err
	}
	defer releaseWinClipboard()
	return writeWinClipboardDropFiles(ctx, payload)
}

// ClipboardPasteFiles places file paths into CF_HDROP and sends Ctrl+V to the focused window.
func (c *Controller) ClipboardPasteFiles(ctx context.Context, paths []string) error {
	payload, err := encodeWinDropFiles(paths)
	if err != nil {
		return err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return err
	}
	defer releaseWinClipboard()

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.clipboardCtrlHeld("KeyV", vkV); err != nil {
		return err
	}
	if err := writeWinClipboardDropFiles(ctx, payload); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctrlHeld, err := c.clipboardCtrlHeld("KeyV", vkV)
	if err != nil {
		return err
	}
	return c.sendClipboardChord(vkV, ctrlHeld)
}

// ClipboardReadImage reads a screenshot or bitmap image from the Windows
// clipboard as PNG bytes. Returns nil, nil when no image is present.
func (*Controller) ClipboardReadImage(ctx context.Context) ([]byte, error) {
	if err := acquireWinClipboard(ctx); err != nil {
		return nil, err
	}
	imgPNG, err := readWinClipboardImage(ctx)
	releaseWinClipboard()
	if errors.Is(err, errClipboardNoImage) {
		if helper := currentUserClipboardReader(); helper != nil {
			_, _, uImg, _, uErr := helper(ctx)
			if uErr != nil {
				return nil, uErr
			}
			return uImg, nil
		}
		return nil, nil
	}
	return imgPNG, err
}

// ClipboardWriteImage writes both PNG and CF_DIB formats to the Windows clipboard
// so modern apps (Chrome, WeChat, Office, Notion) and legacy Win32 apps (Paint)
// can paste screenshots natively.
func (*Controller) ClipboardWriteImage(ctx context.Context, pngBytes []byte) error {
	dib, err := EncodePNGToDIB(pngBytes)
	if err != nil {
		return err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return err
	}
	defer releaseWinClipboard()
	return writeWinClipboardImage(ctx, pngBytes, dib)
}

// ClipboardPasteImage replaces the clipboard with the PNG/CF_DIB image and sends Ctrl+V.
func (c *Controller) ClipboardPasteImage(ctx context.Context, pngBytes []byte) error {
	dib, err := EncodePNGToDIB(pngBytes)
	if err != nil {
		return err
	}
	if err := acquireWinClipboard(ctx); err != nil {
		return err
	}
	defer releaseWinClipboard()

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.clipboardCtrlHeld("KeyV", vkV); err != nil {
		return err
	}
	if err := writeWinClipboardImage(ctx, pngBytes, dib); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctrlHeld, err := c.clipboardCtrlHeld("KeyV", vkV)
	if err != nil {
		return err
	}
	return c.sendClipboardChord(vkV, ctrlHeld)
}

// ClipboardCopyAny sends Ctrl+C and returns either copied file paths (CF_HDROP) or plain text.
func (c *Controller) ClipboardCopyAny(ctx context.Context) (string, []string, error) {
	before, err := c.ClipboardBeginCopy(ctx)
	if err != nil {
		return "", nil, err
	}
	return c.ClipboardWaitCopy(ctx, before)
}

// ClipboardProbe checks whether the Windows clipboard changed since knownSeq
// without injecting any keystroke, returning files or plain text if changed.
func (c *Controller) ClipboardProbe(ctx context.Context, knownSeq uint64) (uint64, string, []string, bool, error) {
	seq, text, files, _, changed, err := c.ClipboardProbeWithImage(ctx, knownSeq)
	if err != nil || !changed || (len(files) == 0 && text == "") {
		return seq, "", nil, false, err
	}
	return seq, text, files, true, nil
}

// ClipboardProbeWithImage checks whether the Windows clipboard changed since
// knownSeq without injecting any keystroke, returning files, text, or a PNG image.
func (c *Controller) ClipboardProbeWithImage(ctx context.Context, knownSeq uint64) (uint64, string, []string, []byte, bool, error) {
	cur := c.ClipboardSeq()
	if cur == 0 || (knownSeq != 0 && cur == knownSeq) {
		return cur, "", nil, nil, false, nil
	}
	files, text, imgPNG, err := readWinClipboardSettledAll(ctx)
	if err != nil {
		return cur, "", nil, nil, false, err
	}
	if len(files) > 0 {
		return cur, "", files, nil, true, nil
	}
	if text != "" {
		return cur, text, nil, nil, true, nil
	}
	if len(imgPNG) > 0 {
		return cur, "", nil, imgPNG, true, nil
	}
	return cur, "", nil, nil, false, nil
}

// ClipboardBeginCopy captures the current Windows clipboard sequence number and sends Ctrl+C.
// Callers may then wait for the clipboard to update asynchronously via ClipboardWaitCopy so
// subsequent pointer/keyboard events are never blocked if Ctrl+C does not modify the clipboard.
func (c *Controller) ClipboardBeginCopy(ctx context.Context) (uint64, error) {
	before, err := c.beginClipboardCopy(ctx)
	return uint64(before), err
}

// ClipboardWaitCopy waits for the Windows clipboard sequence number to advance past before
// and then reads newly copied files or plain text.
func (c *Controller) ClipboardWaitCopy(ctx context.Context, before uint64) (string, []string, error) {
	text, files, _, err := c.ClipboardWaitCopyWithImage(ctx, before)
	return text, files, err
}

// ClipboardWaitCopyWithImage waits for the Windows clipboard sequence number to advance
// past before and returns newly copied files, plain text, or a PNG screenshot.
func (c *Controller) ClipboardWaitCopyWithImage(ctx context.Context, before uint64) (string, []string, []byte, error) {
	wantChangedFrom := uint32(before)
	deadline := time.NewTimer(clipboardCopyWait)
	defer deadline.Stop()
	poll := time.NewTicker(clipboardRetry)
	defer poll.Stop()
	var settleStart time.Time
	for {
		cur := clipboardSequenceNumber()
		if cur != wantChangedFrom {
			files, text, imgPNG, _, err := readWinClipboardSnapshotAllFn(ctx)
			if err != nil {
				return "", nil, nil, err
			}
			if len(files) > 0 {
				return "", files, nil, nil
			}
			if text != "" {
				return text, nil, nil, nil
			}
			if len(imgPNG) > 0 {
				return "", nil, imgPNG, nil
			}
			// Some apps (Explorer OleSetClipboard, Chromium/Electron, Office) empty the
			// clipboard or write intermediate OLE/shell formats before CF_HDROP,
			// CF_UNICODETEXT, or CF_DIB/PNG becomes available. Wait briefly for formats
			// to settle before concluding this copy contains no supported payload.
			if settleStart.IsZero() {
				settleStart = time.Now()
			}
			wantChangedFrom = cur
		}
		if !settleStart.IsZero() && time.Since(settleStart) >= clipboardSettle {
			files, text, imgPNG, err := readWinClipboardSettledAll(ctx)
			if err != nil {
				return "", nil, nil, err
			}
			if len(files) > 0 {
				return "", files, nil, nil
			}
			if text != "" {
				return text, nil, nil, nil
			}
			if len(imgPNG) > 0 {
				return "", nil, imgPNG, nil
			}
			return "", nil, nil, nil
		}
		select {
		case <-ctx.Done():
			return "", nil, nil, ctx.Err()
		case <-deadline.C:
			if !settleStart.IsZero() {
				files, text, imgPNG, err := readWinClipboardSettledAll(ctx)
				if err != nil {
					return "", nil, nil, err
				}
				if len(files) > 0 {
					return "", files, nil, nil
				}
				if text != "" {
					return text, nil, nil, nil
				}
				if len(imgPNG) > 0 {
					return "", nil, imgPNG, nil
				}
				return "", nil, nil, nil
			}
			return "", nil, nil, ErrClipboardUnchanged
		case <-poll.C:
		}
	}
}

// ClipboardFormatSummary returns a sanitized summary of currently available Windows
// clipboard format IDs/names for diagnostics, without exposing clipboard contents.
func (*Controller) ClipboardFormatSummary(ctx context.Context) string {
	seq := uint64(clipboardSequenceNumber())
	summary := "busy"
	if err := acquireWinClipboard(ctx); err == nil {
		func() {
			defer releaseWinClipboard()
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			if err := waitOpenClipboard(ctx, 0); err != nil {
				summary = "open-err"
				return
			}
			defer closeClipboard.Call()
			summary = describeWinClipboardLocked()
		}()
	}
	if helperDiag := recentUserClipboardDiag(seq); helperDiag != "" {
		return summary + " userHelper=" + helperDiag
	}
	return summary
}

func describeWinClipboardLocked() string {
	if setLastErrorClipboard.Find() == nil {
		_, _, _ = setLastErrorClipboard.Call(0)
	}
	count, _, countErr := countClipboardFormats.Call()
	ownerPid := clipboardOwnerPID()
	if count == 0 {
		if setLastErrorClipboard.Find() == nil {
			_, _, _ = setLastErrorClipboard.Call(0)
		}
		enum0, _, enumErr := enumClipboardFormats.Call(0)
		if setLastErrorClipboard.Find() == nil {
			_, _, _ = setLastErrorClipboard.Call(0)
		}
		hdropAvail, _, hdropErr := availableClipboardFormat.Call(cfHDrop)
		return fmt.Sprintf("count=0(err=%d,enum0=%d/err=%d,hdrop=%d/err=%d,ownerPid=%d)",
			errnoCode(countErr), enum0, errnoCode(enumErr), hdropAvail, errnoCode(hdropErr), ownerPid)
	}
	var names []string
	var fmtID uintptr
	for len(names) < 8 {
		next, _, _ := enumClipboardFormats.Call(fmtID)
		if next == 0 {
			break
		}
		fmtID = next
		names = append(names, describeWinClipboardFormat(uint32(next)))
	}
	return fmt.Sprintf("count=%d [%s] ownerPid=%d", count, strings.Join(names, ","), ownerPid)
}

func clipboardOwnerPID() uint32 {
	if getClipboardOwner.Find() != nil || getWindowThreadProcessId.Find() != nil {
		return 0
	}
	hwnd, _, _ := getClipboardOwner.Call()
	if hwnd == 0 {
		return 0
	}
	var pid uint32
	_, _, _ = getWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func errnoCode(err error) uintptr {
	if errno, ok := err.(syscall.Errno); ok {
		return uintptr(errno)
	}
	return 0
}

func describeWinClipboardFormat(id uint32) string {
	switch id {
	case 1:
		return "CF_TEXT"
	case 2:
		return "CF_BITMAP"
	case 7:
		return "CF_OEMTEXT"
	case 8:
		return "CF_DIB"
	case cfUnicodeText:
		return "CF_UNICODETEXT"
	case cfHDrop:
		return "CF_HDROP"
	case 16:
		return "CF_LOCALE"
	case 17:
		return "CF_DIBV5"
	}
	var buf [64]uint16
	n, _, _ := getClipboardFormatName.Call(uintptr(id), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > 0 && n < uintptr(len(buf)) {
		return string(utf16.Decode(buf[:n]))
	}
	return fmt.Sprintf("fmt#%d", id)
}

var readWinClipboardSnapshotFn = readWinClipboardSnapshot
var readWinClipboardSnapshotAllFn = readWinClipboardSnapshotAll

func readWinClipboardSettled(ctx context.Context) (files []string, text string, err error) {
	files, text, _, err = readWinClipboardSettledAll(ctx)
	return files, text, err
}

func readWinClipboardSettledAll(ctx context.Context) (files []string, text string, imgPNG []byte, err error) {
	if readWinClipboardSnapshotFn != nil {
		// Preserve compatibility with tests that hook readWinClipboardSnapshotFn directly.
		files, text, imgPNG, _, err = readWinClipboardSnapshotAllFn(ctx)
	}
	if err == nil && (len(files) > 0 || text != "" || len(imgPNG) > 0) {
		return files, text, imgPNG, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errClipboardFileList) {
		return nil, "", nil, err
	}
	if helper := currentUserClipboardReader(); helper != nil {
		uFiles, uText, uImg, _, uErr := helper(ctx)
		if uErr == nil && (len(uFiles) > 0 || uText != "" || len(uImg) > 0) {
			return uFiles, uText, uImg, nil
		}
		if uErr != nil && err == nil {
			return nil, "", nil, uErr
		}
	}
	return nil, "", nil, err
}

func readWinClipboardSnapshot(ctx context.Context) (files []string, text string, empty bool, err error) {
	files, text, _, empty, err = readWinClipboardSnapshotAll(ctx)
	return files, text, empty, err
}

func readWinClipboardSnapshotAll(ctx context.Context) (files []string, text string, imgPNG []byte, empty bool, err error) {
	if err := acquireWinClipboard(ctx); err != nil {
		return nil, "", nil, false, err
	}
	defer releaseWinClipboard()
	files, text, imgPNG, empty, _, err = readWinClipboardSnapshotDetailed(ctx)
	return files, text, imgPNG, empty, err
}

func readWinClipboardSnapshotDetailed(ctx context.Context) (files []string, text string, imgPNG []byte, empty bool, formats string, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return nil, "", nil, false, "open-err", err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return nil, "", nil, false, "canceled", err
	}
	hasTextFormat := false
	if available, _, _ := availableClipboardFormat.Call(cfUnicodeText); available != 0 {
		hasTextFormat = true
	}
	rawDrop, ferr := readWinDropFilesLocked()
	if ferr == nil {
		files, ferr = decodeWinDropFiles(ctx, rawDrop)
		if ferr == nil && len(files) > 0 {
			// Apps like WeChat / QQ screenshots place BOTH a single temp CF_HDROP
			// image file AND CF_DIB/PNG without CF_UNICODETEXT. Prefer native PNG
			// image sync so pasting works instantaneously in Paint, Chrome, Notion,
			// Word, and WeChat without a file-speed prompt. Explorer copies never
			// set CF_DIB/PNG and keep exact file/folder transfer behavior.
			if len(files) == 1 && !hasTextFormat && winClipboardHasImageFormat() {
				if pngData, ierr := readWinClipboardImageLocked(); ierr == nil && len(pngData) > 0 {
					return nil, "", pngData, false, "", nil
				}
			}
			return files, "", nil, false, "", nil
		}
	}
	if ferr != nil && !errors.Is(ferr, errClipboardNoFiles) {
		return nil, "", nil, false, "", ferr
	}
	units, terr := readWinClipboardUnitsLocked()
	if terr == nil {
		text, terr = decodeWinClipboard(units)
		if terr != nil {
			return nil, "", nil, false, "", terr
		}
		if text != "" {
			return nil, text, nil, false, "", nil
		}
	} else if !errors.Is(terr, errClipboardNoText) {
		return nil, "", nil, false, "", terr
	}
	imgPNG, ierr := readWinClipboardImageLocked()
	if ierr == nil && len(imgPNG) > 0 {
		return nil, "", imgPNG, false, "", nil
	}
	if ierr != nil && !errors.Is(ierr, errClipboardNoImage) {
		return nil, "", nil, false, describeWinClipboardLocked(), ierr
	}
	count, _, _ := countClipboardFormats.Call()
	return nil, "", nil, count == 0, describeWinClipboardLocked(), nil
}

func (c *Controller) beginClipboardCopy(ctx context.Context) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	ctrlHeld, err := c.clipboardCtrlHeld("KeyC", vkC)
	if err != nil {
		return 0, err
	}
	before := clipboardSequenceNumber()
	return before, c.sendClipboardChord(vkC, ctrlHeld)
}

func (c *Controller) clipboardCtrlHeld(code string, _ uint16) (bool, error) {
	// Rely on the controller's own synchronous key map rather than GetAsyncKeyState.
	// The viewer releases ControlLeft immediately before sending clipboard-copy/paste;
	// SendInput processes that keyup asynchronously in win32k, so GetAsyncKeyState can
	// still report VK_CONTROL pressed and trick winClipboardChord into omitting LCtrl,
	// turning Ctrl+C into a literal 'c' keystroke.
	for _, modifier := range clipboardModifiers {
		if c.keys[modifier.code] {
			return false, errors.New("release Shift, Alt or the Windows key before using the remote clipboard")
		}
	}
	if c.keys[code] {
		return false, errors.New("release C or V before using the remote clipboard")
	}
	return c.keys["ControlLeft"] || c.keys["ControlRight"], nil
}

func (c *Controller) sendClipboardChord(key uint16, ctrlHeld bool) error {
	packets := winClipboardChord(key, ctrlHeld)
	sent, err := c.native.sendBatch(packets)
	if err == nil {
		return nil
	}
	// If a partial SendInput call pressed anything, release only those keys.
	firstRelease := pendingClipboardRelease(sent, len(packets)/2)
	return errors.Join(err, c.native.send(packets[firstRelease:]...))
}

func winClipboardScan(vk uint16) uint16 {
	switch vk {
	case vkLeftControl:
		return scanLeftControl
	case vkC:
		return scanC
	case vkV:
		return scanV
	default:
		return 0
	}
}

func winClipboardChord(key uint16, ctrlHeld bool) []winInput {
	keyScan := winClipboardScan(key)
	down := winKeyboardPacket(winKeyboardInput{virtualKey: key, scan: keyScan})
	up := winKeyboardPacket(winKeyboardInput{virtualKey: key, scan: keyScan, flags: winKeyUp})
	if ctrlHeld {
		return []winInput{down, up}
	}
	ctrlDown := winKeyboardPacket(winKeyboardInput{virtualKey: vkLeftControl, scan: scanLeftControl})
	ctrlUp := winKeyboardPacket(winKeyboardInput{virtualKey: vkLeftControl, scan: scanLeftControl, flags: winKeyUp})
	return []winInput{ctrlDown, down, up, ctrlUp}
}

func pendingClipboardRelease(sent, presses int) int {
	downs := min(sent, presses)
	ups := max(0, sent-presses)
	return 2*presses - (downs - ups)
}

func winAsyncKeyPressed(vk uint16) bool {
	state, _, _ := getAsyncKeyState.Call(uintptr(vk))
	return state&0x8000 != 0
}

func clipboardSequenceNumber() uint32 {
	sequence, _, _ := clipboardSequence.Call()
	return uint32(sequence)
}

func acquireWinClipboard(ctx context.Context) error {
	select {
	case clipboardGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			releaseWinClipboard()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseWinClipboard() { <-clipboardGate }

// guard=false is reserved for unconditional local writes and legacy pastes.
// With guard=true, a changed sequence returns true: paste without replacing.
func writeWinClipboard(ctx context.Context, units []uint16, guard bool, expected uint32, observed *uint32) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, _, err := createClipboardWindow.Call(0, uintptr(unsafe.Pointer(&clipboardOwnerClass[0])), 0,
		0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return false, winClipboardError("create clipboard owner window", err)
	}
	defer destroyClipboardWindow.Call(hwnd)

	bytes := uintptr(len(units)) * unsafe.Sizeof(units[0])
	handle, _, err := globalAlloc.Call(gmemMoveable, bytes)
	if handle == 0 {
		return false, winClipboardError("allocate clipboard text", err)
	}
	defer func() {
		if handle != 0 {
			globalFree.Call(handle)
		}
	}()
	data, _, err := globalLock.Call(handle)
	if data == 0 {
		return false, winClipboardError("lock clipboard text", err)
	}
	moveMemory.Call(data, uintptr(unsafe.Pointer(&units[0])), bytes)
	globalUnlock.Call(handle)
	if err := waitOpenClipboard(ctx, hwnd); err != nil {
		if guard && ctx.Err() == nil {
			return true, nil
		}
		return false, err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return replaceWinClipboardTextLocked(guard, expected, clipboardSequenceNumber, func() error {
		if emptied, _, err := emptyClipboard.Call(); emptied == 0 {
			return winClipboardError("empty clipboard", err)
		}
		if set, _, err := setClipboardData.Call(cfUnicodeText, handle); set == 0 {
			return winClipboardError("set clipboard text", err)
		}
		// SetClipboardData transfers the global memory handle to Windows.
		handle = 0
		return nil
	}, observed)
}

// Check while OpenClipboard excludes other writers. A preflight check alone
// can miss a new local copy while waiting to acquire the Windows clipboard.
func replaceWinClipboardTextLocked(guard bool, expected uint32, sequence func() uint32, replace func() error, observed *uint32) (bool, error) {
	if guard {
		if current := sequence(); current != expected {
			if observed != nil {
				*observed = current
			}
			return true, nil
		}
	}
	if err := replace(); err != nil {
		return false, err
	}
	if observed != nil {
		*observed = sequence()
	}
	return false, nil
}

func readWinClipboard(ctx context.Context) (string, error) {
	units, err := readWinClipboardUnits(ctx)
	if err != nil {
		return "", err
	}
	return decodeWinClipboard(units)
}

func readWinClipboardUnits(ctx context.Context) ([]uint16, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return nil, err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readWinClipboardUnitsLocked()
}

func readWinClipboardUnitsLocked() ([]uint16, error) {
	if available, _, _ := availableClipboardFormat.Call(cfUnicodeText); available == 0 {
		return nil, errClipboardNoText
	}
	handle, _, err := getClipboardData.Call(cfUnicodeText)
	if handle == 0 {
		return nil, winClipboardError("get clipboard text", err)
	}
	size, _, _ := globalSize.Call(handle)
	if size == 0 {
		return nil, errClipboardNoText
	}
	if size < 2 {
		return nil, errClipboardInvalid
	}
	data, _, err := globalLock.Call(handle)
	if data == 0 {
		return nil, winClipboardError("lock clipboard text", err)
	}
	defer globalUnlock.Call(handle)
	units := make([]uint16, min(size/2, maxClipboardUnits))
	moveMemory.Call(uintptr(unsafe.Pointer(&units[0])), data, uintptr(len(units))*2)
	return units, nil
}

func waitOpenClipboard(ctx context.Context, owner uintptr) error {
	deadline := time.NewTimer(clipboardWait)
	defer deadline.Stop()
	retry := time.NewTicker(clipboardRetry)
	defer retry.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		opened, _, err := openClipboard.Call(owner)
		if opened != 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return winClipboardError("open the busy Windows clipboard", err)
		case <-retry.C:
		}
	}
}

func winClipboardError(operation string, err error) error {
	if err == nil || err == syscall.Errno(0) {
		return errors.New(operation + " failed")
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func encodeWinDropFiles(paths []string) ([]byte, error) {
	if len(paths) == 0 {
		return nil, errors.New("没有可写入剪贴板的文件")
	}
	var units []uint16
	for _, raw := range paths {
		clean := filepath.Clean(raw)
		if clean == "" || !filepath.IsAbs(clean) || strings.ContainsRune(clean, 0) {
			return nil, errors.New("剪贴板文件路径无效")
		}
		units = append(units, utf16.Encode([]rune(clean))...)
		units = append(units, 0)
	}
	units = append(units, 0)

	headerSize := int(unsafe.Sizeof(dropFilesHeader{}))
	buf := make([]byte, headerSize+len(units)*2)
	header := (*dropFilesHeader)(unsafe.Pointer(&buf[0]))
	header.pFiles = uint32(headerSize)
	header.fWide = 1
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[headerSize])), len(units))
	copy(dst, units)
	return buf, nil
}

func writeWinClipboardDropFiles(ctx context.Context, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, _, err := createClipboardWindow.Call(0, uintptr(unsafe.Pointer(&clipboardOwnerClass[0])), 0,
		0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return winClipboardError("create clipboard owner window", err)
	}
	defer destroyClipboardWindow.Call(hwnd)

	handle, _, err := globalAlloc.Call(gmemMoveable, uintptr(len(payload)))
	if handle == 0 {
		return winClipboardError("allocate clipboard files", err)
	}
	defer func() {
		if handle != 0 {
			globalFree.Call(handle)
		}
	}()
	data, _, err := globalLock.Call(handle)
	if data == 0 {
		return winClipboardError("lock clipboard files", err)
	}
	moveMemory.Call(data, uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)))
	globalUnlock.Call(handle)

	if err := waitOpenClipboard(ctx, hwnd); err != nil {
		return err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return err
	}
	if emptied, _, err := emptyClipboard.Call(); emptied == 0 {
		return winClipboardError("empty clipboard", err)
	}
	if set, _, err := setClipboardData.Call(cfHDrop, handle); set == 0 {
		return winClipboardError("set clipboard files", err)
	}
	handle = 0
	return nil
}

func readWinClipboardFiles(ctx context.Context) ([]string, error) {
	raw, err := readWinDropFiles(ctx)
	if err != nil {
		return nil, err
	}
	return decodeWinDropFiles(ctx, raw)
}

func readWinDropFiles(ctx context.Context) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return nil, err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readWinDropFilesLocked()
}

func readWinDropFilesLocked() ([]byte, error) {
	if available, _, _ := availableClipboardFormat.Call(cfHDrop); available == 0 {
		return nil, errClipboardNoFiles
	}
	handle, _, err := getClipboardData.Call(cfHDrop)
	if handle == 0 {
		return nil, winClipboardError("get clipboard files", err)
	}
	size, _, _ := globalSize.Call(handle)
	headerSize := unsafe.Sizeof(dropFilesHeader{})
	if size < headerSize+4 || size > uintptr(^uint(0)>>1) {
		return nil, errClipboardFileList
	}
	ptr, _, err := globalLock.Call(handle)
	if ptr == 0 {
		return nil, winClipboardError("lock clipboard files", err)
	}
	defer globalUnlock.Call(handle)

	raw := make([]byte, size)
	moveMemory.Call(uintptr(unsafe.Pointer(&raw[0])), ptr, size)
	return raw, nil
}

func decodeWinDropFiles(ctx context.Context, raw []byte) ([]string, error) {
	headerSize := unsafe.Sizeof(dropFilesHeader{})
	if uintptr(len(raw)) < headerSize+4 {
		return nil, errClipboardFileList
	}
	header := *(*dropFilesHeader)(unsafe.Pointer(&raw[0]))
	if offset := uintptr(header.pFiles); offset < headerSize || offset > uintptr(len(raw))-4 || offset%2 != 0 || header.fWide == 0 {
		return nil, errClipboardFileList
	}
	unitBytes := raw[header.pFiles:]
	unitCount := len(unitBytes) / 2
	units := unsafe.Slice((*uint16)(unsafe.Pointer(&unitBytes[0])), unitCount)

	// Keep the whole selection, in order. The transfer layer checks each
	// source after the clipboard is released, including folders and missing items.
	var files []string
	start := 0
	for i := 0; i < len(units); i++ {
		if units[i] != 0 {
			continue
		}
		if i == start {
			if len(files) == 0 {
				return nil, errClipboardNoFiles
			}
			return files, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validClipboardUTF16(units[start:i]) {
			return nil, errClipboardFileList
		}
		path := string(utf16.Decode(units[start:i]))
		if !filepath.IsAbs(path) {
			return nil, errClipboardFileList
		}
		files = append(files, filepath.Clean(path))
		start = i + 1
	}
	// A missing second NUL can mean a truncated list. Never return a prefix.
	return nil, errClipboardFileList
}

func readWinClipboardImage(ctx context.Context) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return nil, err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readWinClipboardImageLocked()
}

func readWinClipboardRawFormatLocked(fmtID uintptr, maxBytes uintptr) ([]byte, error) {
	if fmtID == 0 {
		return nil, errClipboardNoImage
	}
	if available, _, _ := availableClipboardFormat.Call(fmtID); available == 0 {
		return nil, errClipboardNoImage
	}
	handle, _, err := getClipboardData.Call(fmtID)
	if handle == 0 {
		return nil, winClipboardError("get clipboard image", err)
	}
	size, _, _ := globalSize.Call(handle)
	if size == 0 {
		return nil, errClipboardImageBad
	}
	if size > maxBytes {
		return nil, errClipboardImageTooBig
	}
	ptr, _, err := globalLock.Call(handle)
	if ptr == 0 {
		return nil, winClipboardError("lock clipboard image", err)
	}
	defer globalUnlock.Call(handle)
	raw := make([]byte, size)
	moveMemory.Call(uintptr(unsafe.Pointer(&raw[0])), ptr, size)
	return raw, nil
}

func readWinClipboardImageLocked() ([]byte, error) {
	// 1. Prefer raw PNG formats when present (Win+Shift+S, Chrome, Electron, WeChat).
	for _, pngFmt := range []uintptr{
		winClipboardFormatID(&clipboardPNGName[0]),
		winClipboardFormatID(&clipboardImagePNGName[0]),
	} {
		raw, err := readWinClipboardRawFormatLocked(pngFmt, MaxClipboardImageBytes)
		if errors.Is(err, errClipboardNoImage) {
			continue
		}
		if err != nil {
			continue
		}
		if ValidateClipboardPNG(raw) == nil {
			return raw, nil
		}
	}
	// 2. Fall back to CF_DIBV5 / CF_DIB (PrintScreen, Paint, legacy Win32 apps).
	const maxDIBBytes = maxClipboardImagePix*4 + 256
	var lastErr error = errClipboardNoImage
	for _, dibFmt := range []uintptr{cfDIBV5, cfDIB} {
		raw, err := readWinClipboardRawFormatLocked(dibFmt, maxDIBBytes)
		if errors.Is(err, errClipboardNoImage) {
			continue
		}
		if err != nil {
			lastErr = err
			continue
		}
		pngBytes, err := DecodeDIBToPNG(raw)
		if err == nil {
			return pngBytes, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func allocGlobalBytes(payload []byte) (uintptr, error) {
	handle, _, err := globalAlloc.Call(gmemMoveable, uintptr(len(payload)))
	if handle == 0 {
		return 0, winClipboardError("allocate clipboard image", err)
	}
	ptr, _, err := globalLock.Call(handle)
	if ptr == 0 {
		globalFree.Call(handle)
		return 0, winClipboardError("lock clipboard image", err)
	}
	moveMemory.Call(ptr, uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)))
	globalUnlock.Call(handle)
	return handle, nil
}

func writeWinClipboardImage(ctx context.Context, pngBytes, dibBytes []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, _, err := createClipboardWindow.Call(0, uintptr(unsafe.Pointer(&clipboardOwnerClass[0])), 0,
		0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return winClipboardError("create clipboard owner window", err)
	}
	defer destroyClipboardWindow.Call(hwnd)

	dibHandle, err := allocGlobalBytes(dibBytes)
	if err != nil {
		return err
	}
	defer func() {
		if dibHandle != 0 {
			globalFree.Call(dibHandle)
		}
	}()

	var pngHandle uintptr
	pngFmt := winClipboardFormatID(&clipboardPNGName[0])
	if pngFmt != 0 && len(pngBytes) > 0 {
		if h, pErr := allocGlobalBytes(pngBytes); pErr == nil {
			pngHandle = h
		}
	}
	defer func() {
		if pngHandle != 0 {
			globalFree.Call(pngHandle)
		}
	}()

	if err := waitOpenClipboard(ctx, hwnd); err != nil {
		return err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return err
	}
	if emptied, _, err := emptyClipboard.Call(); emptied == 0 {
		return winClipboardError("empty clipboard", err)
	}
	if pngFmt != 0 && pngHandle != 0 {
		if set, _, _ := setClipboardData.Call(pngFmt, pngHandle); set != 0 {
			pngHandle = 0
		}
	}
	if set, _, err := setClipboardData.Call(cfDIB, dibHandle); set == 0 {
		return winClipboardError("set clipboard image", err)
	}
	dibHandle = 0
	return nil
}
