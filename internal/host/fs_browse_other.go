//go:build !windows

package host

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"lanremote/internal/transfer"
)

func platformFSQuickRoots(_ bool) []FSRoot {
	home, _ := os.UserHomeDir()
	home = strings.TrimSpace(home)
	if home != "" {
		home = filepath.Clean(home)
	}
	downloads, _ := transfer.Downloads()
	downloads = strings.TrimSpace(downloads)
	if downloads != "" {
		downloads = filepath.Clean(downloads)
	} else if home != "" {
		downloads = filepath.Join(home, "Downloads")
	}

	var desktop, documents string
	if home != "" {
		desktop = filepath.Join(home, "Desktop")
		documents = filepath.Join(home, "Documents")
	}

	candidates := []FSRoot{
		{ID: "desktop", Label: "桌面", Kind: "quick", Path: desktop},
		{ID: "downloads", Label: "下载", Kind: "quick", Path: downloads},
		{ID: "documents", Label: "文档", Kind: "quick", Path: documents},
		{ID: "home", Label: "主目录", Kind: "quick", Path: home},
	}
	out := make([]FSRoot, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, root := range candidates {
		if root.Path == "" || seen[root.Path] {
			continue
		}
		info, err := os.Stat(root.Path)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[root.Path] = true
		out = append(out, root)
	}
	return out
}

func platformFSDriveRoots() []FSRoot {
	out := []FSRoot{
		{ID: "root", Label: "根目录", Kind: "drive", Path: "/"},
	}
	switch runtime.GOOS {
	case "darwin":
		entries, err := os.ReadDir("/Volumes")
		if err != nil {
			return out
		}
		var names []string
		for _, entry := range entries {
			name := entry.Name()
			if name == "" || strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join("/Volumes", name)
			// Skip the root-volume symlink (e.g. "Macintosh HD" -> "/").
			if resolved, err := filepath.EvalSymlinks(full); err == nil && filepath.Clean(resolved) == "/" {
				continue
			}
			info, err := os.Stat(full)
			if err != nil || !info.IsDir() {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			out = append(out, FSRoot{
				ID:    "vol-" + strings.ToLower(name),
				Label: name,
				Kind:  "drive",
				Path:  filepath.Join("/Volumes", name),
			})
		}
	default:
		if info, err := os.Stat("/mnt"); err == nil && info.IsDir() {
			out = append(out, FSRoot{
				ID:    "mnt",
				Label: "/mnt",
				Kind:  "drive",
				Path:  "/mnt",
			})
		}
	}
	return out
}
