//go:build darwin

package input

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	macClipboardRetry    = 15 * time.Millisecond
	macClipboardCopyWait = 700 * time.Millisecond
	macKeyC              = uint16(0x08)
	macKeyV              = uint16(0x09)
)

var (
	macClipboardGate       = make(chan struct{}, 1)
	errMacClipboardFolders = errors.New("暂不支持直接复制粘贴文件夹，请选择文件")
)

// ClipboardAvailable reports that macOS supports text & file clipboard sync.
func (*Controller) ClipboardAvailable() bool { return true }

// ClipboardSeq returns the lock-free macOS generalPasteboard changeCount.
func (*Controller) ClipboardSeq() uint64 {
	return uint64(macPasteboardChangeCount())
}

// ClipboardHasFiles reports whether NSPasteboard currently advertises file URLs.
func (*Controller) ClipboardHasFiles() bool {
	return macPasteboardHasFiles()
}

// ClipboardSendPaste sends Command+V without modifying NSPasteboard.
func (c *Controller) ClipboardSendPaste(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cmdHeld := c.keys["MetaLeft"] || c.keys["MetaRight"]
	return c.native.sendCmdChord(macKeyV, cmdHeld)
}

// ClipboardRead reads the current plain text from NSPasteboard.
// Returns "", nil when empty or non-text.
func (*Controller) ClipboardRead(ctx context.Context) (string, error) {
	if err := acquireMacClipboard(ctx); err != nil {
		return "", err
	}
	defer releaseMacClipboard()
	text, hasText, err := macPasteboardReadText(ctx)
	if err != nil {
		return "", err
	}
	if !hasText {
		return "", nil
	}
	text = clipboardNewlines.Replace(text)
	if len(text) > MaxClipboardBytes {
		return "", errClipboardTooLarge
	}
	return text, nil
}

// ClipboardWrite writes UTF-8 plain text into NSPasteboard.
func (*Controller) ClipboardWrite(ctx context.Context, text string) error {
	normalized, err := normalizeClipboardText(text)
	if err != nil {
		return err
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return err
	}
	defer releaseMacClipboard()
	return macPasteboardWriteText(ctx, normalized)
}

// ClipboardWriteReport writes a local diagnostic report into NSPasteboard
// without applying the 60 KiB remote clipboard sync cap.
func (*Controller) ClipboardWriteReport(ctx context.Context, text string) error {
	normalized, err := normalizeLocalReport(text)
	if err != nil {
		return err
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return err
	}
	defer releaseMacClipboard()
	return macPasteboardWriteText(ctx, normalized)
}

// ClipboardPaste writes text to NSPasteboard and posts Command+V.
func (c *Controller) ClipboardPaste(ctx context.Context, text string) error {
	normalized, err := normalizeClipboardText(text)
	if err != nil {
		return err
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return err
	}
	defer releaseMacClipboard()

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := macPasteboardWriteText(ctx, normalized); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cmdHeld := c.keys["MetaLeft"] || c.keys["MetaRight"]
	return c.native.sendCmdChord(macKeyV, cmdHeld)
}

// ClipboardCopy sends Command+C and returns newly copied plain text.
func (c *Controller) ClipboardCopy(ctx context.Context) (string, error) {
	text, _, err := c.ClipboardCopyAny(ctx)
	return text, err
}

// ClipboardProbe checks whether NSPasteboard changed since knownSeq without
// injecting any keystroke, returning files or plain text if changed.
func (c *Controller) ClipboardProbe(ctx context.Context, knownSeq uint64) (uint64, string, []string, bool, error) {
	cur := c.ClipboardSeq()
	if cur == 0 || (knownSeq != 0 && cur == knownSeq) {
		return cur, "", nil, false, nil
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return cur, "", nil, false, err
	}
	defer releaseMacClipboard()
	files, ferr := filterMacClipboardFiles(macPasteboardReadFiles(ctx))
	if ferr == nil && len(files) > 0 {
		return cur, "", files, true, nil
	}
	text, hasText, terr := macPasteboardReadText(ctx)
	if terr == nil && hasText && text != "" {
		return cur, text, nil, true, nil
	}
	return cur, "", nil, false, nil
}

