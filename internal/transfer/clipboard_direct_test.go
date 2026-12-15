package transfer

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"testing"
)

func TestDirectManifestBoundaries(t *testing.T) {
	items := []ClipboardItem{{ID: "source-only", Name: "大文件", Size: 1 << 40}, {Name: "空文件夹", Folder: true, WireSize: folderHeaderSize}}
	var b bytes.Buffer
	if err := WriteDirectClipboardManifest(&b, items); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b.Bytes(), []byte("source-only")) || items[0].ID != "source-only" {
		t.Fatal("leaked or mutated session IDs")
	}
	payload := append([]byte(nil), b.Bytes()...)
	b.WriteString("first file")
	got, err := ReadDirectClipboardManifest(&b, 2)
	if err != nil || got[0].Size != 1<<40 || !got[1].Folder || b.String() != "first file" {
		t.Fatalf("bad boundary %v %v", got, err)
	}
	for _, n := range []int{-1, 0, 1, 3, MaxClipboardEntries + 1} {
		if _, err := ReadDirectClipboardManifest(bytes.NewReader(payload), n); err == nil {
			t.Errorf("accepted count %d", n)
		}
	}
	for _, n := range []int{0, 3, 4, len(payload) - 1} {
		if _, err := ReadDirectClipboardManifest(bytes.NewReader(payload[:n]), 2); err == nil {
			t.Errorf("accepted %d byte prefix", n)
		}
	}
	if _, err := ReadDirectClipboardManifest(io.MultiReader(bytes.NewReader([]byte{255, 255, 255, 255}), &b), 1); err == nil {
		t.Error("unbounded length accepted")
	}
}

func TestDirectManifestInvalidItems(t *testing.T) {
	for _, items := range [][]ClipboardItem{
		{{Name: "../escape"}}, {{Name: "bad", Size: -1}}, {{Name: "bad", IsDir: true}},
		{{Name: "old", RelPath: "dir/old"}}, {{Name: "invalid", Folder: true, Size: 1, WireSize: 1}},
		{{Name: "invalid", Folder: true, WireSize: folderHeaderSize, Files: 2}},
		{{Name: "a", Size: math.MaxInt64}, {Name: "b", Size: 1}},
	} {
		payload, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		if err := binary.Write(&wire, binary.BigEndian, uint32(len(payload))); err != nil {
			t.Fatal(err)
		}
		wire.Write(payload)
		if _, err := ReadDirectClipboardManifest(&wire, len(items)); err == nil {
			t.Errorf("accepted malformed manifest %s", payload)
		}
	}
}
