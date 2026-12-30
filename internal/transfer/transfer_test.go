package transfer

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNameRejectsPathsAndDeviceNames(t *testing.T) {
	const name = "预算 2026+.xlsx"
	if decoded, err := ParseName(url.PathEscape(name)); err != nil || decoded != name {
		t.Fatalf("filename decoded as %q with %v", decoded, err)
	}
	for _, name := range []string{"..", "../out.txt", `..\out.txt`, `C:\out.txt`, "file.txt:secret", "bad\x00name", "hidden.", "NUL.txt", "COM¹.txt", "LPT9"} {
		if _, err := ParseName(url.PathEscape(name)); err == nil {
			t.Errorf("accepted invalid name %q", name)
		}
	}
	if _, err := ParseName("%ZZ"); err == nil {
		t.Error("accepted invalid URL escaping")
	}
}

func TestReceiveDoesNotOverwriteAndCleansPartialFiles(t *testing.T) {
	ctx := context.Background()
	downloads := t.TempDir()
	result, err := Receive(ctx, downloads, "notes.txt", strings.NewReader("first"), 5)
	if err != nil || result != (Result{Name: "notes.txt", Size: 5}) {
		t.Fatalf("first file result = %+v, %v", result, err)
	}
	result, err = Receive(ctx, downloads, "notes.txt", strings.NewReader("second"), 6)
	if err != nil || result != (Result{Name: "notes (2).txt", Size: 6}) {
		t.Fatalf("duplicate file result = %+v, %v", result, err)
	}
	if _, err = Receive(ctx, downloads, "truncated.txt", strings.NewReader("short"), 99); !errors.Is(err, io.EOF) {
		t.Fatalf("truncated transfer error = %v", err)
	}
	target := filepath.Join(downloads, "Linzhuo")
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected completed/partial files: %v, %v", entries, err)
	}
	for name, want := range map[string]string{"notes.txt": "first", "notes (2).txt": "second"} {
		data, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(data) != want {
			t.Fatalf("%q is %q, %v", name, data, err)
		}
	}
}

func TestReceiveRelPreservesSubdirectoriesAndRejectsTraversal(t *testing.T) {
	ctx := context.Background()
	downloads := t.TempDir()

	res1, err := ReceiveRel(ctx, downloads, "project/src/main.go", strings.NewReader("package main"), 12)
	if err != nil || res1 != (Result{Name: "project/src/main.go", Size: 12}) {
		t.Fatalf("first ReceiveRel = %+v, %v", res1, err)
	}
	res2, err := ReceiveRel(ctx, downloads, "project/src/main.go", strings.NewReader("package v2"), 10)
	if err != nil || res2 != (Result{Name: "project/src/main (2).go", Size: 10}) {
		t.Fatalf("duplicate ReceiveRel = %+v, %v", res2, err)
	}
	for _, bad := range []string{"", "../escape.txt", "a/../b.txt", "/abs/path.txt", `win\path.txt`, "dir/CON.txt"} {
		if _, err := ReceiveRel(ctx, downloads, bad, strings.NewReader("x"), 1); err == nil {
			t.Errorf("ReceiveRel accepted invalid relPath %q", bad)
		}
	}
	for rel, want := range map[string]string{
		filepath.Join("Linzhuo", "project", "src", "main.go"):     "package main",
		filepath.Join("Linzhuo", "project", "src", "main (2).go"): "package v2",
	} {
		data, err := os.ReadFile(filepath.Join(downloads, rel))
		if err != nil || string(data) != want {
			t.Fatalf("%q = %q, %v", rel, data, err)
		}
	}
}
