//go:build darwin

package update

import (
	"archive/zip"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed mac_apply.sh
var macApplyScript string

var ErrMacAppReadOnly = errors.New("邻桌正在临时位置或只读磁盘运行，请先将 Linzhuo.app 复制到「应用程序」并从那里打开")

const (
	stagePrefix       = ".linzhuo-update-"
	defaultArchiveZip = "Linzhuo-macos.zip"
	manifestName      = "manifest.json"
)

// Stage is a signed and hash-verified macOS .app ZIP archive stored in ~/Library/Caches/Linzhuo/Updates.
type Stage struct {
	dir         string
	archiveName string
	client      *Client
}

func updatesRoot() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("无法定位本机更新缓存目录：%w", err)
	}
	root := filepath.Join(cache, "Linzhuo", "Updates")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("无法创建更新缓存目录：%w", err)
	}
	return root, nil
}

func safeArchiveName(release *Release) string {
	name := strings.TrimSpace(release.AssetName())
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:*?"<>|`) || !strings.HasSuffix(strings.ToLower(name), ".zip") {
		return defaultArchiveZip
	}
	return name
}

// Stage downloads, verifies, and stores the signed macOS app archive on disk.
func (c *Client) Stage(ctx context.Context, release *Release, progress func(DownloadProgress)) (*Stage, error) {
	root, err := updatesRoot()
	if err != nil {
		return nil, err
	}
	if release == nil {
		return nil, errors.New("没有可下载的签名更新")
	}
	directory, err := os.MkdirTemp(root, stagePrefix)
	if err != nil {
		return nil, fmt.Errorf("无法创建更新暂存目录：%w", err)
	}
	stage := &Stage{
		dir:         directory,
		archiveName: safeArchiveName(release),
		client:      c,
	}
	if err := c.fillStage(ctx, stage, release, progress); err != nil {
		_ = stage.Close()
		return nil, err
	}
	return stage, nil
}

func (c *Client) fillStage(ctx context.Context, stage *Stage, release *Release, progress func(DownloadProgress)) error {
	file, err := os.OpenFile(stage.Path(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := writeSynced(file, func(w io.Writer) error { return c.download(ctx, release, w, progress) }); err != nil {
		return err
	}
	if err := checkMacAppZip(stage.Path()); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stage.dir, manifestName), release.envelope, 0o600)
}

// Path returns the full path to the staged macOS update zip archive.
func (s *Stage) Path() string {
	return filepath.Join(s.dir, s.archiveName)
}

// Start re-verifies the staged macOS archive, extracts Linzhuo.app, and spawns a
// detached updater script that swaps the running .app bundle and relaunches it.
func (s *Stage) Start() error {
	return s.StartAfter(nil)
}

