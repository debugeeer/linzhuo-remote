// Package transfer stores one complete incoming file without replacing another file.
package transfer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxFileBytes = 512 << 20
	// The web UI passes byte counts as JavaScript safe integers. Older peers
	// use the fixed MaxFileBytes bound until they advertise streaming support.
	MaxStreamBytes       = 1<<53 - 1
	StreamHeader         = "X-LanRemote-File-Stream"
	ClipboardBatchHeader = "X-LanRemote-Clipboard-Batch"
	NameHeader           = "X-LanRemote-Filename"
	RelPathHeader        = "X-LanRemote-RelPath"
	EntryKindHeader      = "X-LanRemote-Entry-Kind"
	SessionHeader        = "X-LanRemote-Session"
	UploadPath           = "/files/upload"
	Timeout              = 10 * time.Minute
)

type Result struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ParseName decodes a percent-encoded basename from NameHeader.
func ParseName(encoded string) (string, error) {
	name, err := url.PathUnescape(encoded)
	if err != nil || !validName(name) {
		return "", errors.New("文件名无效，请选择普通文件名后重试")
	}
	return name, nil
}

func validName(name string) bool {
	if name == "" || len(name) > 240 || !utf8.ValidString(name) || strings.TrimSpace(name) != name ||
		strings.HasSuffix(name, ".") || strings.ContainsAny(name, `<>:"/\|?*`) {
		return false
	}
	for _, character := range name {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return false
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimSpace(stem))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if len(stem) > 3 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		digit, size := utf8.DecodeRuneInString(stem[3:])
		if size == len(stem[3:]) && strings.ContainsRune("123456789¹²³", digit) {
			return false
		}
	}
	return true
}

// Receive saves body in the Linzhuo subdirectory of downloads. The caller
// can interrupt an HTTP body read by setting its read deadline on cancellation.
func Receive(ctx context.Context, downloads string, name string, body io.Reader, size int64) (Result, error) {
	if !validName(name) || size < 0 || size > MaxStreamBytes {
		return Result{}, errors.New("文件名或大小无效")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		return Result{}, err
	}
	downloadRoot, err := os.OpenRoot(downloads)
	if err != nil {
		return Result{}, err
	}
	defer downloadRoot.Close()
	if err := downloadRoot.MkdirAll("Linzhuo", 0o700); err != nil {
		return Result{}, err
	}
	root, err := downloadRoot.OpenRoot("Linzhuo")
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	if err := EnsureFreeSpace(filepath.Join(downloads, "Linzhuo"), size); err != nil {
		return Result{}, err
	}
	temp := ".lanremote-" + rand.Text() + ".part"
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Result{}, err
	}
	defer root.Remove(temp)
	_, copyErr := io.CopyN(file, contextReader{ctx, body}, size)
	if copyErr == nil && ctx.Err() == nil {
		copyErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(ctx.Err(), copyErr, closeErr); err != nil {
		return Result{}, err
	}
	return publish(ctx, root, temp, name, size)
}

func publish(ctx context.Context, root *os.Root, temp, name string, size int64) (Result, error) {
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for attempt := 1; attempt <= 10000; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		candidate := name
		if attempt > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, attempt, ext)
		}
		// A hard link makes the complete file visible atomically and fails if a
		// file, directory or symbolic link already owns the destination name.
		err := root.Link(temp, candidate)
		if err == nil {
			return Result{Name: candidate, Size: size}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return Result{}, err
		}
	}
	return Result{}, errors.New("同名文件过多")
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
