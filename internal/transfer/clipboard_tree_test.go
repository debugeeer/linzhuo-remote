package transfer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndValidateRelPath(t *testing.T) {
	valid := []string{
		"file.txt",
		"My Folder/sub dir/文档 1.pdf",
		"a/b/c",
	}
	for _, v := range valid {
		enc := EncodeRelPath(v)
		got, err := ParseRelPath(enc)
		if err != nil || got != v {
			t.Fatalf("ParseRelPath(%q -> %q) = %q, %v; want %q", v, enc, got, err, v)
		}
	}
	invalid := []string{
		"",
		"/abs/path",
		"dir/",
		"../escape.txt",
		"dir/../escape.txt",
		"dir/./file.txt",
		`dir\file.txt`,
		"dir/CON/file.txt",
		"dir/C:/file.txt",
	}
	for _, bad := range invalid {
		if _, err := ValidateRelPath(bad); err == nil {
			t.Fatalf("ValidateRelPath(%q) succeeded, want error", bad)
		}
		if _, err := ParseRelPath(EncodeRelPath(bad)); err == nil {
			t.Fatalf("ParseRelPath(%q) succeeded, want error", bad)
		}
	}
}

func TestExpandClipboardPathsFoldersAndEmptyDirs(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "项目资料")
	if err := os.MkdirAll(filepath.Join(folder, "sub", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "空目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "sub", "nested", "b.bin"), []byte("123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyTop := filepath.Join(root, "完全空文件夹")
	if err := os.MkdirAll(emptyTop, 0o755); err != nil {
		t.Fatal(err)
	}
	topFile := filepath.Join(root, "readme.md")
	if err := os.WriteFile(topFile, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := ExpandClipboardPaths(context.Background(), []string{folder, emptyTop, topFile})
	if err != nil {
		t.Fatalf("ExpandClipboardPaths: %v", err)
	}
	got := map[string]ClipboardEntry{}
	for _, e := range entries {
		key := e.RelPath
		if key == "" {
			key = e.Name
		}
		got[key] = e
	}
	for _, want := range []struct {
		key   string
		rel   string
		isDir bool
		size  int64
	}{
		{"项目资料/a.txt", "项目资料/a.txt", false, 5},
		{"项目资料/sub/nested/b.bin", "项目资料/sub/nested/b.bin", false, 6},
		{"项目资料/空目录", "项目资料/空目录", true, 0},
		{"完全空文件夹", "完全空文件夹", true, 0},
		{"readme.md", "", false, 4},
	} {
		e, ok := got[want.key]
		if !ok {
			t.Fatalf("missing entry %q in %+v", want.key, entries)
		}
		if e.RelPath != want.rel || e.IsDir != want.isDir || e.Size != want.size {
			t.Fatalf("entry %q = %+v, want rel=%q isDir=%v size=%d", want.key, e, want.rel, want.isDir, want.size)
		}
	}
	if len(entries) != 5 {
		t.Fatalf("got %d entries, want 5: %+v", len(entries), entries)
	}
}
