package viewer

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/transfer"
)

func TestClipboardFolderMixedSelection(t *testing.T) {
	dir := t.TempDir()
	loose := filepath.Join(dir, "同名.txt")
	folder := filepath.Join(dir, "项目 #1")
	if err := os.MkdirAll(filepath.Join(folder, "资料", "空目录"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"同名.txt":          "独立文件",
		"项目 #1/资料/同名.txt": strings.Repeat("内容", 65000),
		"项目 #1/空文件":       "",
	}
	var total int64
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		total += int64(len(data))
	}
	paths := []string{loose, folder}
	legacy := clipboardBatchReply{}
	if got, err := legacy.prepareUpload(t.Context(), paths, false); err == nil || got != nil || !strings.Contains(err.Error(), "更新") {
		t.Fatalf("old peer accepted partial selection or missed update hint: %v, %v", got, err)
	}
	if got, err := legacy.prepareUpload(t.Context(), paths[:1], false); err != nil || len(got) != 1 || got[0].Item.Folder {
		t.Fatalf("old peer lost plain file support: %v, %v", got, err)
	}

	w := httptest.NewRecorder()
	upload := clipboardBatchReply{w: w, stream: true}
	sources, err := upload.prepareUpload(t.Context(), paths, true)
	if err != nil || len(sources) != 2 || sources[0].Item.Folder || !sources[1].Item.Folder {
		t.Fatalf("prepared sources: %v, %v", sources, err)
	}
	if upload.state.TotalBytes != total || upload.state.Folders != 1 || upload.state.FilesTotal != len(files) {
		t.Fatalf("upload totals: %+v", upload.state)
	}

	r := httptest.NewRequest(http.MethodPost, "/clipboard", nil)
	invite := pairing.Invite{Address: netip.MustParseAddrPort("127.0.0.1:48731"), Token: "token"}
	download := clipboardBatchReply{w: httptest.NewRecorder(), stream: true}
	for _, src := range sources {
		if err := download.state.include(src.Item); err != nil {
			t.Fatal(err)
		}
	}
	dest := t.TempDir()
	for i, src := range sources {
		item := src.Item
		item.ID = "item-" + strconv.Itoa(i)
		var wire []byte
		client := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") != "Bearer token" || req.Header.Get(transfer.SessionHeader) != "session" {
				t.Fatal("missing peer authentication or session")
			}
			switch req.Method {
			case http.MethodPost:
				defer req.Body.Close()
				name, err := transfer.ParseName(req.Header.Get(transfer.NameHeader))
				if err != nil || name != item.Name || req.URL.Path != host.ClipboardUploadPath ||
					req.Header.Get(transfer.ClipboardBatchHeader) != "batch" ||
					req.Header.Get("Content-Type") != item.ContentType() || req.ContentLength != item.ContentLength() {
					t.Fatalf("incorrect upload request for %+v", item)
				}
				wire, err = io.ReadAll(req.Body)
				if err != nil || int64(len(wire)) != req.ContentLength {
					t.Fatalf("read %d of %d bytes, %v", len(wire), req.ContentLength, err)
				}
				return clipboardFolderAck(item)
			case http.MethodGet:
				if req.URL.Path != host.ClipboardDownloadPath || req.URL.Query().Get("id") != item.ID {
					t.Fatalf("incorrect download request %s", req.URL)
				}
				return clipboardFolderResponse(item, wire), nil
			default:
				t.Fatalf("unexpected method %s", req.Method)
				return nil, nil
			}
		})}
		for _, reply := range []*clipboardBatchReply{&upload, &download} {
			if err := reply.startItem(i, len(paths), item); err != nil {
				t.Fatal(err)
			}
		}
		progress := func(n int64, files int) error {
			// Advance the throttle without sleeping, even when empty files come first.
			upload.nextUpdate = time.Time{}
			return upload.advance(n, files)
		}
		id, err := uploadLocalClipboardFile(r, client, invite, "session", src, "batch", progress)
		if err != nil || id != item.ID {
			t.Fatalf("upload returned %q, %v", id, err)
		}
		if err := downloadRemoteClipboardFile(r, client, invite, "session", item, filepath.Join(dest, item.Name), download.advance); err != nil {
			t.Fatal(err)
		}
		for _, reply := range []*clipboardBatchReply{&upload, &download} {
			if err := reply.endItem(i, len(paths), item); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, p := range []clipboardProgress{upload.state, download.state} {
		if p.Scanning || p.Completed != 2 || p.Total != 2 || p.Bytes != total || p.FilesDone != len(files) {
			t.Fatalf("wrong final progress: %+v", p)
		}
	}
	decoder := json.NewDecoder(w.Body)
	var scan clipboardProgress
	if err := decoder.Decode(&scan); err != nil || !scan.Scanning || scan.Name != filepath.Base(folder) || scan.Folders != 1 {
		t.Fatalf("missing scan: %+v, %v", scan, err)
	}
	var partial bool
	for {
		var p clipboardProgress
		if err := decoder.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if p.Name == scan.Name && p.Completed == 1 && p.Bytes > int64(len(files["同名.txt"])) && p.Bytes < total && p.TotalBytes == total {
			partial = true
		}
	}
	if !partial {
		t.Fatal("no byte progress while sending a folder")
	}
	for name, want := range files {
		if data, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(data) != want {
			t.Fatalf("wrong file %q (%d bytes), %v", name, len(data), err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(dest, "项目 #1", "资料", "空目录")); err != nil || len(entries) != 0 {
		t.Fatalf("empty folder: %v, %v", entries, err)
	}
}

func clipboardFolderAck(item clipboardFileItem) (*http.Response, error) {
	body, err := json.Marshal(item)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, err
}

func clipboardFolderResponse(item clipboardFileItem, wire []byte) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, ContentLength: item.ContentLength(),
		Header: http.Header{"Content-Type": {item.ContentType()}},
		Body:   io.NopCloser(bytes.NewReader(wire)),
	}
}

