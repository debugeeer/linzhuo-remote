//go:build darwin && !cgo

package input

import (
	"bytes"
	"context"
	"os/exec"
	"sync/atomic"
)

var macNoCgoPasteboardSeq atomic.Int64

func macPasteboardChangeCount() int64 {
	return macNoCgoPasteboardSeq.Add(1)
}

func macPasteboardHasFiles() bool {
	return false
}

func macPasteboardHasImage() bool {
	return false
}

func macPasteboardReadImagePNG(context.Context) ([]byte, error) {
	return nil, nil
}

func macPasteboardWriteImagePNG(context.Context, []byte) error {
	return nil
}

func macPasteboardReadText(ctx context.Context) (string, bool, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/pbpaste").Output()
	if err != nil {
		return "", false, err
	}
	if len(out) == 0 {
		return "", false, nil
	}
	return string(out), true, nil
}

func macPasteboardWriteText(ctx context.Context, text string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/pbcopy")
	cmd.Stdin = bytes.NewBufferString(text)
	return cmd.Run()
}

func macPasteboardReadFiles(context.Context) ([]string, error) {
	return nil, nil
}

func macPasteboardWriteFiles(context.Context, []string) error {
	return nil
}
