package main

import (
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf16"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	autoStartRegPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartApprovalPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
	autoStartRegName      = "Linzhuo"
	minimizedArg          = "--minimized"
)

// These non-sensitive result codes also travel in the installation receipt.
const (
	autoStartSkipped byte = iota
	autoStartDisabled
	autoStartValid
	autoStartRepaired
	autoStartPreserved
	autoStartFailed
)

var autoStartMu sync.Mutex

func hasMinimizedArg(args []string) bool {
	for _, arg := range args {
		if arg == minimizedArg {
			return true
		}
	}
	return false
}

func autoStartCommand(exe string) string {
	return fmt.Sprintf(`"%s" %s`, exe, minimizedArg)
}

// Only the desktop user's Run value is managed. StartupApproved belongs to
// Windows. Never rewrite it to override a user's decision in Startup Apps.
func autoStartAllowed() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autoStartApprovalPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	data, _, err := k.GetBinaryValue(autoStartRegName)
	if errors.Is(err, registry.ErrNotExist) {
		return true, nil
	}
	if err != nil || len(data) != 12 {
		return false, err
	}
	status := binary.LittleEndian.Uint32(data)
	return status == 2 || status == 6, nil
}

func readAutoStart() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	// Reject non-REG_SZ, truncated values, embedded NULs and custom data.
	var buf [4096]byte
	n, typ, err := k.GetValue(autoStartRegName, buf[:])
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if typ != registry.SZ || n < 2 || n%2 != 0 || binary.LittleEndian.Uint16(buf[n-2:n]) != 0 {
		return "", registry.ErrUnexpectedType
	}
	chars := make([]uint16, n/2-1)
	for i := range chars {
		chars[i] = binary.LittleEndian.Uint16(buf[2*i:])
		if chars[i] == 0 {
			return "", registry.ErrUnexpectedType
		}
	}
	return string(utf16.Decode(chars)), nil
}

func writeAutoStart(command string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if command == "" {
		return k.DeleteValue(autoStartRegName)
	}
	return k.SetStringValue(autoStartRegName, command)
}

// Only a confirmed missing file permits migration. Access errors, reparse
// points and nonlocal targets must not look like an uninstalled old copy.
func probeAutoStartImage(path string) (bool, error) {
	vol := filepath.VolumeName(path)
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil || len(vol) != 2 || !filepath.IsAbs(path) || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return false, errors.New("邻桌程序路径无效")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !info.Mode().IsRegular() || !strings.EqualFold(resolved, path) {
		return false, errors.New("无法确认邻桌安装路径")
	}
	return true, nil
}

type autoStartSettings struct {
	image    string
	standard []string
	read     func() (string, error)
	write    func(string) error
	allowed  func() (bool, error)
	probe    func(string) (bool, error)
}

func currentAutoStart() (*autoStartSettings, error) {
	t := windows.GetCurrentProcessToken()
	user, err := t.GetTokenUser()
	var session uint32
	if err != nil || user == nil || user.User.Sid == nil || user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) ||
		windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 {
		return nil, errors.New("仅可在当前用户桌面设置开机自启")
	}
	image, err := os.Executable()
	if err != nil {
		return nil, errors.New("无法定位邻桌程序")
	}
	s := &autoStartSettings{image: image, read: readAutoStart, write: writeAutoStart, allowed: autoStartAllowed, probe: probeAutoStartImage}
	if local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DONT_VERIFY); err == nil {
		s.standard = append(s.standard, filepath.Join(local, "Programs", "Linzhuo", "Linzhuo.exe"))
	}
	if programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DONT_VERIFY); err == nil {
		s.standard = append(s.standard, filepath.Join(programs, "Linzhuo", "Linzhuo.exe"), filepath.Join(programs, "LinzhuoService", "Linzhuo.exe"))
	}
	return s, nil
}

// Match only the complete command written by this app. Never execute or
// inspect a path supplied by a custom command, even if named Linzhuo.exe.
func (s *autoStartSettings) target(command string) string {
	for _, path := range s.standard {
		if strings.EqualFold(command, autoStartCommand(path)) && strings.HasSuffix(command, " "+minimizedArg) {
			return path
		}
	}
	return ""
}

