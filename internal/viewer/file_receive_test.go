package viewer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"lanremote/internal/transfer"
)

type downloadTransport func(*http.Request) (*http.Response, error)

func (rt downloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// Simulate a TLS stream dropping after three bytes without using a real device.
func TestSharedReaderResumesOnlyMatchingFile(t *testing.T) {
	for _, change := range []string{"", "ETag", "Content-Range", transfer.NameHeader} {
		t.Run("changed-"+change, func(t *testing.T) {
			calls, acks := 0, 0
			dir := t.TempDir()
			src := &sharedReader{ctx: context.Background(), address: "https://test.invalid/files/download?id=id", token: "t", selection: receiveRequest{ID: "id", Name: "file.txt", Size: 6, Session: "one"}, progress: func(bool) error { return nil }}
			src.client = &http.Client{Transport: downloadTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get(transfer.SessionHeader) != "one" || r.Header.Get("Authorization") != "Bearer t" || r.Header.Get(transfer.StreamHeader) != "1" {
					t.Fatal("missing session authentication")
				}
				if r.Method == "POST" {
					acks++
					if r.Header.Get("Range") != "" {
						t.Fatal("unexpected range on ack")
					}
					if _, err := os.Stat(filepath.Join(dir, "Linzhuo", "file.txt")); err != nil {
						t.Fatal("acknowledged unpublished file")
					}
					return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
				}
				calls++
				resp := &http.Response{StatusCode: http.StatusOK, ContentLength: 6, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("abc"))}
				resp.Header.Set("ETag", `"id"`)
				resp.Header.Set("Content-Type", fileContentType)
				resp.Header.Set(transfer.NameHeader, "file.txt")
				if calls == 2 {
					if r.Header.Get("Range") != "bytes=3-" {
						t.Fatal("did not resume at committed offset")
					}
					resp.StatusCode = 206
					resp.Header.Set("Content-Range", "bytes 3-5/6")
					resp.ContentLength = 3
					resp.Body = io.NopCloser(strings.NewReader("def"))
					if change != "" {
						resp.Header.Set(change, "unexpected")
					}
				}
				return resp, nil
			})}
			defer src.closeBody()
			if err := src.open(); err != nil {
				t.Fatal(err)
			}
			result, err := transfer.Receive(src.ctx, dir, "file.txt", src, 6)
			if calls != 2 {
				t.Fatalf("GETs=%d", calls)
			}
			if change != "" {
				if err == nil || src.problem == nil || acks != 0 {
					t.Fatal("changed response accepted")
				}
				if entries, e := os.ReadDir(filepath.Join(dir, "Linzhuo")); e != nil || len(entries) != 0 {
					t.Fatal("partial data leaked")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "Linzhuo", result.Name))
			if err != nil || string(data) != "abcdef" || !src.confirm() || acks != 1 {
				t.Fatalf("data %q ack=%d err=%v", data, acks, err)
			}
		})
	}
}

func TestSharedReaderNoRetryAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	src := &sharedReader{ctx: ctx, selection: receiveRequest{Size: 10}}
	if _, err := src.Read(make([]byte, 10)); !errors.Is(err, context.Canceled) || src.retries != 0 {
		t.Fatalf("retry after cancellation: %v", err)
	}
}

func TestSharedReaderBrowserLargeFileHeaders(t *testing.T) {
	// No large fixture is allocated. Both desktop and browser paths validate
	// the same signed-in session selection before opening the stream.
	req := receiveRequest{ID: "id", Session: "s", Name: "file.bin", Size: 5 << 30}
	if !req.valid() {
		t.Fatal("large browser download rejected")
	}
	w := httptest.NewRecorder()
	attachmentHeaders(w, req.Name, req.Size)
	if w.Header().Get("Content-Length") != strconv.FormatInt(req.Size, 10) || !strings.Contains(w.Header().Get("Content-Disposition"), req.Name) {
		t.Fatalf("invalid headers %v", w.Header())
	}
	req.Size = transfer.MaxStreamBytes + 1
	if req.valid() {
		t.Fatal("unsafe JS size accepted")
	}
}
