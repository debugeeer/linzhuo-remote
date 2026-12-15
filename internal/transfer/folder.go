package transfer

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// FolderContentType distinguishes directory streams from ordinary files, even
// when an older peer ignores clipboard capability flags.
const FolderContentType = "application/vnd.linzhuo.folder-v1"

// Each frame starts with a big-endian uint16 path length and int64 size,
// followed by a slash-separated UTF-8 path and the exact file contents.
// Directories precede their children and have size -1. A zero header ends
// the stream. The caller supplies the top-level directory name separately.
const folderHeaderSize = 10

var (
	errFolderRead    = errors.New("无法读取文件夹，请检查文件是否存在且有权访问")
	errFolderChanged = errors.New("文件夹内容已变化，请重新复制")
	errFolderInvalid = errors.New("文件夹数据不完整或格式无效，请重新复制")
	errFolderName    = errors.New("文件夹内有不兼容的名称或路径过长，请修改后重试")
	errFolderSpecial = errors.New("文件夹内含链接或特殊文件，无法直接复制")
	errFolderWrite   = errors.New("无法保存文件夹，请检查同名冲突、目录权限和磁盘空间")
	errFolderCopy    = errors.New("文件夹传输中断，请检查文件、连接和磁盘空间")
)

type folderEntry struct {
	name string
	info os.FileInfo
}

// FolderPlan is a metadata snapshot. It holds no open files or file contents.
type FolderPlan struct {
	Bytes    int64
	Files    int
	WireSize int64
	path     string
	entries  []folderEntry
}

func walkFolder(ctx context.Context, path string, visit func(*os.Root, folderEntry) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, err := os.Lstat(path)
	if err != nil {
		return errFolderRead
	}
	if !base.IsDir() || folderLink(base) {
		return errFolderSpecial
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return errFolderRead
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return errFolderRead
		}
		if name != "." && (len(name) > math.MaxUint16 || !validName(d.Name())) {
			return errFolderName
		}
		// Directory listings on Windows can carry stale metadata. Query the
		// actual entry for the snapshot and avoid following a final link.
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return errFolderRead
		}
		if folderLink(info) || (!info.IsDir() && !info.Mode().IsRegular()) {
			return errFolderSpecial
		}
		if d.IsDir() != info.IsDir() || (name == "." && !os.SameFile(base, info)) {
			return errFolderChanged
		}
		return visit(root, folderEntry{name, info})
	})
}