func (s *autoStartSettings) replace(before, after string) error {
	if after != "" {
		if ok, err := s.allowed(); err != nil || !ok {
			return errors.New("请先在 Windows 启动应用中启用邻桌")
		}
		if ok, err := s.probe(s.image); err != nil || !ok {
			return errors.New("无法确认当前邻桌安装文件")
		}
	}
	if current, err := s.read(); err != nil || current != before {
		return errors.New("开机自启项已变化，请刷新后重试")
	}
	if err := s.write(after); err != nil {
		return errors.New("无法写入开机自启项")
	}
	if current, err := s.read(); err == nil && current == after {
		if after == "" {
			return nil
		}
		allowed, readErr := s.allowed()
		exists, statErr := s.probe(s.image)
		if readErr == nil && allowed && statErr == nil && exists {
			return nil
		}
	}
	// Do not undo a concurrent edit. Restore only our exact, verified write.
	if current, err := s.read(); err == nil && current == after {
		if s.write(before) == nil {
			if restored, err := s.read(); err == nil && restored == before {
				return errors.New("开机自启校验失败，已还原原设置")
			}
		}
	}
	return errors.New("开机自启校验失败，请检查 Windows 启动应用")
}

func (s *autoStartSettings) repair() byte {
	if s.target(autoStartCommand(s.image)) == "" {
		return autoStartSkipped
	}
	cmd, err := s.read()
	if err != nil {
		return autoStartFailed
	}
	if cmd == "" {
		return autoStartDisabled
	}
	old := s.target(cmd)
	if old == "" {
		return autoStartPreserved
	}
	if allowed, err := s.allowed(); err != nil {
		return autoStartFailed
	} else if !allowed {
		return autoStartDisabled
	}
	if exists, err := s.probe(old); err != nil {
		return autoStartFailed
	} else if exists {
		return autoStartValid
	}
	if strings.EqualFold(old, s.image) || s.replace(cmd, autoStartCommand(s.image)) != nil {
		return autoStartFailed
	}
	return autoStartRepaired
}

func repairAutoStart() byte {
	autoStartMu.Lock()
	defer autoStartMu.Unlock()
	s, err := currentAutoStart()
	if err != nil || windows.GetCurrentProcessToken().IsElevated() {
		return autoStartSkipped
	}
	return s.repair()
}

func (s *autoStartSettings) action(action string) (bool, error) {
	cmd, err := s.read()
	if err != nil {
		return false, errors.New("无法读取开机自启项")
	}
	target := s.target(cmd)
	if cmd != "" && target == "" {
		return false, errors.New("已有同名自定义启动项，已保留原设置")
	}
	switch action {
	case "status":
		if cmd == "" {
			return false, nil
		}
		if ok, err := s.allowed(); err != nil || !ok {
			return false, err
		}
		return s.probe(target)
	case "enable":
		if s.target(autoStartCommand(s.image)) == "" {
			return false, errors.New("请从正式安装位置打开邻桌后设置自启")
		}
		err = s.replace(cmd, autoStartCommand(s.image))
	case "disable":
		if cmd != "" {
			err = s.replace(cmd, "")
		}
	default:
		return false, errors.New("无效的自启操作")
	}
	enabled, statusErr := s.action("status")
	return enabled, errors.Join(err, statusErr)
}

func bindAutoStart(window webview.WebView, launchURL string) error {
	_, capKey, ok := strings.Cut(launchURL, "#desktop=")
	if !ok || capKey == "" {
		return errors.New("无法初始化开机自启设置")
	}
	return window.Bind("linzhuoAutoStart", func(action, capability string) (bool, error) {
		if subtle.ConstantTimeCompare([]byte(capKey), []byte(capability)) != 1 {
			return false, errors.New("请在当前邻桌窗口修改设置")
		}
		autoStartMu.Lock()
		defer autoStartMu.Unlock()
		s, err := currentAutoStart()
		if err != nil {
			return false, err
		}
		return s.action(action)
	})
}
