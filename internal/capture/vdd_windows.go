//go:build windows

package capture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	parsecVDDMirrorURL = "https://yl.zj-ai.cn/linzhuo/runtime/parsec-vdd-0.45.0.0.exe"
	parsecVDDSHA256    = "e23332448fdaf5aa017cb308db5ef6855fac526a7ded05d80c039404126d5362"
	parsecVDDBytes     = 517256

	vddIOCTLAdd     = 0x0022e004
	vddIOCTLRemove  = 0x0022a008
	vddIOCTLUpdate  = 0x0022a00c
	vddIOCTLVersion = 0x0022e010

	vddAdapterName = "Parsec Virtual Display Adapter"
)

// {00b41627-04c4-429e-a26e-0265cf50c8fa}
var vddAdapterGUID = windows.GUID{
	Data1: 0x00b41627,
	Data2: 0x04c4,
	Data3: 0x429e,
	Data4: [8]byte{0xa2, 0x6e, 0x02, 0x65, 0xcf, 0x50, 0xc8, 0xfa},
}

var (
	setupapiDLL                 = windows.NewLazySystemDLL("setupapi.dll")
	setupDiGetClassDevsW        = setupapiDLL.NewProc("SetupDiGetClassDevsW")
	setupDiEnumDeviceInterfaces = setupapiDLL.NewProc("SetupDiEnumDeviceInterfaces")
	setupDiGetInterfaceDetailW  = setupapiDLL.NewProc("SetupDiGetDeviceInterfaceDetailW")
	setupDiDestroyDeviceInfo    = setupapiDLL.NewProc("SetupDiDestroyDeviceInfoList")
	changeDisplaySettingsExW    = captureUser32.NewProc("ChangeDisplaySettingsExW")
	setDisplayConfigFn          = captureUser32.NewProc("SetDisplayConfig")
)

type spDeviceInterfaceData struct {
	cbSize             uint32
	interfaceClassGUID windows.GUID
	flags              uint32
	reserved           uintptr
}

// VDDStatus reports whether the Microsoft WHQL-signed Parsec Virtual Display
// Driver is installed and accessible on this Windows machine.
func VDDStatus() (installed bool, detail string) {
	if runtime.GOARCH == "386" {
		return false, ""
	}
	handle, err := openVDDHandle()
	if err != nil {
		return false, ""
	}
	defer windows.CloseHandle(handle)
	ver, err := vddIOControl(handle, vddIOCTLVersion, nil)
	if err != nil {
		return true, vddAdapterName
	}
	return true, fmt.Sprintf("%s (v0.%d)", vddAdapterName, ver)
}

// DownloadVerifiedVDD uses one pinned CDN object for unattended and manual setup.
// No redirects or alternate origins are allowed, even on a network failure.
func DownloadVerifiedVDD(ctx context.Context, destPath string) error {
	if runtime.GOARCH == "386" {
		return errors.New("Parsec 虚拟显示器驱动仅支持 64 位 Windows，32 位系统不支持虚拟屏")
	}
	return downloadVerifiedVDD(ctx, destPath, http.DefaultTransport)
}

func downloadVerifiedVDD(ctx context.Context, destPath string, transport http.RoundTripper) error {
	dlCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, parsecVDDMirrorURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("无法下载虚拟显示器驱动，请检查网络连接：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("虚拟显示器驱动下载返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != parsecVDDBytes {
		return errors.New("虚拟显示器驱动安装包长度不匹配")
	}
	data, err := readVerifiedVDD(resp.Body)
	if err != nil {
		return err
	}
	if err := dlCtx.Err(); err != nil {
		return err
	}
	// All callers stage in a fresh directory. Never overwrite an existing path.
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(destPath)
		return err
	}
	return nil
}

func readVerifiedVDD(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, parsecVDDBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取虚拟显示器驱动安装包中断：%w", err)
	}
	if len(data) != parsecVDDBytes {
		return nil, errors.New("虚拟显示器驱动安装包大小异常")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != parsecVDDSHA256 {
		return nil, errors.New("虚拟显示器驱动安装包校验和不匹配")
	}
	return data, nil
}

