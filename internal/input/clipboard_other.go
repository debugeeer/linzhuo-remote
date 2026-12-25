//go:build !windows && !darwin && !linux

package input

import (
	"context"
	"errors"
)

var errClipboardUnsupported = errors.New("clipboard synchronization is unavailable on this host platform")

func (*Controller) ClipboardAvailable() bool                           { return false }
func (*Controller) ClipboardSeq() uint64                               { return 0 }
func (*Controller) ClipboardHasFiles() bool                            { return false }
func (*Controller) ClipboardHasImage() bool                            { return false }
func (*Controller) ClipboardSendPaste(context.Context) error           { return errClipboardUnsupported }
func (*Controller) ClipboardBeginCopy(context.Context) (uint64, error) { return 0, errClipboardUnsupported }
func (*Controller) ClipboardWaitCopy(context.Context, uint64) (string, []string, error) {
	return "", nil, errClipboardUnsupported
}
func (*Controller) ClipboardPaste(context.Context, string) error       { return errClipboardUnsupported }
func (*Controller) ClipboardCopy(context.Context) (string, error)      { return "", errClipboardUnsupported }
func (*Controller) ClipboardRead(context.Context) (string, error)      { return "", errClipboardUnsupported }
func (*Controller) ClipboardWrite(context.Context, string) error       { return errClipboardUnsupported }
func (*Controller) ClipboardReadFiles(context.Context) ([]string, error) {
	return nil, errClipboardUnsupported
}
func (*Controller) ClipboardWriteFiles(context.Context, []string) error {
	return errClipboardUnsupported
}
func (*Controller) ClipboardPasteFiles(context.Context, []string) error {
	return errClipboardUnsupported
}
func (*Controller) ClipboardCopyAny(context.Context) (string, []string, error) {
	return "", nil, errClipboardUnsupported
}
func (*Controller) ClipboardReadImage(context.Context) ([]byte, error) {
	return nil, errClipboardUnsupported
}
func (*Controller) ClipboardWriteImage(context.Context, []byte) error {
	return errClipboardUnsupported
}
func (*Controller) ClipboardPasteImage(context.Context, []byte) error {
	return errClipboardUnsupported
}
