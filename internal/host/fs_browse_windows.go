//go:build windows

package host

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"lanremote/internal/transfer"
)

func resolveWindowsKnownFolder(folderID *windows.KNOWNFOLDERID, serviceMode bool) string {
	if serviceMode {
		if dir, err := activeConsoleUserKnownFolder(folderID); err == nil && dir != "" {
			return filepath.Clean(dir)
		}
	}
	if dir, err := windows.KnownFolderPath(folderID, windows.KF_FLAG_DONT_VERIFY); err == nil {
		dir = strings.TrimSpace(dir)
		if dir != "" {
			return filepath.Clean(dir)
		}
	}
	return ""
}

func platformFSQuickRoots(serviceMode bool) []FSRoot {
	home := resolveWindowsKnownFolder(windows.FOLDERID_Profile, serviceMode)
	if home == "" {
		if h, err := platformMCPHomeDir(serviceMode); err == nil {
			home = filepath.Clean(h)
		}
	}
	desktop := resolveWindowsKnownFolder(windows.FOLDERID_Desktop, serviceMode)
	if desktop == "" && home != "" {
		desktop = filepath.Join(home, "Desktop")
	}
	downloads := resolveWindowsKnownFolder(windows.FOLDERID_Downloads, serviceMode)
	if downloads == "" {
		if d, err := platformMCPDownloadsDir(serviceMode); err == nil && d != "" {
			downloads = filepath.Clean(d)
		} else if d, err := transfer.Downloads(); err == nil && d != "" {
			downloads = filepath.Clean(d)
		} else if home != "" {
			downloads = filepath.Join(home, "Downloads")
		}
	}
	documents := resolveWindowsKnownFolder(windows.FOLDERID_Documents, serviceMode)
	if documents == "" && home != "" {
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
		if root.Path == "" {
			continue
		}
		key := strings.ToLower(root.Path)
		if seen[key] {
			continue
		}
		info, err := os.Stat(root.Path)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[key] = true
		out = append(out, root)
	}
	return out
}

func platformFSDriveRoots() []FSRoot {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return nil
	}
	out := make([]FSRoot, 0, 8)
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		rootPath := letter + `:\`
		ptr, err := windows.UTF16PtrFromString(rootPath)
		if err != nil {
			continue
		}
		driveType := windows.GetDriveType(ptr)
		switch driveType {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
			out = append(out, FSRoot{
				ID:    "drive-" + letter,
				Label: letter + ":",
				Kind:  "drive",
				Path:  rootPath,
			})
		}
	}
	return out
}
