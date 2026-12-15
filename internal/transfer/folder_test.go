package transfer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderRoundTrip(t *testing.T) {
	src := t.TempDir()
	for _, dir := range []string{"相册/空目录", "另一个"} {
		if err := os.MkdirAll(filepath.Join(src, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"相册/内容.txt":  strings.Repeat("中文", 80000),
		"另一个/内容.txt": "第二份",
		"空文件":        "",
	}
	var want int64
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		want += int64(len(body))
	}
	plan, err := ScanFolder(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Bytes != want || plan.Files != len(files) {
		t.Fatalf("plan = %d bytes and %d files", plan.Bytes, plan.Files)
	}
	var events [][2]int64
	progress := func(b int64, n int) error {
		events = append(events, [2]int64{b, int64(n)})
		return nil
	}
	check := func() {
		t.Helper()
		var b, n int64
		for _, event := range events {
			b += event[0]
			n += event[1]
		}
		if b != want || n != int64(len(files)) || len(events) < 6 {
			t.Fatalf("unexpected progress %v", events)
		}
		events = nil
	}
	var wire bytes.Buffer
	if err := plan.Write(t.Context(), &wire, progress); err != nil {
		t.Fatal(err)
	}
	check()
	if int64(wire.Len()) != plan.WireSize {
		t.Fatalf("wire size = %d, want %d", wire.Len(), plan.WireSize)
	}
	dest := filepath.Join(t.TempDir(), "副本")
	b, n, err := ReceiveFolder(t.Context(), dest, 0o644, &wire, plan.WireSize, progress)
	if err != nil || b != want || n != len(files) {
		t.Fatalf("received %d bytes, %d files, %v", b, n, err)
	}
	check()
	for name, body := range files {
		if data, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(data) != body {
			t.Fatalf("bad file %s (%d bytes), %v", name, len(data), err)
		}
	}
	if items, err := os.ReadDir(filepath.Join(dest, "相册", "空目录")); err != nil || len(items) != 0 {
		t.Fatalf("empty directory: %v, %v", items, err)
	}
}

func TestEmptyFolder(t *testing.T) {
	plan, err := ScanFolder(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := plan.Write(t.Context(), &wire, nil); err != nil {
		t.Fatal(err)
	}
	if plan.WireSize != folderHeaderSize || plan.Files != 0 || plan.Bytes != 0 || wire.Len() != folderHeaderSize {
		t.Fatalf("empty plan = %+v, wire = %v", plan, wire.Bytes())
	}
	dest := filepath.Join(t.TempDir(), "empty")
	b, n, err := ReceiveFolder(t.Context(), dest, 0o600, &wire, plan.WireSize, nil)
	if err != nil || b != 0 || n != 0 {
		t.Fatalf("received %d bytes, %d files, %v", b, n, err)
	}
	if items, err := os.ReadDir(dest); err != nil || len(items) != 0 {
		t.Fatalf("empty directory: %v, %v", items, err)
	}
}

func TestFolderRejectsChangedSource(t *testing.T) {
	for _, change := range []string{"add", "remove", "resize"} {
		t.Run(change, func(t *testing.T) {
			src := t.TempDir()
			file := filepath.Join(src, "item")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			plan, err := ScanFolder(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "add":
				err = os.WriteFile(filepath.Join(src, "new"), nil, 0o600)
			case "remove":
				err = os.Remove(file)
			case "resize":
				err = os.WriteFile(file, []byte("changed"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Write(t.Context(), io.Discard, nil); err == nil || strings.Contains(err.Error(), src) {
				t.Fatalf("changed source error = %v", err)
			}
		})
	}
}

func TestFolderRejectsSymlink(t *testing.T) {
	src := t.TempDir()
	link := filepath.Join(src, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, path := range []string{link, src} {
		if _, err := ScanFolder(t.Context(), path); err == nil {
			t.Fatal("accepted symbolic link")
		}
	}
}

func folderFrame(name string, size int64, data string) []byte {
	header := make([]byte, folderHeaderSize)
	binary.BigEndian.PutUint16(header[:2], uint16(len(name)))
	binary.BigEndian.PutUint64(header[2:], uint64(size))
	return append(header, name+data...)
}

func TestFolderRejectsBadFramesAndCleansPartialTree(t *testing.T) {
	end := folderFrame("", 0, "")
	dir := folderFrame("dir", -1, "")
	file := folderFrame("dir/file", 3, "abc")
	first := bytes.Join([][]byte{dir, file}, nil)
	for i, invalid := range [][]byte{
		nil, end[:8], dir, file, folderFrame("", 1, "x"),
		folderFrame("bad", -2, ""), folderFrame("bad", 1000, ""),
		append(end, byte(0)), append(folderFrame("incomplete", 2, "x"), end...),
	} {
		wire := append(bytes.Clone(first), invalid...)
		dst := filepath.Join(t.TempDir(), "destination")
		if _, _, err := ReceiveFolder(t.Context(), dst, 0o600, bytes.NewReader(wire), int64(len(wire)), nil); err == nil {
			t.Fatalf("accepted invalid frame %d", i)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("frame %d left partial tree: %v", i, err)
		}
	}
	for _, name := range []string{"../escape", "/abs", "C:/bad", "a\\b", "dir/.", "dir//file", "dir/NUL.txt", "dir/file:stream", "dir/file", "dir", "absent/child"} {
		wire := bytes.Join([][]byte{first, folderFrame(name, 0, ""), end}, nil)
		parent := t.TempDir()
		dst := filepath.Join(parent, "destination")
		if _, _, err := ReceiveFolder(t.Context(), dst, 0o600, bytes.NewReader(wire), int64(len(wire)), nil); err == nil {
			t.Fatalf("accepted bad name %q", name)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("left partial tree for %q: %v, %v", name, entries, err)
		}
	}
}

func TestFolderCancellationTruncationAndExistingTarget(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "file"), make([]byte, 256<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := ScanFolder(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	if err := plan.Write(t.Context(), io.Discard, func(int64, int) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("write callback failure = %v", err)
	}
	var wire bytes.Buffer
	if err := plan.Write(t.Context(), &wire, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReceiveFolder(t.Context(), src, 0o600, bytes.NewReader(wire.Bytes()), plan.WireSize, nil); err == nil {
		t.Fatal("overwrote existing folder")
	}
	if _, err := os.Stat(filepath.Join(src, "file")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "partial")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, _, err := ReceiveFolder(ctx, dest, 0o600, bytes.NewReader(wire.Bytes()), plan.WireSize, func(int64, int) error {
		cancel()
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
	for _, size := range []int{0, 1, wire.Len() / 2, wire.Len() - 1} {
		if _, _, err := ReceiveFolder(t.Context(), dest, 0o600, bytes.NewReader(wire.Bytes()[:size]), plan.WireSize, nil); err == nil {
			t.Fatalf("accepted truncated stream of length %d", size)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("partial tree still exists: %v", err)
		}
	}
}
