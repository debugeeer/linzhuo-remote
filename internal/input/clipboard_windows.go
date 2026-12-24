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
	cfUnicodeText     = 13
	cfHDrop           = 15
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
	availableClipboardFormat = clipboardUser32.NewProc("IsClipboardFormatAvailable")
	createClipboardWindow    = clipboardUser32.NewProc("CreateWindowExW")
	destroyClipboardWindow   = clipboardUser32.NewProc("DestroyWindow")
	getAsyncKeyState         = clipboardUser32.NewProc("GetAsyncKeyState")
	globalAlloc              = clipboardKernel.NewProc("GlobalAlloc")
	globalFree               = clipboardKernel.NewProc("GlobalFree")
	globalSize               = clipboardKernel.NewProc("GlobalSize")
	globalLock               = clipboardKernel.NewProc("GlobalLock")
	globalUnlock             = clipboardKernel.NewProc("GlobalUnlock")
	moveMemory               = clipboardKernel.NewProc("RtlMoveMemory")

	clipboardOwnerClass  = [...]uint16{'S', 'T', 'A', 'T', 'I', 'C', 0}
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

// ClipboardHasFiles reports without opening the clipboard whether CF_HDROP is present.
func (*Controller) ClipboardHasFiles() bool {
	available, _, _ := availableClipboardFormat.Call(cfHDrop)
	return available != 0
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
	defer releaseWinClipboard()
	text, err := readWinClipboard(ctx)
	if errors.Is(err, errClipboardNoText) {
		return "", nil
	}
	return text, err
}

// ClipboardWrite replaces the clipboard with the supplied plain text.
func (*Controller) ClipboardWrite(ctx context.Context, text string) error {
	units, err := encodeWinClipboard(text)
	if err != nil {
		return err
	}
	return setLocalClipboard(ctx, units)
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
	return writeWinClipboard(ctx, units)
}

// ClipboardPaste replaces the clipboard and sends Ctrl+V to the focused window.
func (c *Controller) ClipboardPaste(ctx context.Context, text string) error {
	units, err := encodeWinClipboard(text)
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
	if err := writeWinClipboard(ctx, units); err != nil {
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
	defer releaseWinClipboard()
	files, err := readWinClipboardFiles(ctx)
	if errors.Is(err, errClipboardNoFiles) {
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
	cur := c.ClipboardSeq()
	if cur == 0 || (knownSeq != 0 && cur == knownSeq) {
		return cur, "", nil, false, nil
	}
	files, text, empty, err := readWinClipboardSnapshot(ctx)
	if err != nil {
		return cur, "", nil, false, err
	}
	if len(files) > 0 {
		return cur, "", files, true, nil
	}
	if text != "" {
		return cur, text, nil, true, nil
	}
	if empty {
		return cur, "", nil, false, nil
	}
	return cur, "", nil, false, nil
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
	wantChangedFrom := uint32(before)
	deadline := time.NewTimer(clipboardCopyWait)
	defer deadline.Stop()
	poll := time.NewTicker(clipboardRetry)
	defer poll.Stop()
	var settleStart time.Time
	for {
		cur := clipboardSequenceNumber()
		if cur != wantChangedFrom {
			files, text, _, err := readWinClipboardSnapshot(ctx)
			if err != nil {
				return "", nil, err
			}
			if len(files) > 0 {
				return "", files, nil
			}
			if text != "" {
				return text, nil, nil
			}
			// Some apps (Explorer OleSetClipboard, Chromium/Electron, Office) empty the
			// clipboard or write intermediate OLE/shell formats before CF_HDROP or
			// CF_UNICODETEXT becomes available. Wait briefly for formats to settle
			// before concluding this copy contains only non-text/non-file formats.
			if settleStart.IsZero() {
				settleStart = time.Now()
			}
			wantChangedFrom = cur
		}
		if !settleStart.IsZero() && time.Since(settleStart) >= clipboardSettle {
			files, text, _, err := readWinClipboardSnapshot(ctx)
			if err != nil {
				return "", nil, err
			}
			if len(files) > 0 {
				return "", files, nil
			}
			if text != "" {
				return text, nil, nil
			}
			return "", nil, nil
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-deadline.C:
			if !settleStart.IsZero() {
				return "", nil, nil
			}
			return "", nil, ErrClipboardUnchanged
		case <-poll.C:
		}
	}
}

// ClipboardFormatSummary returns a sanitized summary of currently available Windows
// clipboard format IDs/names for diagnostics, without exposing clipboard contents.
func (*Controller) ClipboardFormatSummary(ctx context.Context) string {
	if err := acquireWinClipboard(ctx); err != nil {
		return "busy"
	}
	defer releaseWinClipboard()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return "open-err"
	}
	defer closeClipboard.Call()
	count, _, _ := countClipboardFormats.Call()
	if count == 0 {
		return "count=0"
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
	return fmt.Sprintf("count=%d [%s]", count, strings.Join(names, ","))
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

func readWinClipboardSnapshot(ctx context.Context) (files []string, text string, empty bool, err error) {
	if err := acquireWinClipboard(ctx); err != nil {
		return nil, "", false, err
	}
	defer releaseWinClipboard()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := waitOpenClipboard(ctx, 0); err != nil {
		return nil, "", false, err
	}
	defer closeClipboard.Call()
	if err := ctx.Err(); err != nil {
		return nil, "", false, err
	}
	rawDrop, ferr := readWinDropFilesLocked()
	if ferr == nil {
		files, ferr = decodeWinDropFiles(ctx, rawDrop)
		if ferr == nil && len(files) > 0 {
			return files, "", false, nil
		}
	}
	if ferr != nil && !errors.Is(ferr, errClipboardNoFiles) {
		return nil, "", false, ferr
	}
	units, terr := readWinClipboardUnitsLocked()
	if errors.Is(terr, errClipboardNoText) {
		count, _, _ := countClipboardFormats.Call()
		return nil, "", count == 0, nil
	}
	if terr != nil {
		return nil, "", false, terr
	}
	text, terr = decodeWinClipboard(units)
	return nil, text, false, terr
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

func writeWinClipboard(ctx context.Context, units []uint16) error {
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

	bytes := uintptr(len(units)) * unsafe.Sizeof(units[0])
	handle, _, err := globalAlloc.Call(gmemMoveable, bytes)
	if handle == 0 {
		return winClipboardError("allocate clipboard text", err)
	}
	defer func() {
		if handle != 0 {
			globalFree.Call(handle)
		}
	}()
	data, _, err := globalLock.Call(handle)
	if data == 0 {
		return winClipboardError("lock clipboard text", err)
	}
	moveMemory.Call(data, uintptr(unsafe.Pointer(&units[0])), bytes)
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
	if set, _, err := setClipboardData.Call(cfUnicodeText, handle); set == 0 {
		return winClipboardError("set clipboard text", err)
	}
	// SetClipboardData transfers the global memory handle to Windows.
	handle = 0
	return nil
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
