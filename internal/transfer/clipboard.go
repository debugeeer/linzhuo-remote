package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// ClipboardItem describes one OS clipboard entry. Size counts file contents
// only. A folder travels as one stream, including its empty subdirectories.
type ClipboardItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Folder   bool   `json:"folder,omitempty"`
	Files    int    `json:"files,omitempty"`
	WireSize int64  `json:"wireSize,omitempty"`
	// Older peers send each folder entry separately.
	RelPath string `json:"relPath,omitempty"`
	IsDir   bool   `json:"isDir,omitempty"`
}

func (m ClipboardItem) ContentLength() int64 {
	if m.Folder {
		return m.WireSize
	}
	return m.Size
}

func (m ClipboardItem) ContentType() string {
	if m.Folder {
		return FolderContentType
	}
	return "application/octet-stream"
}

// ClipboardSource keeps paths local. Directory enumeration is deferred until
// the HTTPS transfer so it cannot hold up the input channel.
type ClipboardSource struct {
	Item ClipboardItem
	path string
	info os.FileInfo
	plan *FolderPlan
}

func InspectClipboardSource(path string) (ClipboardSource, error) {
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || !validName(name) {
		return ClipboardSource{}, errors.New("无法跨设备复制该名称，请检查文件名或文件夹名")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ClipboardSource{}, fmt.Errorf("无法读取「%s」，请检查文件是否存在以及访问权限", name)
	}
	item := ClipboardItem{Name: name, Folder: info.IsDir()}
	if folderLink(info) || (!item.Folder && !info.Mode().IsRegular()) {
		return ClipboardSource{}, fmt.Errorf("「%s」是链接或特殊文件，无法跨设备复制", name)
	}
	if !item.Folder {
		item.Size = info.Size()
	}
	return ClipboardSource{Item: item, path: path, info: info}, nil
}

func (src *ClipboardSource) Prepare(ctx context.Context) error {
	if !src.Item.Folder || src.plan != nil {
		return nil
	}
	if info, err := os.Lstat(src.path); err != nil || !os.SameFile(src.info, info) {
		return errors.New("文件夹已变化，请重新复制")
	}
	plan, err := ScanFolder(ctx, src.path)
	if err != nil {
		return err
	}
	src.plan = plan
	src.Item.Size, src.Item.Files, src.Item.WireSize = plan.Bytes, plan.Files, plan.WireSize
	return nil
}

func (src ClipboardSource) openFile() (*os.File, error) {
	changed := fmt.Errorf("「%s」已变化或无法读取，请重新复制", src.Item.Name)
	if info, err := os.Lstat(src.path); err != nil || folderLink(info) || !info.Mode().IsRegular() {
		return nil, changed
	}
	file, err := os.Open(src.path)
	if err != nil {
		return nil, changed
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(src.info, info) || info.Size() != src.Item.Size || !info.ModTime().Equal(src.info.ModTime()) {
		file.Close()
		return nil, changed
	}
	return file, nil
}

// Open streams a folder without creating an intermediate archive. Closing
// the reader also waits for any in-flight progress callback to finish.
func (src ClipboardSource) Open(ctx context.Context, progress func(int64, int) error) (io.ReadCloser, error) {
	if !src.Item.Folder {
		file, err := src.openFile()
		if err != nil {
			return nil, err
		}
		return &clipboardReader{Reader: io.NewSectionReader(file, 0, src.Item.Size), close: file.Close, progress: progress}, nil
	}
	if src.plan == nil {
		return nil, errors.New("文件夹清单已失效，请重新复制")
	}
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		writer.CloseWithError(src.plan.Write(ctx, writer, progress))
	}()
	return &clipboardReader{Reader: reader, close: func() error {
		err := reader.Close()
		<-done
		return err
	}}, nil
}

type clipboardReader struct {
	io.Reader
	close    func() error
	mu       sync.Mutex
	progress func(int64, int) error
}

func (r *clipboardReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > 0 && r.progress != nil {
		if e := r.progress(int64(n), 0); e != nil {
			return n, e
		}
	}
	return n, err
}

func (r *clipboardReader) Close() error {
	// The HTTP transport may still be reading when the peer rejects an upload.
	r.mu.Lock()
	r.progress = nil
	r.mu.Unlock()
	return r.close()
}

// ReceiveClipboard stages one item. Only complete batches reach the OS.
func ReceiveClipboard(ctx context.Context, target string, mode os.FileMode, body io.Reader, wireSize int64, folder bool, progress func(int64, int) error) (int64, int, error) {
	if folder {
		return ReceiveFolder(ctx, target, mode, body, wireSize, progress)
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return 0, 0, errors.New("无法在接收设备保存剪贴板文件，请检查权限和磁盘空间")
	}
	n, copyErr := io.CopyN(out, &clipboardReader{Reader: body, progress: progress}, wireSize)
	if copyErr == nil && ctx.Err() == nil {
		copyErr = out.Sync()
	}
	if err := errors.Join(copyErr, out.Close(), ctx.Err()); err != nil {
		_ = os.Remove(target)
		return 0, 0, errors.New("剪贴板文件传输未完成，请检查连接与磁盘空间")
	}
	return n, 1, nil
}