// ScanFolder calculates the exact Content-Length without staging an archive.
func ScanFolder(ctx context.Context, path string) (*FolderPlan, error) {
	if path == "" {
		return nil, errFolderRead
	}
	plan := &FolderPlan{path: filepath.Clean(path), WireSize: folderHeaderSize}
	err := walkFolder(ctx, plan.path, func(_ *os.Root, entry folderEntry) error {
		plan.entries = append(plan.entries, entry)
		if entry.name == "." {
			return nil
		}
		header := int64(folderHeaderSize + len(entry.name))
		var size int64
		if !entry.info.IsDir() {
			size = entry.info.Size()
			plan.Files++
		}
		if size < 0 || size > math.MaxInt64-header-plan.WireSize {
			return errors.New("文件夹内容过大，无法传输")
		}
		plan.WireSize += header + size
		plan.Bytes += size
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

func (e folderEntry) matches(info os.FileInfo) bool {
	return info != nil && os.SameFile(e.info, info) && e.info.Mode() == info.Mode() &&
		e.info.Size() == info.Size() && e.info.ModTime().Equal(info.ModTime())
}

// Write streams the scanned tree in deterministic order. Progress reports
// payload-byte and completed-file deltas, excluding all framing and directory entries.
func (plan *FolderPlan) Write(ctx context.Context, w io.Writer, progress func(int64, int) error) error {
	out := bufio.NewWriterSize(w, 64<<10)
	buf := make([]byte, 128<<10)
	next := 0
	err := walkFolder(ctx, plan.path, func(root *os.Root, entry folderEntry) error {
		if next >= len(plan.entries) || plan.entries[next].name != entry.name || !plan.entries[next].matches(entry.info) {
			return errFolderChanged
		}
		next++
		if entry.name == "." {
			return nil
		}
		size := entry.info.Size()
		if entry.info.IsDir() {
			size = -1
		}
		var header [folderHeaderSize]byte
		binary.BigEndian.PutUint16(header[:2], uint16(len(entry.name)))
		binary.BigEndian.PutUint64(header[2:], uint64(size))
		if _, err := out.Write(header[:]); err != nil {
			return errFolderCopy
		}
		if _, err := out.WriteString(entry.name); err != nil {
			return errFolderCopy
		}
		if size < 0 {
			return nil
		}
		file, err := root.Open(filepath.FromSlash(entry.name))
		if err != nil {
			return errFolderRead
		}
		defer file.Close()
		if info, err := file.Stat(); err != nil || !entry.matches(info) {
			return errFolderChanged
		}
		if err := copyFolderData(ctx, out, file, size, buf, progress); err != nil {
			return err
		}
		if info, err := file.Stat(); err != nil || !entry.matches(info) {
			return errFolderChanged
		}
		if progress != nil {
			return progress(0, 1)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if next != len(plan.entries) {
		return errFolderChanged
	}
	var end [folderHeaderSize]byte
	if _, err := out.Write(end[:]); err != nil || out.Flush() != nil {
		return errFolderCopy
	}
	return nil
}

// ReceiveFolder creates a new directory and removes it on any failure. Paths
// are validated before conversion to native separators. Exclusive creation
// rejects duplicate entries, including names that collide on the target OS.
func ReceiveFolder(ctx context.Context, target string, fileMode os.FileMode, body io.Reader, wireSize int64, progress func(int64, int) error) (int64, int, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if wireSize < folderHeaderSize {
		return 0, 0, errFolderInvalid
	}
	name := filepath.Base(target)
	if !validName(name) {
		return 0, 0, errFolderName
	}
	parent, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return 0, 0, errFolderWrite
	}
	defer parent.Close()
	dirMode := fileMode | ((fileMode & 0o444) >> 2)
	if err := parent.Mkdir(name, dirMode); err != nil {
		return 0, 0, errFolderWrite
	}
	keep := false
	defer func() {
		if !keep {
			_ = parent.RemoveAll(name)
		}
	}()
	root, err := parent.OpenRoot(name)
	if err != nil {
		return 0, 0, errFolderWrite
	}
	defer root.Close()
	in := bufio.NewReaderSize(io.LimitReader(body, wireSize), 64<<10)
	buf := make([]byte, 128<<10)
	var total int64
	var files int
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		header := buf[:folderHeaderSize]
		if _, err := io.ReadFull(in, header); err != nil {
			return 0, 0, errFolderInvalid
		}
		wireSize -= folderHeaderSize
		length := int64(binary.BigEndian.Uint16(header[:2]))
		size := int64(binary.BigEndian.Uint64(header[2:]))
		if length == 0 {
			if size != 0 || wireSize != 0 {
				return 0, 0, errFolderInvalid
			}
			if err := ctx.Err(); err != nil {
				return 0, 0, err
			}
			keep = true
			return total, files, nil
		}
		wireSize -= length
		if size < -1 || wireSize < folderHeaderSize || size > wireSize-folderHeaderSize {
			return 0, 0, errFolderInvalid
		}
		if _, err := io.ReadFull(in, buf[:length]); err != nil {
			return 0, 0, errFolderInvalid
		}
		rel := string(buf[:length])
		for part := range strings.SplitSeq(rel, "/") {
			if !validName(part) {
				return 0, 0, errFolderName
			}
		}
		path := filepath.FromSlash(rel)
		if size == -1 {
			if err := root.Mkdir(path, dirMode); err != nil {
				return 0, 0, errFolderWrite
			}
			continue
		}
		file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
		if err != nil {
			return 0, 0, errFolderWrite
		}
		copyErr := copyFolderData(ctx, file, in, size, buf, progress)
		closeErr := file.Close()
		if copyErr != nil {
			return 0, 0, copyErr
		}
		if closeErr != nil {
			return 0, 0, errFolderWrite
		}
		wireSize -= size
		total += size
		files++
		if progress != nil {
			if err := progress(0, 1); err != nil {
				return 0, 0, err
			}
		}
	}
}

func copyFolderData(ctx context.Context, dst io.Writer, src io.Reader, size int64, buf []byte, progress func(int64, int) error) error {
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buf[:min(size, int64(len(buf)))]
		if _, err := io.ReadFull(src, chunk); err != nil {
			return errFolderCopy
		}
		if n, err := dst.Write(chunk); err != nil || n != len(chunk) {
			return errFolderCopy
		}
		size -= int64(len(chunk))
		if progress != nil {
			if err := progress(int64(len(chunk)), 0); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
