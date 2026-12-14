package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const MaxClipboardEntries = 20000

// ClipboardEntry represents a single regular file or empty directory within a
// clipboard file/folder transfer batch.
type ClipboardEntry struct {
	Path    string // local source path on the sender
	RelPath string // slash-separated relative path from batch root
	Name    string // basename of this entry
	Size    int64  // 0 for directories
	IsDir   bool   // true for empty directory entries
}

// ValidateRelPath verifies that rel is a safe slash-separated relative path
// with no traversal, drive letters, backslashes, or invalid path segments.
func ValidateRelPath(rel string) (string, error) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") || strings.ContainsRune(rel, '\\') {
		return "", errors.New("文件路径无效")
	}
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		if seg == "." || seg == ".." || !validName(seg) {
			return "", errors.New("文件路径包含无效名称")
		}
	}
	return strings.Join(parts, "/"), nil
}

// EncodeRelPath percent-encodes each path segment of a slash-separated relative
// path while keeping '/' delimiters intact for HTTP headers.
func EncodeRelPath(rel string) string {
	parts := strings.Split(rel, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

// ParseRelPath decodes and validates a percent-encoded RelPathHeader value.
func ParseRelPath(encoded string) (string, error) {
	if encoded == "" || strings.HasPrefix(encoded, "/") || strings.HasSuffix(encoded, "/") {
		return "", errors.New("文件路径无效")
	}
	rawParts := strings.Split(encoded, "/")
	parts := make([]string, 0, len(rawParts))
	for _, raw := range rawParts {
		seg, err := url.PathUnescape(raw)
		if err != nil || seg == "." || seg == ".." || !validName(seg) {
			return "", errors.New("文件路径包含无效名称")
		}
		parts = append(parts, seg)
	}
	return strings.Join(parts, "/"), nil
}

// TopLevelSegment returns the first path segment of a validated relative path.
func TopLevelSegment(rel string) string {
	first, _, _ := strings.Cut(rel, "/")
	return first
}

// ExpandClipboardPaths converts a list of clipboard paths (regular files and/or
// directories) into a flat, deterministic list of transferable entries while
// preserving relative directory structure and empty directories. Symlinks are
// skipped to prevent cycles or escaping the copied folder.
func ExpandClipboardPaths(ctx context.Context, paths []string) ([]ClipboardEntry, error) {
	var entries []ClipboardEntry
	usedRoots := make(map[string]int, len(paths))

	uniqueRoot := func(base string) (string, error) {
		if !validName(base) {
			return "", fmt.Errorf("名称无效: %s", base)
		}
		key := strings.ToLower(base)
		n := usedRoots[key]
		usedRoots[key] = n + 1
		if n == 0 {
			return base, nil
		}
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		candidate := fmt.Sprintf("%s (%d)%s", stem, n+1, ext)
		if !validName(candidate) {
			return "", fmt.Errorf("名称无效: %s", base)
		}
		return candidate, nil
	}

	addEntry := func(e ClipboardEntry) error {
		if len(entries) >= MaxClipboardEntries {
			return fmt.Errorf("单次复制的文件数量超过上限（%d 个），请分批或压缩后再粘贴", MaxClipboardEntries)
		}
		entries = append(entries, e)
		return nil
	}

	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() {
			base := filepath.Base(p)
			if !validName(base) {
				continue
			}
			if err := addEntry(ClipboardEntry{
				Path: p,
				Name: base,
				Size: info.Size(),
			}); err != nil {
				return nil, err
			}
			continue
		}
		if !info.IsDir() {
			continue
		}
		rootName, err := uniqueRoot(filepath.Base(p))
		if err != nil {
			continue
		}
		// Track which directories contain at least one child file or subdir so
		// we emit explicit directory entries for empty directories only.
		dirHasChild := map[string]bool{}
		var dirs []struct {
			full string
			rel  string
			name string
		}
		walkErr := filepath.WalkDir(p, func(curr string, d fs.DirEntry, wErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if wErr != nil {
				// Skip unreadable entries instead of aborting the whole folder.
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			// Never follow symlinks inside copied folders.
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			relOS, err := filepath.Rel(p, curr)
			if err != nil {
				return nil
			}
			var relSlash string
			if relOS == "." {
				relSlash = rootName
			} else {
				relSlash = path.Join(rootName, filepath.ToSlash(relOS))
				if _, vErr := ValidateRelPath(relSlash); vErr != nil {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if d.IsDir() {
				if relOS != "." {
					dirHasChild[path.Dir(relSlash)] = true
				}
				dirs = append(dirs, struct {
					full string
					rel  string
					name string
				}{curr, relSlash, path.Base(relSlash)})
				return nil
			}
			fi, err := d.Info()
			if err != nil || !fi.Mode().IsRegular() {
				return nil
			}
			dirHasChild[path.Dir(relSlash)] = true
			return addEntry(ClipboardEntry{
				Path:    curr,
				RelPath: relSlash,
				Name:    d.Name(),
				Size:    fi.Size(),
			})
		})
		if walkErr != nil {
			return nil, walkErr
		}
		for _, dir := range dirs {
			if !dirHasChild[dir.rel] {
				if err := addEntry(ClipboardEntry{
					Path:    dir.full,
					RelPath: dir.rel,
					Name:    dir.name,
					Size:    0,
					IsDir:   true,
				}); err != nil {
					return nil, err
				}
			}
		}
	}

	if len(entries) == 0 {
		return nil, errors.New("未找到可复制的文件或文件夹")
	}
	return entries, nil
}