func TestClipboardFolderInvalidResponse(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "file"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply := clipboardBatchReply{}
	sources, err := reply.prepareUpload(t.Context(), []string{folder}, true)
	if err != nil {
		t.Fatal(err)
	}
	src := sources[0]
	item := src.Item
	item.ID = "folder-id"
	r := httptest.NewRequest(http.MethodPost, "/clipboard", nil)
	invite := pairing.Invite{Address: netip.MustParseAddrPort("127.0.0.1:48731")}
	var wire []byte
	for _, mutate := range []func(*clipboardFileItem){
		func(m *clipboardFileItem) { m.ID = "" },
		func(m *clipboardFileItem) { m.Folder = false },
		func(m *clipboardFileItem) { m.Name = "other" },
		func(m *clipboardFileItem) { m.Files++ },
		func(m *clipboardFileItem) { m.Size++ },
		func(m *clipboardFileItem) { m.WireSize++ },
	} {
		ack := item
		mutate(&ack)
		client := &http.Client{Transport: clipboardRoundTripper(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			wire, err = io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			return clipboardFolderAck(ack)
		})}
		if id, err := uploadLocalClipboardFile(r, client, invite, "session", src, "batch", nil); err == nil || id != "" {
			t.Fatalf("accepted invalid acknowledgement %+v", ack)
		}
	}
	if int64(len(wire)) != item.ContentLength() {
		t.Fatalf("invalid download fixture, %d of %d bytes", len(wire), item.ContentLength())
	}
	for _, problem := range []string{"truncated", "length", "type", "bytes", "files"} {
		t.Run(problem, func(t *testing.T) {
			meta := item
			response := clipboardFolderResponse(item, wire)
			switch problem {
			case "truncated":
				response = clipboardFolderResponse(item, wire[:len(wire)-1])
			case "length":
				response.ContentLength--
			case "type":
				response.Header.Set("Content-Type", fileContentType)
			case "bytes":
				meta.Size++
			case "files":
				meta.Files++
			}
			client := &http.Client{Transport: clipboardRoundTripper(func(*http.Request) (*http.Response, error) {
				return response, nil
			})}
			target := filepath.Join(t.TempDir(), item.Name)
			if err := downloadRemoteClipboardFile(r, client, invite, "session", meta, target, nil); err == nil {
				t.Fatal("accepted invalid folder download")
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("partial folder still present: %v", err)
			}
		})
	}
}