// ClipboardReadFiles reads regular file paths currently in NSPasteboard.
func (*Controller) ClipboardReadFiles(ctx context.Context) ([]string, error) {
	if err := acquireMacClipboard(ctx); err != nil {
		return nil, err
	}
	defer releaseMacClipboard()
	return filterMacClipboardFiles(macPasteboardReadFiles(ctx))
}

// ClipboardWriteFiles replaces NSPasteboard with file URLs so Finder Cmd+V pastes them.
func (*Controller) ClipboardWriteFiles(ctx context.Context, paths []string) error {
	clean, err := validateMacClipboardPaths(paths)
	if err != nil {
		return err
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return err
	}
	defer releaseMacClipboard()
	return macPasteboardWriteFiles(ctx, clean)
}

// ClipboardPasteFiles places file URLs on NSPasteboard and posts Command+V.
func (c *Controller) ClipboardPasteFiles(ctx context.Context, paths []string) error {
	clean, err := validateMacClipboardPaths(paths)
	if err != nil {
		return err
	}
	if err := acquireMacClipboard(ctx); err != nil {
		return err
	}
	defer releaseMacClipboard()

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := macPasteboardWriteFiles(ctx, clean); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cmdHeld := c.keys["MetaLeft"] || c.keys["MetaRight"]
	return c.native.sendCmdChord(macKeyV, cmdHeld)
}

// ClipboardCopyAny posts Command+C and returns either copied regular file paths or plain text.
func (c *Controller) ClipboardCopyAny(ctx context.Context) (string, []string, error) {
	before, err := c.ClipboardBeginCopy(ctx)
	if err != nil {
		return "", nil, err
	}
	return c.ClipboardWaitCopy(ctx, before)
}

// ClipboardBeginCopy captures NSPasteboard changeCount and sends Command+C.
func (c *Controller) ClipboardBeginCopy(ctx context.Context) (uint64, error) {
	before := macPasteboardChangeCount()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cmdHeld := c.keys["MetaLeft"] || c.keys["MetaRight"]
	if err := c.native.sendCmdChord(macKeyC, cmdHeld); err != nil {
		return 0, err
	}
	return uint64(before), nil
}

// ClipboardWaitCopy waits for NSPasteboard changeCount to advance and reads files or plain text.
func (c *Controller) ClipboardWaitCopy(ctx context.Context, before uint64) (string, []string, error) {
	deadline := time.NewTimer(macClipboardCopyWait)
	defer deadline.Stop()
	poll := time.NewTicker(macClipboardRetry)
	defer poll.Stop()
	for {
		if uint64(macPasteboardChangeCount()) != before {
			if err := acquireMacClipboard(ctx); err != nil {
				return "", nil, err
			}
			files, ferr := filterMacClipboardFiles(macPasteboardReadFiles(ctx))
			if ferr != nil {
				releaseMacClipboard()
				return "", nil, ferr
			}
			if len(files) > 0 {
				releaseMacClipboard()
				return "", files, nil
			}
			text, hasText, terr := macPasteboardReadText(ctx)
			releaseMacClipboard()
			if terr != nil {
				return "", nil, terr
			}
			if !hasText {
				return "", nil, nil
			}
			text = clipboardNewlines.Replace(text)
			if len(text) > MaxClipboardBytes {
				return "", nil, errClipboardTooLarge
			}
			return text, nil, nil
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-deadline.C:
			return "", nil, ErrClipboardUnchanged
		case <-poll.C:
		}
	}
}

func acquireMacClipboard(ctx context.Context) error {
	select {
	case macClipboardGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			releaseMacClipboard()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseMacClipboard() { <-macClipboardGate }

func validateMacClipboardPaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("没有可写入剪贴板的文件")
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		clean := filepath.Clean(raw)
		if clean == "" || !filepath.IsAbs(clean) || strings.ContainsRune(clean, 0) {
			return nil, errors.New("剪贴板文件路径无效")
		}
		out = append(out, clean)
	}
	return out, nil
}

func filterMacClipboardFiles(raw []string, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var files []string
	for _, path := range raw {
		info, statErr := os.Stat(path)
		if statErr != nil {
			continue
		}
		if info.IsDir() || info.Mode().IsRegular() {
			files = append(files, path)
		}
	}
	return files, nil
}
