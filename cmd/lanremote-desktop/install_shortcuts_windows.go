//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

var (
	shortcutCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	shortcutCopyFile       = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileW")
	shortcutClass          = ole.NewGUID("{00021401-0000-0000-C000-000000000046}")
	shortcutInterface      = ole.NewGUID("{000214F9-0000-0000-C000-000000000046}") // IShellLinkW
	shortcutPersistFile    = ole.NewGUID("{0000010B-0000-0000-C000-000000000046}")
)

// COM method order is defined by IShellLinkW and IPersistFile respectively.
type shortcutLinkVtbl struct {
	ole.IUnknownVtbl
	getPath, getIDList, setIDList, getDescription, setDescription        uintptr
	getWorkingDirectory, setWorkingDirectory, getArguments, setArguments uintptr
	getHotkey, setHotkey, getShowCmd, setShowCmd, getIcon, setIcon       uintptr
	setRelativePath, resolve, setPath                                    uintptr
}

type shortcutFileVtbl struct {
	ole.IUnknownVtbl
	getClassID, isDirty, load, save uintptr
}

// Called only during installation. Never run the GUI as the installer account.
func installDesktopShortcuts() error {
	target := serviceBinaryPath()
	if !shortcutLocalPath(target, false) {
		return errors.New("邻桌安装文件不可用")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err != nil && err != syscall.Errno(1) { // S_FALSE still requires CoUninitialize
		return errors.New("无法初始化快捷方式组件")
	}
	defer windows.CoUninitialize()

	// IPersistFile.Save may overwrite a file. Only use it in a fresh, protected
	// staging directory. Public entries are always published without replacement.
	dir, err := os.MkdirTemp(filepath.Dir(target), ".shortcut-")
	if err != nil {
		return errors.New("无法暂存邻桌快捷方式")
	}
	defer os.Remove(dir)
	staged := filepath.Join(dir, "邻桌.lnk")
	defer os.Remove(staged)
	if !shortcutFile(staged, target, true) || !shortcutFile(staged, target, false) {
		return errors.New("邻桌快捷方式生成或验证失败")
	}
	var failures []error
	for _, folder := range []struct {
		id    *windows.KNOWNFOLDERID
		label string
	}{
		{windows.FOLDERID_PublicDesktop, "公共桌面"},
		{windows.FOLDERID_CommonPrograms, "开始菜单"},
	} {
		dest, err := windows.KnownFolderPath(folder.id, 0)
		if err == nil && shortcutLocalPath(dest, true) {
			name := publishShortcut(staged, dest, func(path string) bool {
				return shortcutFile(path, target, false)
			})
			if name != "" {
				log.Printf("[install] %s已验证 %s", folder.label, name)
				continue
			}
		}
		failures = append(failures, errors.New(folder.label+"快捷方式无法创建或验证"))
	}
	return errors.Join(failures...)
}

func shortcutLocalPath(path string, directory bool) bool {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || !filepath.IsAbs(path) {
		return false
	}
	root, err := windows.UTF16PtrFromString(vol + "\\")
	if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(resolved, path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && (directory && info.IsDir() || !directory && info.Mode().IsRegular())
}

func publishShortcut(staged, dir string, verify func(string) bool) string {
	from, err := windows.UTF16PtrFromString(staged)
	if err != nil {
		return ""
	}
	for _, name := range []string{"邻桌.lnk", "邻桌（新版）.lnk"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			to, err := windows.UTF16PtrFromString(path)
			if err != nil {
				continue
			}
			// TRUE = bFailIfExists. Even a racing creator keeps its own entry.
			shortcutCopyFile.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 1)
		}
		if verify(path) {
			return name
		}
	}
	return ""
}

// Save a new link or read an existing one without Resolve, shell execution or UI.
func shortcutFile(path, target string, create bool) bool {
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	var link *ole.IUnknown
	hr, _, _ := shortcutCreateInstance.Call(uintptr(unsafe.Pointer(shortcutClass)), 0,
		windows.CLSCTX_INPROC_SERVER, uintptr(unsafe.Pointer(shortcutInterface)), uintptr(unsafe.Pointer(&link)))
	if hr != 0 || link == nil {
		return false
	}
	defer link.Release()
	var persist *ole.IUnknown
	if link.PutQueryInterface(shortcutPersistFile, &persist) != nil || persist == nil {
		return false
	}
	defer persist.Release()
	l := (*shortcutLinkVtbl)(unsafe.Pointer(link.RawVTable))
	p := (*shortcutFileVtbl)(unsafe.Pointer(persist.RawVTable))
	if create {
		exe, err := windows.UTF16PtrFromString(target)
		if err != nil {
			return false
		}
		hr, _, _ = syscall.SyscallN(l.setPath, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(exe)))
		if hr != 0 {
			return false
		}
		dir, err := windows.UTF16PtrFromString(filepath.Dir(target))
		if err != nil {
			return false
		}
		hr, _, _ = syscall.SyscallN(l.setWorkingDirectory, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(dir)))
		if hr != 0 {
			return false
		}
		hr, _, _ = syscall.SyscallN(l.setShowCmd, uintptr(unsafe.Pointer(link)), windows.SW_SHOWNORMAL)
		if hr != 0 {
			return false
		}
		hr, _, _ = syscall.SyscallN(p.save, uintptr(unsafe.Pointer(persist)), uintptr(unsafe.Pointer(file)), 1)
		return hr == 0
	}

	// Pin the file against replacement and reject directories and reparse points.
	h, err := windows.CreateFile(file, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 ||
		info.FileSizeHigh != 0 || info.FileSizeLow > 1<<20 {
		return false
	}
	// MS-SHLLINK ShellLinkHeader. Never endorse a link requesting elevation,
	// an installer, a shim, arguments, or a hidden/minimized first launch.
	var header [76]byte
	var n uint32
	if windows.ReadFile(h, header[:], &n, nil) != nil || n != uint32(len(header)) {
		return false
	}
	const forbidden = 0x20 | 0x1000 | 0x2000 | 0x20000
	if binary.LittleEndian.Uint32(header[:4]) != n || binary.LittleEndian.Uint32(header[20:24])&forbidden != 0 ||
		binary.LittleEndian.Uint32(header[60:64]) != windows.SW_SHOWNORMAL {
		return false
	}
	const readOnlyDenyWrites = 0x20 // STGM_READ | STGM_SHARE_DENY_WRITE
	hr, _, _ = syscall.SyscallN(p.load, uintptr(unsafe.Pointer(persist)), uintptr(unsafe.Pointer(file)), readOnlyDenyWrites)
	if hr != 0 {
		return false
	}
	const rawPath = 4 // SLGP_RAWPATH
	buf := make([]uint16, 32768)
	hr, _, _ = syscall.SyscallN(l.getPath, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, rawPath)
	if hr != 0 || !strings.EqualFold(windows.UTF16ToString(buf), target) {
		return false
	}
	buf[0] = 0
	hr, _, _ = syscall.SyscallN(l.getWorkingDirectory, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if hr != 0 || buf[0] != 0 && !strings.EqualFold(windows.UTF16ToString(buf), filepath.Dir(target)) {
		return false
	}
	buf[0] = 0
	hr, _, _ = syscall.SyscallN(l.getArguments, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return hr == 0 && buf[0] == 0
}
