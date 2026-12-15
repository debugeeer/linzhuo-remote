package transfer

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
)

const (
	DirectClipboardContentType = "application/vnd.linzhuo.direct-clipboard-v1"
	// Only the selected roots are in the manifest. Directory entries travel
	// inside the folder streams, independent of this metadata bound.
	maxDirectManifest = 16 << 20
)

// The controller authenticates separately with each host. The only secret
// exchanged between them is a single-use read grant for this selection.
type DirectClipboardGrantRequest struct {
	FileBatch     string `json:"fileBatch"`
	ExpectedCount int    `json:"expectedCount"`
	TargetIP      string `json:"targetIP"`
}

type DirectClipboardGrant struct {
	Grant string `json:"grant"`
}

type DirectClipboardRequest struct {
	SourceAddress     string `json:"sourceAddress"`
	SourceFingerprint string `json:"sourceFingerprint"`
	Grant             string `json:"grant"`
	ExpectedCount     int    `json:"expectedCount"`
	FullSpeed         *bool  `json:"fullSpeed"`
}

var errDirectManifest = errors.New("直传文件清单无效或已变化，请在来源设备重新复制")

func validDirectItems(items []ClipboardItem) bool {
	if len(items) == 0 || len(items) > MaxClipboardEntries {
		return false
	}
	var total int64
	var files int
	for _, item := range items {
		if !validName(item.Name) || item.IsDir || item.RelPath != "" || item.Size < 0 || item.ContentLength() > math.MaxInt64-total {
			return false
		}
		count := 1
		if item.Folder {
			if item.WireSize < folderHeaderSize || item.Size > item.WireSize-folderHeaderSize || item.Files < 0 ||
				int64(item.Files) > (item.WireSize-item.Size-folderHeaderSize)/(folderHeaderSize+1) {
				return false
			}
			count = item.Files
		} else if item.Files != 0 || item.WireSize != 0 {
			return false
		}
		if count > math.MaxInt-files {
			return false
		}
		files += count
		total += item.ContentLength()
	}
	return true
}

// A length-prefixed JSON array followed by exactly one stream per item, in
// order. Never disclose the per-item IDs used on the controller's routes.
func WriteDirectClipboardManifest(w io.Writer, items []ClipboardItem) error {
	if !validDirectItems(items) {
		return errDirectManifest
	}
	roots := make([]ClipboardItem, len(items))
	for i, item := range items {
		item.ID = ""
		roots[i] = item
	}
	payload, err := json.Marshal(roots)
	if err != nil || len(payload) > maxDirectManifest {
		return errDirectManifest
	}
	if err := binary.Write(w, binary.BigEndian, uint32(len(payload))); err != nil {
		return err
	}
	n, err := w.Write(payload)
	if err == nil && n != len(payload) {
		return io.ErrShortWrite
	}
	return err
}

func ReadDirectClipboardManifest(r io.Reader, expectedCount int) ([]ClipboardItem, error) {
	var n uint32
	if expectedCount <= 0 || expectedCount > MaxClipboardEntries || binary.Read(r, binary.BigEndian, &n) != nil || n == 0 || n > maxDirectManifest {
		return nil, errDirectManifest
	}
	// Decode one root at a time to reject arrays with more entries than the
	// user selected. LimitReader prevents decoder read-ahead into the first file.
	limited := &io.LimitedReader{R: r, N: int64(n)}
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return nil, errDirectManifest
	}
	items := make([]ClipboardItem, expectedCount)
	for i := range items {
		if !dec.More() || dec.Decode(&items[i]) != nil || items[i].ID != "" {
			return nil, errDirectManifest
		}
	}
	if token, err := dec.Token(); err != nil || token != json.Delim(']') || dec.Decode(new(json.RawMessage)) != io.EOF || limited.N != 0 || !validDirectItems(items) {
		return nil, errDirectManifest
	}
	return items, nil
}

type ClipboardProgress struct {
	Completed  int    `json:"completed"`
	Total      int    `json:"total"`
	Folders    int    `json:"folders,omitempty"`
	Name       string `json:"name,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
	FilesDone  int    `json:"filesDone,omitempty"`
	FilesTotal int    `json:"filesTotal,omitempty"`
	Scanning   bool   `json:"scanning,omitempty"`
}

type ClipboardBatchResult struct {
	Done       bool     `json:"done,omitempty"`
	Empty      bool     `json:"empty,omitempty"`
	Skipped    bool     `json:"skipped,omitempty"`
	Error      string   `json:"error,omitempty"`
	Batch      string   `json:"batch,omitempty"`
	Files      []string `json:"files,omitempty"`
	Count      int      `json:"count"`
	Folders    int      `json:"folders,omitempty"`
	Name       string   `json:"name,omitempty"`
	FilesTotal int      `json:"filesTotal"`
	Seq        uint64   `json:"seq"`
}