// StartAfter runs prepare only after the signed app passes preflight. The old
// desktop may need to wait for a local decision before the helper's short
// process-exit timeout is allowed to begin.
func (s *Stage) StartAfter(prepare func() error) error {
	release, err := s.verify()
	if err != nil {
		return err
	}
	client := s.client
	if client == nil {
		client, err = NewClient()
		if err != nil {
			return err
		}
	}
	if !release.version.newerThan(client.current) {
		return errors.New("无法安装相同或更早版本的邻桌")
	}
	f, err := os.Open(s.Path())
	if err != nil {
		return err
	}
	verifyErr := release.copyAndVerify(io.Discard, f, nil)
	_ = f.Close()
	if verifyErr != nil {
		return verifyErr
	}

	appBundle, err := currentAppBundlePath()
	if err != nil {
		return err
	}
	if err := preflightMacBundle(appBundle); err != nil {
		return err
	}
	extractDir := filepath.Join(s.dir, "extracted")
	_ = os.RemoveAll(extractDir)
	if err := os.MkdirAll(extractDir, 0o700); err != nil {
		return err
	}
	if out, err := exec.Command("/usr/bin/ditto", "-xk", s.Path(), extractDir).CombinedOutput(); err != nil {
		return fmt.Errorf("解压新版应用失败：%v (%s)", err, strings.TrimSpace(string(out)))
	}
	newApp := filepath.Join(extractDir, "Linzhuo.app")
	if info, err := os.Stat(filepath.Join(newApp, "Contents", "MacOS", "Linzhuo")); err != nil || info.IsDir() {
		return errors.New("更新包内未找到有效的 Linzhuo.app")
	}

	// Keep the helper independent of the GUI process. An OS authorization
	// prompt (if required) still belongs to the active local user.
	if err := verifyExtractedApp(newApp, release.Version()); err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return err
		}
	}
	receipt := filepath.Join(s.dir, "apply-state")
	if err := os.WriteFile(receipt, []byte(release.Version()+" pending\n"), 0o600); err != nil {
		return fmt.Errorf("无法保存安装进度：%w", err)
	}
	cmd := exec.Command("/bin/sh", "-c", macApplyScript, "linzhuo-update",
		fmt.Sprint(os.Getpid()), appBundle, newApp, receipt, release.Version())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(receipt)
		return fmt.Errorf("无法启动自动更新脚本：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

// Reveal highlights the downloaded update archive in Finder.
func (s *Stage) Reveal() error {
	if err := regularFile(s.Path()); err != nil {
		return errors.New("未找到已下载的安装包，请重新下载")
	}
	return exec.Command("/usr/bin/open", "-R", s.Path()).Start()
}

// Close removes the staged archive and directory.
func (s *Stage) Close() error {
	if s.dir == "" {
		return nil
	}
	return os.RemoveAll(s.dir)
}

// CleanupOldStages removes leftover staged updates from previous runs.
func CleanupOldStages() {
	root, err := updatesRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), stagePrefix) {
			dir := filepath.Join(root, entry.Name())
			if reportMacInstall(dir) {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

func preflightMacBundle(app string) error {
	if strings.Contains(filepath.Clean(app), "/AppTranslocation/") {
		return ErrMacAppReadOnly
	}
	for _, path := range []string{app, filepath.Dir(app)} {
		var info unix.Statfs_t
		if err := unix.Statfs(path, &info); err != nil {
			return fmt.Errorf("无法检查应用安装位置：%w", err)
		}
		if info.Flags&unix.MNT_RDONLY != 0 {
			return ErrMacAppReadOnly
		}
	}
	return nil
}

func verifyExtractedApp(app, version string) error {
	plist := filepath.Join(app, "Contents", "Info.plist")
	for key, expected := range map[string]string{
		"CFBundleIdentifier":         "cn.zj-ai.linzhuo",
		"CFBundleShortVersionString": version,
	} {
		value, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist).Output()
		if err != nil || strings.TrimSpace(string(value)) != expected {
			return errors.New("安装包的应用标识或版本与更新清单不符")
		}
	}
	if err := exec.Command("/usr/bin/codesign", "--verify", "--strict", app).Run(); err != nil {
		return errors.New("新版应用未通过 macOS 代码签名校验")
	}
	return nil
}

// Return false when an owner reopened the old app while the helper is still
// working. Do not delete its files underneath it, e.g. during authorization.
func reportMacInstall(dir string) bool {
	path := filepath.Join(dir, "apply-state")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 96 {
		return true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	target, phase, ok := strings.Cut(strings.TrimSpace(string(raw)), " ")
	v, err := parseVersion(target)
	if !ok || err != nil || target != v.String() {
		return true
	}
	switch phase {
	case "pending", "replacing", "authorizing":
		if target != BuildVersion && time.Since(info.ModTime()) < 15*time.Minute {
			return false
		}
	case "exit-timeout", "replace-failed", "authorization-failed", "opening", "open-failed":
	default:
		return true
	}
	if target == BuildVersion {
		phase = "confirmed"
	} else if phase == "opening" {
		phase = "version-mismatch"
	}
	log.Printf("[update] macOS install v%s result=%s", target, phase)
	return true
}

func currentAppBundlePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位当前应用路径：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// Expected: /Applications/Linzhuo.app/Contents/MacOS/Linzhuo
	cur := filepath.Dir(exe)
	for i := 0; i < 4; i++ {
		if strings.HasSuffix(cur, ".app") {
			return cur, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", errors.New("请先将 Linzhuo.app 拖入「应用程序」文件夹后再使用应用内自动更新")
}

func (s *Stage) verify() (*Release, error) {
	resolved, err := filepath.EvalSymlinks(s.dir)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(s.dir) {
		return nil, errors.New("更新暂存目录不可访问")
	}
	if err := regularFile(s.Path()); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(s.dir, manifestName)
	if err := regularFile(manifestPath); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	client := s.client
	if client == nil {
		client, err = NewClient()
		if err != nil {
			return nil, err
		}
	}
	return client.verify(data)
}

func regularFile(filename string) error {
	info, err := os.Lstat(filename)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("更新路径不是普通文件")
	}
	return nil
}

func checkMacAppZip(filename string) error {
	zr, err := zip.OpenReader(filename)
	if err != nil {
		return fmt.Errorf("签名更新不是有效的 macOS 压缩包：%w", err)
	}
	defer zr.Close()
	for _, entry := range zr.File {
		if entry.Name != "Linzhuo.app/Contents/MacOS/Linzhuo" {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		var header [4]byte
		_, readErr := io.ReadFull(rc, header[:])
		_ = rc.Close()
		if readErr != nil {
			return errors.New("更新包中的 macOS 可执行文件损坏")
		}
		magicBE := binary.BigEndian.Uint32(header[:])
		magicLE := binary.LittleEndian.Uint32(header[:])
		// Accept 64-bit Mach-O (MH_MAGIC_64 / MH_CIGAM_64) or Universal Fat binary (FAT_MAGIC / FAT_CIGAM).
		valid := magicLE == 0xfeedfacf || magicBE == 0xfeedfacf || magicBE == 0xcafebabe || magicLE == 0xcafebabe
		if !valid {
			return errors.New("签名更新不是有效的 macOS 可执行程序")
		}
		return nil
	}
	return errors.New("签名更新压缩包缺少 Linzhuo.app 主程序")
}

func writeSynced(file *os.File, write func(io.Writer) error) error {
	if err := write(file); err != nil {
		_ = file.Close()
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
