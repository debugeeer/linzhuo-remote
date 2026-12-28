package host

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"lanremote/internal/transfer"
)

func samplePNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	img.SetNRGBA(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakeImageClipboardDevice struct {
	seq         uint64
	probePNG    []byte
	pastedPNG   []byte
	writtenPNG  []byte
	sentPaste   bool
}

func (f *fakeImageClipboardDevice) ClipboardAvailable() bool                       { return true }
func (f *fakeImageClipboardDevice) ClipboardSeq() uint64                           { return f.seq }
func (f *fakeImageClipboardDevice) ClipboardSendPaste(context.Context) error       { f.sentPaste = true; return nil }
func (f *fakeImageClipboardDevice) ClipboardPaste(context.Context, string) error   { return nil }
func (f *fakeImageClipboardDevice) ClipboardCopy(context.Context) (string, error)  { return "", nil }
func (f *fakeImageClipboardDevice) ClipboardRead(context.Context) (string, error)  { return "", nil }
func (f *fakeImageClipboardDevice) ClipboardReadImage(context.Context) ([]byte, error) {
	return f.probePNG, nil
}
func (f *fakeImageClipboardDevice) ClipboardWriteImage(_ context.Context, p []byte) error {
	f.writtenPNG = append([]byte(nil), p...)
	f.seq++
	return nil
}
func (f *fakeImageClipboardDevice) ClipboardPasteImage(_ context.Context, p []byte) error {
	f.pastedPNG = append([]byte(nil), p...)
	f.seq++
	return nil
}
func (f *fakeImageClipboardDevice) ClipboardProbe(_ context.Context, known uint64) (uint64, string, []string, bool, error) {
	return f.seq, "", nil, false, nil
}
func (f *fakeImageClipboardDevice) ClipboardProbeWithImage(_ context.Context, known uint64) (uint64, string, []string, []byte, bool, error) {
	if f.seq == known || len(f.probePNG) == 0 {
		return f.seq, "", nil, nil, false, nil
	}
	return f.seq, "", nil, f.probePNG, true, nil
}

func TestClipboardImageUploadDownloadAndPaste(t *testing.T) {
	pngData := samplePNGBytes(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{
		id:        "sess-img",
		ctx:       ctx,
		cancel:    cancel,
		connected: make(chan struct{}),
		source:    netip.MustParseAddr("192.168.1.5"),
		token:     "tok-secret",
	}
	close(s.connected)
	h := &host{
		options: Options{approvals: true},
		active:  s,
	}
	s.host = h

	// 1. Upload PNG to target host
	req := httptest.NewRequest(http.MethodPost, ClipboardImagePath, bytes.NewReader(pngData))
	req.RemoteAddr = "192.168.1.5:55555"
	req.Header.Set("Authorization", "Bearer tok-secret")
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set(transfer.SessionHeader, "sess-img")
	w := httptest.NewRecorder()
	h.clipboardImageUpload(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", w.Code, w.Body.String())
	}
	var uploaded struct {
		ImageID string `json:"imageId"`
		Bytes   int    `json:"bytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil || uploaded.ImageID == "" || uploaded.Bytes != len(pngData) {
		t.Fatalf("unexpected upload response: %s (%v)", w.Body.String(), err)
	}

	// 2. Run clipboard-paste-image on fake device
	dev := &fakeImageClipboardDevice{seq: 10}
	var res clipboardResult
	pasteReq, _ := json.Marshal(map[string]any{"type": "clipboard-paste-image", "id": "p1", "imageId": uploaded.ImageID})
	s.runClipboard(dev, "clipboard-paste-image", pasteReq, &res)
	if res.Error != "" || !bytes.Equal(dev.pastedPNG, pngData) || res.Seq == nil || *res.Seq != 11 {
		t.Fatalf("paste-image result=%+v pastedLen=%d", res, len(dev.pastedPNG))
	}

	// 3. Probe copied image and download via GET /files/clipboard/image
	dev.probePNG = pngData
	dev.seq = 12
	var probeRes clipboardResult
	probeReq, _ := json.Marshal(map[string]any{"type": "clipboard-probe", "id": "pr1", "knownSeq": 11, "images": true})
	s.runClipboard(dev, "clipboard-probe", probeReq, &probeRes)
	if probeRes.Error != "" || probeRes.ImageID == "" || probeRes.ImageBytes != len(pngData) {
		t.Fatalf("probe-image result=%+v", probeRes)
	}

	dlReq := httptest.NewRequest(http.MethodGet, ClipboardImagePath+"?id="+probeRes.ImageID, nil)
	dlReq.RemoteAddr = "192.168.1.5:55556"
	dlReq.Header.Set("Authorization", "Bearer tok-secret")
	dlReq.Header.Set(transfer.SessionHeader, "sess-img")
	dlW := httptest.NewRecorder()
	h.clipboardImageDownload(dlW, dlReq)
	if dlW.Code != http.StatusOK || !bytes.Equal(dlW.Body.Bytes(), pngData) {
		t.Fatalf("download status=%d len=%d", dlW.Code, dlW.Body.Len())
	}
}
