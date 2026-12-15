package viewer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type clipboardRoundTripper func(*http.Request) (*http.Response, error)

func (f clipboardRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestClipboardFilesAboveFormerLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("streams a large file through the upload and download paths")
	}
	const size = 513 << 20
	const tail = "end of clipboard file"
	dir := t.TempDir()
	source := filepath.Join(dir, "source.bin")
	file, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte(tail), size-int64(len(tail)))
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatalf("create source: write %v, close %v", err, closeErr)
	}
	invite := pairing.Invite{Address: netip.MustParseAddrPort("127.0.0.1:48731")}
	r := httptest.NewRequest(http.MethodPost, "/clipboard", nil)

	upload := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		if req.ContentLength != size {
			return nil, fmt.Errorf("upload content length = %d, want %d", req.ContentLength, size)
		}
		if _, err := io.CopyN(io.Discard, req.Body, size-int64(len(tail))); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(req.Body)
		if err != nil || string(data) != tail {
			return nil, fmt.Errorf("upload tail = %q, read error %v", data, err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":"accepted","size":%d}`, size))),
		}, nil
	})}
	src, err := transfer.InspectClipboardSource(source)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := uploadLocalClipboardFile(r, upload, invite, "session", src, "", nil); err != nil || id != "accepted" {
		t.Fatalf("upload returned %q, %v", id, err)
	}

	download := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
		file, err := os.Open(source)
		if err != nil {
			return nil, err
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: size,
			Header:        http.Header{"Content-Type": {fileContentType}},
			Body:          file,
		}, nil
	})}
	target := filepath.Join(dir, "download.bin")
	if err := downloadRemoteClipboardFile(r, download, invite, "session", clipboardFileItem{ID: "file", Size: size}, target, nil); err != nil {
		t.Fatal(err)
	}
	out, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if info, err := out.Stat(); err != nil || info.Size() != size {
		t.Fatalf("download file stat = %v, %v", info, err)
	}
	data := make([]byte, len(tail))
	if _, err := out.ReadAt(data, size-int64(len(tail))); err != nil || string(data) != tail {
		t.Fatalf("download tail = %q, %v", data, err)
	}
}

func TestClipboardManifestExceedsSignalingBody(t *testing.T) {
	files := make([]clipboardFileItem, 1200)
	for i := range files {
		files[i] = clipboardFileItem{ID: fmt.Sprint(i), Name: strings.Repeat("a", 150) + ".bin", Size: int64(i)}
	}
	data, err := json.Marshal(files)
	if err != nil || len(data) <= signaling.MaxBody {
		t.Fatalf("manifest fixture should exceed one signaling message, size %d, error %v", len(data), err)
	}
	r := httptest.NewRequest(http.MethodPost, "/clipboard", nil)
	invite := pairing.Invite{Address: netip.MustParseAddrPort("127.0.0.1:48731"), Token: "token"}
	client := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != host.ClipboardManifestPath || req.URL.Query().Get("batch") != "copy-batch" ||
			req.Header.Get(transfer.SessionHeader) != "test-session" || req.Header.Get("Authorization") != "Bearer token" {
			return nil, fmt.Errorf("unexpected manifest request %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	got, err := fetchClipboardManifest(r, client, invite, "test-session", "copy-batch")
	if err != nil || len(got) != len(files) || got[len(got)-1] != files[len(files)-1] {
		t.Fatalf("manifest contains %d files, want %d, error %v", len(got), len(files), err)
	}
}

func TestClipboardBatchProgressAndTerminalError(t *testing.T) {
	w := httptest.NewRecorder()
	reply := clipboardBatchReply{w: w, stream: true}
	if err := reply.progress(0, 48); err != nil {
		t.Fatal(err)
	}
	if err := reply.progress(21, 48); err != nil {
		t.Fatal(err)
	}
	reply.fail(http.StatusBadGateway, "传输中断")
	want := "{\"completed\":0,\"total\":48}\n{\"completed\":21,\"total\":48}\n"
	if w.Code != http.StatusOK || !w.Flushed || !strings.HasPrefix(w.Body.String(), want) ||
		!strings.Contains(w.Body.String(), `"done":true,"error":"传输中断"`) {
		t.Fatalf("unexpected progress stream: HTTP %d, flushed %t, %s", w.Code, w.Flushed, w.Body.String())
	}
}

func TestClipboardDownloadRemovesTruncatedFile(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/clipboard", nil)
	invite := pairing.Invite{Address: netip.MustParseAddrPort("127.0.0.1:48731")}
	client := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: 20,
			Header:        http.Header{"Content-Type": {fileContentType}},
			Body:          io.NopCloser(strings.NewReader("short")),
		}, nil
	})}
	target := filepath.Join(t.TempDir(), "download.bin")
	if err := downloadRemoteClipboardFile(r, client, invite, "session", clipboardFileItem{ID: "file", Size: 20}, target, nil); err == nil {
		t.Fatal("accepted truncated download")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("truncated download still present: %v", err)
	}
}