// ConfigureVDDResolutions writes the top 5 standard virtual monitor resolutions
// into HKLM\SOFTWARE\Parsec\vdd\0..4 (requires Administrator or LocalSystem).
func ConfigureVDDResolutions() error {
	for i, mode := range DefaultVirtualDisplayModes {
		subkey := `SOFTWARE\Parsec\vdd\` + strconv.Itoa(i)
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, subkey, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("写入虚拟显示器分辨率注册表失败：%w", err)
		}
		err1 := k.SetDWordValue("width", uint32(mode.Width))
		err2 := k.SetDWordValue("height", uint32(mode.Height))
		err3 := k.SetDWordValue("hz", uint32(mode.Hz))
		_ = k.Close()
		if err := errors.Join(err1, err2, err3); err != nil {
			return fmt.Errorf("配置虚拟显示器模式 %dx%d 失败：%w", mode.Width, mode.Height, err)
		}
	}
	return nil
}

// Keep the verified file open without write/delete sharing until setup exits.
// The interactive flow can cross a UAC prompt after the original download.
func openVerifiedVDD(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return nil, errors.New("无效的虚拟显示器安装包路径")
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if _, err := readVerifiedVDD(file); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// InstallVDDElevated verifies the staged installer again in the elevated process.
func InstallVDDElevated(ctx context.Context, setupExe string) error {
	file, err := openVerifiedVDD(setupExe)
	if err != nil {
		return err
	}
	defer file.Close()
	if needed, err := vddMissing(); err != nil || !needed {
		return err
	}
	cmd := exec.CommandContext(ctx, setupExe, "/S")
	cmd.Dir = filepath.Dir(setupExe)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("虚拟显示器安装程序失败：%w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := ConfigureVDDResolutions(); err != nil {
		log.Printf("[vdd] 写入预设分辨率失败（不影响驱动本身）: %v", err)
	}
	return nil
}

// A disabled or inaccessible adapter must not be mistaken for an absent
// driver. Include non-present interfaces and fail closed on query errors.
func vddMissing() (bool, error) {
	if ok, _ := VDDStatus(); ok {
		return false, nil
	}
	set, err := windows.SetupDiGetClassDevsEx(&vddAdapterGUID, "", 0, windows.DIGCF_DEVICEINTERFACE, 0, "")
	if err != nil {
		return false, err
	}
	defer set.Close()
	_, err = set.EnumDeviceInfo(0)
	if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, errors.New("已注册虚拟显示驱动但设备不可用，保留现有驱动")
}

// InstallMissingVDDElevated runs under the installer's existing elevation.
// Stage in the service's protected directory, never in a caller-supplied file.
func InstallMissingVDDElevated(ctx context.Context, serviceDir string) error {
	return installMissingVDDElevated(ctx, serviceDir, InstallVDDElevated)
}

// ErrVDDBootInstallAttempted means the unattended installer already ran this boot.
var ErrVDDBootInstallAttempted = errors.New("本次开机已尝试安装虚拟显示驱动，可在设置中手动重试")

// InstallMissingVDDAtBoot shares the installer lock, but limits unattended
// executions using the service's protected boot record. Failed downloads do
// not claim an execution and the interactive installer remains retryable.
func InstallMissingVDDAtBoot(ctx context.Context, serviceDir string, claim func(string) (bool, error)) error {
	if claim == nil {
		return errors.New("缺少开机安装记录检查")
	}
	return installMissingVDDElevated(ctx, serviceDir, bootVDDInstaller(claim, InstallVDDElevated))
}

func bootVDDInstaller(claim func(string) (bool, error), install func(context.Context, string) error) func(context.Context, string) error {
	return func(ctx context.Context, exe string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := claim("install-vdd")
		if err != nil {
			return err
		}
		if !ok {
			return ErrVDDBootInstallAttempted
		}
		return install(ctx, exe)
	}
}

func installMissingVDDElevated(ctx context.Context, serviceDir string, install func(context.Context, string) error) error {
	if runtime.GOARCH != "amd64" {
		return errors.New("虚拟显示器驱动仅支持 Windows x64")
	}
	lock, err := acquireVDDInstallLock(ctx, serviceDir)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	return provisionVDD(ctx, serviceDir, vddMissing, DownloadVerifiedVDD, install, VDDStatus)
}

// The elevated installer and the LocalSystem service share this protected
// directory. Windows releases the exclusive handle even if the owner exits.
func acquireVDDInstallLock(ctx context.Context, serviceDir string) (windows.Handle, error) {
	if !filepath.IsAbs(serviceDir) {
		return 0, errors.New("无效的无人值守服务目录")
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(serviceDir, ".vdd-install.lock"))
	if err != nil {
		return 0, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
			0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return h, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func provisionVDD(ctx context.Context, serviceDir string, missing func() (bool, error),
	download, install func(context.Context, string) error, status func() (bool, string)) error {
	if needed, err := missing(); err != nil || !needed {
		return err
	}
	dir, err := os.MkdirTemp(serviceDir, ".vdd-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	exe := filepath.Join(dir, "parsec-vdd-setup.exe")
	if err := download(ctx, exe); err != nil {
		return err
	}
	// A concurrent setup may have finished while the download was running.
	if needed, err := missing(); err != nil || !needed {
		return err
	}
	if err := install(ctx, exe); err != nil {
		return err
	}
	return waitForVDD(ctx, status)
}

// InstallVDD downloads the official WHQL-signed Parsec Virtual Display Driver,
// runs it silently with UAC elevation, seeds 1080p/2K/4K/16:10 resolutions,
// and waits for Windows to bring the virtual display adapter online.
func InstallVDD(ctx context.Context) error {
	if needed, err := vddMissing(); err != nil || !needed {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法定位本机缓存目录：%w", err)
	}
	baseDir := filepath.Join(cache, "Linzhuo")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return fmt.Errorf("无法准备临时目录：%w", err)
	}
	workDir, err := os.MkdirTemp(baseDir, "vdd-*")
	if err != nil {
		return fmt.Errorf("无法创建驱动临时目录：%w", err)
	}
	defer os.RemoveAll(workDir)

	setupExe := filepath.Join(workDir, "parsec-vdd-setup.exe")
	log.Printf("[vdd-install] 正在下载微软 WHQL 签名虚拟显示器驱动...")
	if err := DownloadVerifiedVDD(ctx, setupExe); err != nil {
		return err
	}
	file, err := openVerifiedVDD(setupExe)
	if err != nil {
		return err
	}
	defer file.Close()
	if needed, err := vddMissing(); err != nil || !needed {
		return err
	}
	log.Printf("[vdd-install] 正在以管理员权限静默安装虚拟显示器驱动...")
	if err := runElevatedSetup(ctx, setupExe, "/S", workDir); err != nil {
		return err
	}
	// Best-effort seed registry resolutions if already elevated.
	_ = ConfigureVDDResolutions()
	return waitForVDD(ctx, VDDStatus)
}

func waitForVDD(ctx context.Context, status func() (bool, string)) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok, detail := status(); ok {
			log.Printf("[vdd-install] 虚拟显示器驱动安装成功: %s", detail)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return errors.New("虚拟显示器驱动安装程序已执行完成；若尚未识别，重启一次电脑即可生效")
}

// NeedsVirtualDisplay reports whether the current Windows session appears to
// lack any usable physical or virtual DXGI display output.
func NeedsVirtualDisplay() bool {
	if adapters := EnumerateDXGIAdapters(); len(adapters) > 0 {
		for _, a := range adapters {
			if a.Software {
				continue
			}
			for _, o := range a.Outputs {
				if !o.Attached || o.Software || o.Width < 640 || o.Height < 480 {
					continue
				}
				desc := strings.ToLower(deviceStringForName(o.DeviceName))
				if strings.Contains(desc, "microsoft remote display") || strings.Contains(desc, "rdpdd") ||
					strings.Contains(desc, "microsoft basic display") || strings.Contains(desc, "microsoft basic render") {
					continue
				}
				// On headless Windows 11 hosts, unplugging the last Parsec VDD
				// leaves a cached phantom DXGI output with zero enumerable
				// display modes and zero DWM VSync frames. Treat it as headless
				// immediately so we plug in a live virtual monitor in <1s.
				if strings.Contains(desc, "parsec") && !deviceHasDisplayModes(o.DeviceName) {
					continue
				}
				return false
			}
		}
		return true
	}

	need := false
	withActiveInputDesktop(func() {
		const (
			smCMonitors         = 80
			displayDeviceActive = 0x00000001
			enumCurrentSettings = 0xffffffff
		)
		monitors, _, _ := captureMonitorCount.Call(smCMonitors)
		if monitors == 0 {
			need = true
			return
		}
		activeReal := 0
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if dev.stateFlags&displayDeviceActive == 0 {
				continue
			}
			desc := strings.ToLower(strings.TrimSpace(windows.UTF16ToString(dev.deviceString[:])))
			if desc == "" || strings.Contains(desc, "microsoft remote display") || strings.Contains(desc, "rdpdd") ||
				strings.Contains(desc, "microsoft basic display") || strings.Contains(desc, "microsoft basic render") {
				continue
			}
			var mode displayMode
			mode.size = uint16(unsafe.Sizeof(mode))
			if okMode, _, _ := captureDisplayMode.Call(uintptr(unsafe.Pointer(&dev.deviceName[0])), enumCurrentSettings, uintptr(unsafe.Pointer(&mode))); okMode != 0 {
				if mode.width >= 640 && mode.height >= 480 {
					activeReal++
				}
			}
		}
		need = activeReal == 0
	})
	return need
}

func deviceStringForName(deviceName string) string {
	if deviceName == "" {
		return ""
	}
	var desc string
	withActiveInputDesktop(func() {
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if strings.EqualFold(windows.UTF16ToString(dev.deviceName[:]), deviceName) {
				desc = strings.TrimSpace(windows.UTF16ToString(dev.deviceString[:]))
				return
			}
		}
	})
	return desc
}

// HasOnlyParsecVirtualDisplay reports whether the current Windows session has
// at least one active hardware DXGI output and every active output belongs to
// the Parsec Virtual Display Adapter (i.e. a headless host with a lingering or
// pre-existing Parsec virtual monitor and zero physical monitors).
func HasOnlyParsecVirtualDisplay() bool {
	adapters := EnumerateDXGIAdapters()
	if len(adapters) == 0 {
		return false
	}
	totalReal := 0
	parsecCount := 0
	for _, a := range adapters {
		if a.Software {
			continue
		}
		for _, o := range a.Outputs {
			if !o.Attached || o.Software || o.Width < 640 || o.Height < 480 {
				continue
			}
			desc := strings.ToLower(deviceStringForName(o.DeviceName))
			if strings.Contains(desc, "microsoft remote display") || strings.Contains(desc, "rdpdd") ||
				strings.Contains(desc, "microsoft basic display") || strings.Contains(desc, "microsoft basic render") {
				continue
			}
			totalReal++
			if strings.Contains(desc, "parsec") {
				parsecCount++
			}
		}
	}
	return totalReal > 0 && parsecCount == totalReal
}

// VirtualDisplayLease represents an active on-demand virtual monitor attached
// or kept alive for a headless remote session. Always call Close when the
// session ends.
type VirtualDisplayLease struct {
	handle        windows.Handle
	topologyError uint32
	index         int
	keepAliveOnly bool
	Width         int
	Height        int
	Hz            int
	stopCh        chan struct{}
	doneCh        chan struct{}
	closeMu       sync.Once
}

// Release is an alias for Close so callers can release a virtual display lease uniformly.
func (l *VirtualDisplayLease) Release() {
	l.Close()
}

// Close detaches the virtual monitor (when created by this lease) and stops
// its keepalive heartbeat.
func (l *VirtualDisplayLease) Close() {
	if l == nil {
		return
	}
	l.closeMu.Do(func() {
		close(l.stopCh)
		<-l.doneCh
		if l.keepAliveOnly {
			_ = windows.CloseHandle(l.handle)
			log.Printf("[vdd] 已停止虚拟显示器保活心跳")
			return
		}
		idxBytes := encodeVDDRemoveIndex(l.index)
		_, remErr := vddIOControl(l.handle, vddIOCTLRemove, idxBytes[:])
		_, updErr := vddIOControl(l.handle, vddIOCTLUpdate, nil)
		// Give UMDF IddCx a short beat to process the monitor departure while
		// the handle is still open, then send one final update tick.
		time.Sleep(150 * time.Millisecond)
		_, _ = vddIOControl(l.handle, vddIOCTLUpdate, nil)
		_ = windows.CloseHandle(l.handle)
		time.Sleep(150 * time.Millisecond)
		remaining := findActiveVDDDeviceName()
		log.Printf("[vdd] 已卸载临时虚拟显示器 (index=%d, remErr=%v, updErr=%v, remaining=%q)", l.index, remErr, updErr, remaining)
	})
}

// EnsureVirtualDisplay prepares a healthy Parsec virtual display for headless
// hosts. When no display exists it plugs one in via AttachVirtualDisplay. When
// only a pre-existing Parsec virtual monitor exists (e.g. lingering without an
// active VDD_IOCTL_UPDATE heartbeat), it starts the heartbeat, re-attaches a
// fresh monitor if the driver watchdog flushes the stale one, and applies the
// best matching resolution so DWM resumes presenting frames immediately.
func EnsureVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	if NeedsVirtualDisplay() {
		return AttachVirtualDisplay(ctx, target)
	}
	if !HasOnlyParsecVirtualDisplay() {
		return nil, nil
	}
	handle, err := openVDDHandle()
	if err != nil {
		return nil, err
	}
	// Send an immediate update tick and check whether the driver's watchdog
	// flushes a timed-out stale virtual monitor.
	_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)
	select {
	case <-ctx.Done():
		_ = windows.CloseHandle(handle)
		return nil, ctx.Err()
	case <-time.After(250 * time.Millisecond):
	}
	devName := findActiveVDDDeviceName()
	if devName == "" || NeedsVirtualDisplay() {
		_ = windows.CloseHandle(handle)
		log.Printf("[vdd] 检测到残留虚拟显示器已释放，正在重新挂载全新虚拟显示器...")
		return AttachVirtualDisplay(ctx, target)
	}

	lease := &VirtualDisplayLease{
		handle:        handle,
		index:         -1,
		keepAliveOnly: true,
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
	go func() {
		defer close(lease.doneCh)
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-lease.stopCh:
				return
			case <-ticker.C:
				_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)
			}
		}
	}()

	if target.Width >= 640 && target.Height >= 480 {
		if applied, err := applyBestDisplayMode(devName, target); err == nil {
			lease.Width, lease.Height, lease.Hz = applied.Width, applied.Height, applied.Hz
			log.Printf("[vdd] 已接管现有虚拟显示器 %s 保活心跳并刷新模式 %dx%d@%dHz（dxgi=%s）",
				devName, applied.Width, applied.Height, applied.Hz, formatDXGISummary(EnumerateDXGIAdapters()))
		} else {
			log.Printf("[vdd] 已接管现有虚拟显示器 %s 保活心跳（保留当前模式，dxgi=%s）: %v",
				devName, formatDXGISummary(EnumerateDXGIAdapters()), err)
		}
	} else {
		log.Printf("[vdd] 已接管现有虚拟显示器 %s 保活心跳（dxgi=%s）", devName, formatDXGISummary(EnumerateDXGIAdapters()))
	}
	return lease, nil
}

// ResetAndAttachVirtualDisplay removes any stale/frozen Parsec virtual monitor
// slots on a headless host (never called when a physical display exists) and
// plugs in a fresh virtual monitor with an active keepalive heartbeat.
func ResetAndAttachVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	if !NeedsVirtualDisplay() && !HasOnlyParsecVirtualDisplay() {
		return nil, errors.New("当前存在物理显示器，不重置虚拟显示器")
	}
	if findLiveVDDDeviceName() != "" {
		if handle, err := openVDDHandle(); err == nil {
			idxBytes := encodeVDDRemoveIndex(0)
			_, _ = vddIOControl(handle, vddIOCTLRemove, idxBytes[:])
			_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)
			time.Sleep(150 * time.Millisecond)
			_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)
			_ = windows.CloseHandle(handle)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
			log.Printf("[vdd] 已清理冻结的虚拟显示器槽位 0，准备重新挂载（dxgi=%s）", formatDXGISummary(EnumerateDXGIAdapters()))
		}
	}
	return AttachVirtualDisplay(ctx, target)
}

// AttachVirtualDisplay plugs in a Parsec Virtual Display monitor, keeps it
// alive via the required <100ms IOCTL heartbeat, waits for Windows DWM to
// enumerate the new output, and automatically applies the best matching mode
// for target (e.g. matching the controller's monitor resolution).
func AttachVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	handle, err := openVDDHandle()
	if err != nil {
		return nil, err
	}
	idxRaw, err := vddIOControl(handle, vddIOCTLAdd, nil)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("挂载虚拟显示器失败：%w", err)
	}
	_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)

	lease := &VirtualDisplayLease{
		handle: handle,
		index:  int(idxRaw),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go func() {
		defer close(lease.doneCh)
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-lease.stopCh:
				return
			case <-ticker.C:
				_, _ = vddIOControl(handle, vddIOCTLUpdate, nil)
			}
		}
	}()

	// Wait up to 3.5s for Windows to register the newly plugged Parsec virtual output
	// with real enumerable display modes (ignoring Windows 11 phantom cached entries).
	var devName string
	topologyNudged := false
	startWait := time.Now()
	deadline := startWait.Add(3500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if name := findLiveVDDDeviceName(); name != "" {
			devName = name
			break
		}
		if !topologyNudged && time.Since(startWait) >= 900*time.Millisecond {
			topologyNudged = true
			if _, hasDXGI := resolveDXGITarget("0"); !hasDXGI {
				lease.topologyError = activateVirtualDisplayTopology()
			}
		}
		select {
		case <-ctx.Done():
			lease.Close()
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}

	// The driver accepted ADD. Keep this lease alive even when Windows
	// has not exposed a DXGI output. GDI can still read the console.
	if devName == "" {
		log.Printf("[vdd] 未枚举出虚拟显示模式，保留本次挂载并允许 GDI 采集 (index=%d)", lease.index)
		logDisplayDevices()
	}
	if devName != "" && target.Width >= 640 && target.Height >= 480 {
		if applied, err := applyBestDisplayMode(devName, target); err == nil {
			lease.Width, lease.Height, lease.Hz = applied.Width, applied.Height, applied.Hz
			log.Printf("[vdd] 已挂载虚拟显示器 %s (index=%d)，自动匹配最佳分辨率 %dx%d@%dHz（目标 %dx%d@%dHz，dxgi=%s）",
				devName, lease.index, applied.Width, applied.Height, applied.Hz, target.Width, target.Height, target.Hz,
				formatDXGISummary(EnumerateDXGIAdapters()))
		} else {
			log.Printf("[vdd] 已挂载虚拟显示器 %s (index=%d)，切换分辨率 %dx%d 失败（保留默认，dxgi=%s）: %v",
				devName, lease.index, target.Width, target.Height, formatDXGISummary(EnumerateDXGIAdapters()), err)
		}
	} else {
		log.Printf("[vdd] 已挂载虚拟显示器 (index=%d, device=%q, dxgi=%s)",
			lease.index, devName, formatDXGISummary(EnumerateDXGIAdapters()))
	}
	// Give DWM a short beat to finalize the new desktop swapchain before ddagrab opens it.
	select {
	case <-ctx.Done():
		lease.Close()
		return nil, ctx.Err()
	case <-time.After(350 * time.Millisecond):
	}
	return lease, nil
}

func activateVirtualDisplayTopology() uint32 {
	if setDisplayConfigFn.Find() != nil {
		return 0
	}
	var failure uint32
	const (
		sdcTopologyInternal = 0x00000001
		sdcTopologyExtend   = 0x00000004
		sdcTopologyExternal = 0x00000008
		sdcApply            = 0x00000080
	)
	withActiveInputDesktop(func() {
		for _, flag := range []uintptr{
			sdcTopologyExtend | sdcApply,
			sdcTopologyExternal | sdcApply,
			sdcTopologyInternal | sdcApply,
		} {
			ret, _, _ := setDisplayConfigFn.Call(0, 0, 0, 0, flag)
			failure = uint32(ret)
			if ret == 0 {
				log.Printf("[vdd] 已触发 Windows CCD 显示拓扑激活 (flags=0x%x)", flag)
				return
			}
			log.Printf("[vdd] Windows CCD 未激活 (flags=0x%x, status=%d)", flag, int32(ret))
		}
	})
	return failure
}

func logDisplayDevices() {
	withActiveInputDesktop(func() {
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			var dev displayDeviceW
			dev.cb = uint32(unsafe.Sizeof(dev))
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			name := windows.UTF16ToString(dev.deviceName[:])
			desc := windows.UTF16ToString(dev.deviceString[:])
			if dev.stateFlags&1 == 0 && !strings.Contains(strings.ToLower(desc), "parsec") {
				continue
			}
			var mode displayMode
			mode.size = uint16(unsafe.Sizeof(mode))
			ok, _, _ = captureDisplayMode.Call(uintptr(unsafe.Pointer(&dev.deviceName[0])), 0, uintptr(unsafe.Pointer(&mode)))
			log.Printf("[vdd] display=%s adapter=%s flags=0x%x firstMode=%dx%d ok=%d", name, desc, dev.stateFlags, mode.width, mode.height, ok)
		}
	})
}

func findActiveVDDDeviceName() string {
	var found string
	withActiveInputDesktop(func() {
		const displayDeviceActive = 0x00000001
		var dev displayDeviceW
		for i := uintptr(0); i < maxDisplayDeviceEnum; i++ {
			dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
			ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
			if ok == 0 {
				break
			}
			if dev.stateFlags&displayDeviceActive == 0 {
				continue
			}
			desc := strings.ToLower(windows.UTF16ToString(dev.deviceString[:]))
			if strings.Contains(desc, "parsec") {
				found = windows.UTF16ToString(dev.deviceName[:])
				return
			}
		}
	})
	return found
}

func findLiveVDDDeviceName() string {
	name := findActiveVDDDeviceName()
	if name == "" || !deviceHasDisplayModes(name) {
		return ""
	}
	return name
}

// deviceHasDisplayModes reports whether Windows currently exposes at least one
// usable 32-bit resolution mode on deviceName. Unplugged Windows 11 phantom
// Parsec outputs remain visible in DXGI/EnumDisplayDevicesW but expose 0 modes.
func deviceHasDisplayModes(deviceName string) bool {
	if deviceName == "" {
		return false
	}
	has := false
	withActiveInputDesktop(func() {
		devPtr, err := windows.UTF16PtrFromString(deviceName)
		if err != nil {
			return
		}
		for i := uintptr(0); i < 32; i++ {
			var mode displayMode
			mode.size = uint16(unsafe.Sizeof(mode))
			ok, _, _ := captureDisplayMode.Call(uintptr(unsafe.Pointer(devPtr)), i, uintptr(unsafe.Pointer(&mode)))
			if ok == 0 {
				break
			}
			if mode.bitsPerPixel == 32 && mode.width >= 640 && mode.height >= 480 {
				has = true
				return
			}
		}
	})
	return has
}

func applyBestDisplayMode(deviceName string, target DisplayModeSpec) (DisplayModeSpec, error) {
	var result DisplayModeSpec
	var resultErr error
	withActiveInputDesktop(func() {
		devPtr, err := windows.UTF16PtrFromString(deviceName)
		if err != nil {
			resultErr = err
			return
		}
		var supported []DisplayModeSpec
		for i := uintptr(0); i < 512; i++ {
			var mode displayMode
			mode.size = uint16(unsafe.Sizeof(mode))
			ok, _, _ := captureDisplayMode.Call(uintptr(unsafe.Pointer(devPtr)), i, uintptr(unsafe.Pointer(&mode)))
			if ok == 0 {
				break
			}
			if mode.bitsPerPixel != 32 {
				continue
			}
			hz := int(mode.remainingFields[1]) // dmDisplayFrequency
			supported = append(supported, DisplayModeSpec{
				Width:  int(mode.width),
				Height: int(mode.height),
				Hz:     hz,
			})
		}
		chosen, ok := ChooseBestDisplayMode(supported, target)
		if !ok {
			resultErr = errors.New("未枚举到可用的虚拟显示器分辨率")
			return
		}

		const (
			dmBitsPerPel       = 0x00040000
			dmPelsWidth        = 0x00080000
			dmPelsHeight       = 0x00100000
			dmDisplayFrequency = 0x00400000
			cdsUpdateRegistry  = 0x00000001
			dispChangeSuccess  = 0
		)
		var dm displayMode
		dm.size = uint16(unsafe.Sizeof(dm))
		dm.fields = dmBitsPerPel | dmPelsWidth | dmPelsHeight | dmDisplayFrequency
		dm.bitsPerPixel = 32
		dm.width = uint32(chosen.Width)
		dm.height = uint32(chosen.Height)
		dm.remainingFields[1] = uint32(chosen.Hz)

		ret, _, _ := changeDisplaySettingsExW.Call(
			uintptr(unsafe.Pointer(devPtr)),
			uintptr(unsafe.Pointer(&dm)),
			0,
			cdsUpdateRegistry,
			0,
		)
		if int32(ret) != dispChangeSuccess {
			// Retry without forcing refresh rate if the driver rejects an explicit Hz.
			dm.fields = dmBitsPerPel | dmPelsWidth | dmPelsHeight
			dm.remainingFields[1] = 0
			ret, _, _ = changeDisplaySettingsExW.Call(
				uintptr(unsafe.Pointer(devPtr)),
				uintptr(unsafe.Pointer(&dm)),
				0,
				cdsUpdateRegistry,
				0,
			)
		}
		if int32(ret) != dispChangeSuccess {
			resultErr = fmt.Errorf("ChangeDisplaySettingsExW 返回错误码 %d", int32(ret))
			return
		}
		result = chosen
	})
	return result, resultErr
}

func openVDDHandle() (windows.Handle, error) {
	const (
		digcfPresent         = 0x00000002
		digcfDeviceInterface = 0x00000010
		fileFlagNoBuffering  = 0x20000000
		fileFlagOverlapped   = 0x40000000
		fileFlagWriteThrough = 0x80000000
	)
	if err := setupDiGetClassDevsW.Find(); err != nil {
		return 0, err
	}
	devInfo, _, callErr := setupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&vddAdapterGUID)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if devInfo == 0 || devInfo == ^uintptr(0) {
		return 0, fmt.Errorf("未找到虚拟显示器设备接口：%w", callErr)
	}
	defer setupDiDestroyDeviceInfo.Call(devInfo)

	var detailCbSize uint32 = 6
	if unsafe.Sizeof(uintptr(0)) == 8 {
		detailCbSize = 8
	}

	for idx := uintptr(0); idx < 16; idx++ {
		var iface spDeviceInterfaceData
		iface.cbSize = uint32(unsafe.Sizeof(iface))
		ok, _, _ := setupDiEnumDeviceInterfaces.Call(
			devInfo,
			0,
			uintptr(unsafe.Pointer(&vddAdapterGUID)),
			idx,
			uintptr(unsafe.Pointer(&iface)),
		)
		if ok == 0 {
			break
		}
		var required uint32
		_, _, _ = setupDiGetInterfaceDetailW.Call(
			devInfo,
			uintptr(unsafe.Pointer(&iface)),
			0,
			0,
			uintptr(unsafe.Pointer(&required)),
			0,
		)
		if required < detailCbSize+2 || required > 65536 {
			continue
		}
		buf := make([]byte, required)
		*(*uint32)(unsafe.Pointer(&buf[0])) = detailCbSize
		okDetail, _, _ := setupDiGetInterfaceDetailW.Call(
			devInfo,
			uintptr(unsafe.Pointer(&iface)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(required),
			uintptr(unsafe.Pointer(&required)),
			0,
		)
		if okDetail == 0 {
			continue
		}
		pathPtr := (*uint16)(unsafe.Pointer(&buf[4]))
		handle, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL|fileFlagNoBuffering|fileFlagOverlapped|fileFlagWriteThrough,
			0,
		)
		if err == nil && handle != 0 && handle != windows.InvalidHandle {
			return handle, nil
		}
	}
	return 0, errors.New("未检测到已安装的 Parsec 虚拟显示器驱动")
}

func vddIOControl(handle windows.Handle, code uint32, payload []byte) (uint32, error) {
	if handle == 0 || handle == windows.InvalidHandle {
		return 0, errors.New("虚拟显示器句柄无效")
	}
	var inBuf [32]byte
	if len(payload) > 0 {
		copy(inBuf[:], payload)
	}
	var outBuf uint32
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	ov := windows.Overlapped{HEvent: ev}
	var bytesReturned uint32
	err = windows.DeviceIoControl(
		handle,
		code,
		&inBuf[0],
		uint32(len(inBuf)),
		(*byte)(unsafe.Pointer(&outBuf)),
		4,
		&bytesReturned,
		&ov,
	)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}
	waitRes, err := windows.WaitForSingleObject(ev, 5000)
	if err != nil {
		return 0, err
	}
	if waitRes != uint32(windows.WAIT_OBJECT_0) {
		_ = windows.CancelIoEx(handle, &ov)
		return 0, errors.New("虚拟显示器驱动响应超时")
	}
	if err := windows.GetOverlappedResult(handle, &ov, &bytesReturned, false); err != nil {
		return 0, err
	}
	return outBuf, nil
}
