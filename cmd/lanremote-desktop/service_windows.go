//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/mcp"
	"lanremote/internal/netrelay"
	"lanremote/internal/update"
)

const (
	linzhuoServiceName        = "LinzhuoService"
	linzhuoServiceDisplayName = "邻桌 Linzhuo 无人值守远控服务"
	linzhuoServiceDescription = "在无显示器、锁屏或开机未登录状态下提供邻桌局域网远控、锁屏/UAC 控制与按需虚拟显示器管理。"
	serviceAgentStopEventName = `Global\Linzhuo-ServiceAgent-Stop`
)

var (
	svcKernel32        = windows.NewLazySystemDLL("kernel32.dll")
	svcConsoleSession  = svcKernel32.NewProc("WTSGetActiveConsoleSessionId")
	svcShell32         = windows.NewLazySystemDLL("shell32.dll")
	svcShellExecuteExW = svcShell32.NewProc("ShellExecuteExW")
)

type svcShellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       windows.Handle
}

func serviceInstallDir() string {
	pf := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "LinzhuoService")
}

func serviceBinaryPath() string {
	return filepath.Join(serviceInstallDir(), "Linzhuo.exe")
}

// maybeRunSpecialMode checks whether Linzhuo.exe was invoked in a non-GUI mode
// (--service, --service-agent, --interactive-desktop, --setup-headless, --uninstall-service,
// --apply-service-update). Returns handled=true when the process should exit
// with the returned error instead of launching the desktop WebView2 shell.
func maybeRunSpecialMode(args []string) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "--service":
		return true, runWindowsService()
	case "--service-agent":
		return true, runServiceAgent()
	case "--interactive-desktop":
		prepareConsoleCapture()
		return true, host.RunInteractiveDesktop()
	case "--clipboard-read-helper":
		return true, input.RunClipboardReadHelper()
	case "--setup-headless":
		return true, runElevatedSetupHeadless(args[1:])
	case "--uninstall-service":
		return true, runElevatedUninstallService(args[1:])
	case "--headless-recovery-settings":
		return true, openHeadlessRecoverySettings(args[1:])
	case "--apply-service-update":
		return true, runApplyServiceUpdate(args[1:])
	case "--refresh-installed-service":
		return true, refreshInstalledService()
	case "--install-default-service":
		return true, runInstallDefaultService()
	case "--with-vdd":
		err := runInstallerWithVDD(args[1:], runInstallDefaultService, refreshInstalledService, setupInstallerVDD)
		if err == nil && capture.AffectedVirtualDisplayDriver(capture.DisplayDriverSummary()) {
			return true, errVDDDriverWarning
		}
		return true, err
	default:
		return false, nil
	}
}

var errInstallerVDD = errors.New("无人值守服务已保留，虚拟显示器尚不可用")
var errVDDDriverWarning = errors.New("NVIDIA 616.56 存在虚拟屏兼容性问题")

// Only the interactive installer uses this mode. Do the service work first
// so a failed optional download cannot prevent unattended access.
func runInstallerWithVDD(args []string, install, refresh, driver func() error) error {
	if len(args) != 1 {
		return errors.New("无屏支持需要选择系统服务操作")
	}
	var err error
	switch args[0] {
	case "--install-default-service":
		err = install()
	case "--refresh-installed-service":
		err = refresh()
	case "--keep-installed-service":
		// Never downgrade a newer service or change its owner.
	default:
		return errors.New("无效的系统服务操作")
	}
	if err != nil {
		return err
	}
	if err := driver(); err != nil {
		return errors.Join(errInstallerVDD, err)
	}
	return nil
}

func setupInstallerVDD() (result error) {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	defer func() {
		if result != nil {
			log.Printf("[vdd-install] 保留无人值守服务，虚拟屏配置未完成: %v", result)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return prepareServiceVDD(ctx)
}

func requireRunningAutomaticService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(linzhuoServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := checkAutomaticService(s); err != nil {
		return err
	}
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State != svc.Running {
		return errors.New("请在邻桌「设置 → 被控」中启用无人值守服务后重试")
	}
	return nil
}

func prepareServiceVDD(ctx context.Context) error {
	if err := requireRunningAutomaticService(); err != nil {
		return err
	}
	// Installing a driver does not by itself authorize future recovery.
	if capture.SupportsHeadlessRecovery() && !capture.HeadlessRecoveryEnabled() {
		if _, err := askRecoveryChange(ctx, true, confirmRecovery, capture.SetHeadlessRecoveryEnabled); err != nil {
			showError("未开启无屏自动恢复。不会更改无人值守服务。" + err.Error())
		}
	}
	return capture.InstallMissingVDDElevated(ctx, serviceInstallDir())
}

const recoveryWarning = "是否允许邻桌在开机后或建立新连接时自动恢复无屏远控？\n\n" +
	"开机检查发现缺少虚拟显示驱动时，邻桌会从自家 CDN 联网下载、校验并安装 Parsec 虚拟显示驱动，无需安装 Parsec 应用。\n\n" +
	"仅在 NVIDIA 616.56 无屏输出故障且检测到 GPU 空闲时，邻桌可能重新初始化显卡，每次开机最多一次。此操作可能导致短暂黑屏、远控断开、图形或计算任务中断，并可能丢失未保存的工作。\n\n" +
	"选择“否”将保持关闭。可在开始菜单的「邻桌无屏自动恢复设置」中更改。"

func confirmRecovery(message string) bool {
	const idYes = 6
	text, _ := windows.UTF16PtrFromString(message)
	title, _ := windows.UTF16PtrFromString("邻桌无屏自动恢复设置")
	answer, err := windows.MessageBox(0, text, title, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	return err == nil && answer == idYes
}

func askRecoveryChange(ctx context.Context, enable bool, confirm func(string) bool, save func(bool) error) (bool, error) {
	message := recoveryWarning
	if !enable {
		message = "本机已开启无屏自动恢复。是否关闭？\n\n关闭后，邻桌不会再自动补装虚拟屏或重新初始化显卡。已开始的操作将继续完成，已安装的驱动和无人值守服务会保留。"
	}
	if ctx.Err() != nil || !confirm(message) {
		return false, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := save(enable); err != nil {
		return false, err
	}
	return true, nil
}

// This is a local Start Menu entry only. There is no remote settings route
// and no command-line switch that bypasses the administrator's confirmation.
func openHeadlessRecoverySettings(args []string) error {
	if !capture.SupportsHeadlessRecovery() {
		return errors.New("无屏自动恢复仅支持 Windows x64")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		if len(args) != 0 {
			return windows.ERROR_ACCESS_DENIED
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return runSelfElevated(context.Background(), exe, []string{"--headless-recovery-settings", "--elevated"})
	}
	enable := !capture.HeadlessRecoveryEnabled()
	if enable {
		if err := requireRunningAutomaticService(); err != nil {
			showError("请先在邻桌「设置 → 被控」中启用无人值守服务。\n" + err.Error())
			return err
		}
	}
	changed, err := askRecoveryChange(context.Background(), enable, confirmRecovery, capture.SetHeadlessRecoveryEnabled)
	if err != nil {
		showError("未能保存无屏自动恢复设置。" + err.Error())
	} else if changed {
		status := "已关闭本机无屏自动恢复。"
		if enable {
			status = "已开启本机无屏自动恢复。"
		}
		text, _ := windows.UTF16PtrFromString(status)
		title, _ := windows.UTF16PtrFromString("邻桌无屏自动恢复设置")
		_, _ = windows.MessageBox(0, text, title, windows.MB_OK|windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND)
	}
	return err
}

// A starting service reserves the listener too. The GUI uses the agent's
// published status to determine when it can accept connections.
func queryLinzhuoServiceStatus() (installed, running bool) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		// Only a confirmed missing service permits an automatic desktop host.
		return true, false
	}
	defer windows.CloseServiceHandle(scm)
	namePtr, err := windows.UTF16PtrFromString(linzhuoServiceName)
	if err != nil {
		return false, false
	}
	sh, err := windows.OpenService(scm, namePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		// A restricted account cannot assume the service was uninstalled.
		return !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST), false
	}
	defer windows.CloseServiceHandle(sh)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(sh, &st); err != nil {
		return true, false
	}
	return true, st.CurrentState == windows.SERVICE_RUNNING || st.CurrentState == windows.SERVICE_START_PENDING
}

type winServiceBridge struct{}

func (*winServiceBridge) ServiceStatus() (installed, running bool) {
	return queryLinzhuoServiceStatus()
}

func (*winServiceBridge) SetupHeadless(ctx context.Context, installVDD, installService bool, ffmpegPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位邻桌可执行文件：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法定位本机缓存目录：%w", err)
	}
	workDir, err := os.MkdirTemp(filepath.Join(cache, "Linzhuo"), "headless-*")
	if err != nil {
		return fmt.Errorf("无法创建临时工作目录：%w", err)
	}
	defer os.RemoveAll(workDir)

	var args []string
	args = append(args, "--setup-headless")

	if installVDD {
		_, running := queryLinzhuoServiceStatus()
		if capture.SupportsHeadlessRecovery() && (installService || running) {
			// Keep the service even if the optional driver cannot be downloaded.
			args = append(args, "--service-vdd")
		} else if ok, _ := capture.VDDStatus(); !ok {
			vddExe := filepath.Join(workDir, "parsec-vdd-setup.exe")
			log.Printf("[headless] 正在下载微软 WHQL 签名虚拟显示器驱动...")
			if err := capture.DownloadVerifiedVDD(ctx, vddExe); err != nil {
				return err
			}
			args = append(args, "--vdd-exe", vddExe)
		} else {
			// Still seed registry resolutions when elevated.
			args = append(args, "--seed-vdd-res")
		}
	}
	if installService {
		args = append(args, "--install-service")
		if ffmpegPath != "" {
			args = append(args, "--ffmpeg", ffmpegPath)
		}
		if customName := host.LoadUserDeviceName(); customName != "" {
			args = append(args, "--device-name", customName)
		}
		if netCfg, err := json.Marshal(host.LoadUserNetworkSettings()); err == nil {
			args = append(args, "--network-scope", string(netCfg))
		}
	}
	resultFile := filepath.Join(workDir, "result.txt")
	args = append(args, "--result", resultFile)

	log.Printf("[headless] 正在请求管理员权限执行配置 (vdd=%v service=%v)...", installVDD, installService)
	runErr := runSelfElevated(ctx, exe, args)
	if raw, err := os.ReadFile(resultFile); err == nil {
		msg := strings.TrimSpace(string(raw))
		if msg != "" && msg != "OK" {
			log.Printf("[headless] 管理员配置返回错误: %s", msg)
			return errors.New(msg)
		}
	}
	if runErr != nil {
		log.Printf("[headless] 管理员配置执行失败: %v", runErr)
		return runErr
	}
	if installVDD {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if ok, _ := capture.VDDStatus(); ok {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		}
	}
	if installService {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if _, running := queryLinzhuoServiceStatus(); running {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		}
	}
	return nil
}

func (*winServiceBridge) UninstallService(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	workDir, err := os.MkdirTemp(filepath.Join(cache, "Linzhuo"), "uninst-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)
	resultFile := filepath.Join(workDir, "result.txt")
	runErr := runSelfElevated(ctx, exe, []string{"--uninstall-service", "--result", resultFile})
	if raw, err := os.ReadFile(resultFile); err == nil {
		msg := strings.TrimSpace(string(raw))
		if msg != "" && msg != "OK" {
			log.Printf("[headless] 卸载无人值守服务返回错误: %s", msg)
			return errors.New(msg)
		}
	}
	if runErr != nil {
		log.Printf("[headless] 卸载无人值守服务执行失败: %v", runErr)
		return runErr
	}
	return nil
}

func runSelfElevated(ctx context.Context, exePath string, args []string) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	// ComposeCommandLine quotes each argument properly; pass only params (without exe).
	params := windows.ComposeCommandLine(args)
	paramPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return err
	}
	const (
		seeMaskNoCloseProcess = 0x00000040
		swHide                = 0
		errCancelled          = syscall.Errno(1223)
	)
	sei := svcShellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(svcShellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramPtr,
		lpDirectory:  dirPtr,
		nShow:        swHide,
	}
	r1, _, callErr := svcShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if errors.Is(callErr, errCancelled) {
			return errors.New("已取消管理员授权，未修改系统服务或驱动")
		}
		return fmt.Errorf("无法以管理员权限启动配置程序：%w", callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(sei.hProcess)

	done := make(chan error, 1)
	go func() {
		ev, err := windows.WaitForSingleObject(sei.hProcess, 90_000)
		if err != nil {
			done <- err
			return
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			done <- errors.New("管理员配置执行超时，请稍后重试")
			return
		}
		var code uint32
		if err := windows.GetExitCodeProcess(sei.hProcess, &code); err == nil && code != 0 {
			done <- fmt.Errorf("配置程序返回错误码 %d", code)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func writeResultFile(path string, err error) {
	if path == "" {
		return
	}
	text := "OK"
	if err != nil {
		text = err.Error()
	}
	_ = os.WriteFile(path, []byte(text), 0o644)
}

func runElevatedSetupHeadless(args []string) error {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	fs := flag.NewFlagSet("setup-headless", flag.ContinueOnError)
	vddExe := fs.String("vdd-exe", "", "verified Parsec VDD setup path")
	seedVDDRes := fs.Bool("seed-vdd-res", false, "seed optimal VDD resolutions in registry")
	serviceVDD := fs.Bool("service-vdd", false, "prepare optional virtual display after service setup")
	installSvc := fs.Bool("install-service", false, "install and start LinzhuoService")
	ffmpegPath := fs.String("ffmpeg", "", "existing ffmpeg.exe path")
	deviceName := fs.String("device-name", "", "custom device name to sync to service")
	networkScopeJSON := fs.String("network-scope", "", "JSON DesktopNetworkSettings to sync to service")
	resultPath := fs.String("result", "", "result output file")
	if err := fs.Parse(args); err != nil {
		writeResultFile(*resultPath, err)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()

	var setupErr error
	if *vddExe != "" {
		setupErr = capture.InstallVDDElevated(ctx, *vddExe)
	} else if *seedVDDRes {
		_ = capture.ConfigureVDDResolutions()
	}
	if setupErr == nil && *installSvc {
		ff := *ffmpegPath
		if ff == "" {
			ff = host.LocateExistingFFmpeg()
		}
		setupErr = installAndStartLinzhuoService(true, func() {
			if *deviceName != "" {
				_ = host.SaveServiceDeviceName(*deviceName)
			}
			if *networkScopeJSON != "" {
				var netCfg host.DesktopNetworkSettings
				if json.Unmarshal([]byte(*networkScopeJSON), &netCfg) == nil {
					_ = host.SaveServiceNetworkSettings(netCfg)
				}
			}
			initializeServiceDefaults(ff)
		})
	}
	if setupErr == nil && *serviceVDD {
		if err := prepareServiceVDD(ctx); err != nil {
			setupErr = fmt.Errorf("无人值守服务已保留，虚拟屏尚未就绪。%w", err)
		}
	}
	if setupErr != nil {
		log.Printf("[setup-headless] 执行失败: %v", setupErr)
	} else {
		log.Printf("[setup-headless] 配置完成 (vdd=%v service=%v)", *vddExe != "" || *seedVDDRes || *serviceVDD, *installSvc)
	}
	writeResultFile(*resultPath, setupErr)
	return setupErr
}

// runInstallDefaultService registers and starts LinzhuoService during default
// Windows package installation so remote control works across elevated popups,
// installers, Task Manager, UAC, and the Lock Screen out of the box.
func runInstallDefaultService() error {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	err := installAndStartLinzhuoService(false, func() {
		if customName := host.LoadUserDeviceName(); customName != "" {
			_ = host.SaveServiceDeviceName(customName)
		}
		_ = host.SaveServiceNetworkSettings(host.LoadUserNetworkSettings())
		initializeServiceDefaults(host.LocateExistingFFmpeg())
	})
	if err != nil {
		log.Printf("[install-default-service] 注册系统服务失败: %v", err)
	} else {
		log.Printf("[install-default-service] 系统服务已启用并启动")
	}
	return err
}

func runElevatedUninstallService(args []string) error {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	fs := flag.NewFlagSet("uninstall-service", flag.ContinueOnError)
	resultPath := fs.String("result", "", "result output file")
	if err := fs.Parse(args); err != nil {
		writeResultFile(*resultPath, err)
		return err
	}
	err := uninstallLinzhuoService()
	if err != nil {
		log.Printf("[uninstall-service] 执行失败: %v", err)
	} else {
		log.Printf("[uninstall-service] 无人值守服务已卸载")
		if capture.HeadlessRecoveryEnabled() {
			if clearErr := capture.SetHeadlessRecoveryEnabled(false); clearErr != nil {
				err = fmt.Errorf("服务已卸载，未能关闭无屏自动恢复设置：%w", clearErr)
				log.Printf("[uninstall-service] %v", err)
			}
		}
	}
	writeResultFile(*resultPath, err)
	return err
}

func initializeServiceDefaults(ffmpegPath string) {
	if ch := update.LoadChannel(); ch != "" {
		_ = update.SaveServiceChannel(ch)
	}
	if dataDir := diag.ServiceDataDir(); dataDir != "" {
		_ = os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755)
		if ffmpegPath != "" {
			cfgBytes, _ := json.MarshalIndent(struct {
				FFmpegPath string `json:"ffmpegPath"`
			}{FFmpegPath: ffmpegPath}, "", "  ")
			_ = os.WriteFile(filepath.Join(dataDir, "config.json"), cfgBytes, 0o644)
		}
	}
}

// Changing PairingOwnerSID rotates the service identity and invalidates saved
// pairings. Only an explicit Settings repair may claim a legacy unowned service.
func repairNeedsOwner(allowRepair bool, readOwner func() (string, error)) (bool, error) {
	if !allowRepair {
		return false, errors.New("无人值守服务已经注册，已保留原配置")
	}
	owner, err := readOwner()
	if err != nil {
		return false, fmt.Errorf("读取原机主信息失败：%w", err)
	}
	return owner == "", nil
}

func readInstalledServiceOwner() (string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+linzhuoServiceName, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	owner, _, err := key.GetStringValue("PairingOwnerSID")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return owner, err
}

func installAndStartLinzhuoService(allowRepair bool, initialize func()) (result error) {
	srcExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法获取当前程序路径：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(srcExe); err == nil {
		srcExe = resolved
	}

	svcDir := serviceInstallDir()
	dstExe := serviceBinaryPath()
	if err := os.MkdirAll(svcDir, 0o755); err != nil {
		return fmt.Errorf("无法创建服务目录 %s：%w", svcDir, err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("无法连接 Windows 服务管理器：%w", err)
	}
	defer m.Disconnect()

	// Stop existing service if present so we can update the binary cleanly.
	s, err := m.OpenService(linzhuoServiceName)
	startAttempted := false
	registerOwner := true
	if err == nil {
		defer s.Close()
		registerOwner, err = repairNeedsOwner(allowRepair, readInstalledServiceOwner)
		if err != nil {
			return err
		}
		st, err := s.Query()
		if err != nil {
			return fmt.Errorf("读取原无人值守服务状态失败：%w", err)
		}
		cfg, err := s.Config()
		if err != nil {
			return fmt.Errorf("读取原无人值守服务配置失败：%w", err)
		}
		if err := stopServiceAndWait(s, 8*time.Second); err != nil {
			return fmt.Errorf("停止原无人值守服务失败：%w", err)
		}
		// A failed repair should not strand a previously running service.
		if st.State == svc.Running && cfg.StartType == mgr.StartAutomatic {
			defer func() {
				if result != nil && !startAttempted {
					result = errors.Join(result, restoreAutomaticService(s))
				}
			}()
		}
	} else if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return fmt.Errorf("打开原无人值守服务失败：%w", err)
	}

	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		var copyErr error
		for attempt := 0; attempt < 15; attempt++ {
			copyErr = copyFileAtomic(srcExe, dstExe)
			if copyErr == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if copyErr != nil {
			return fmt.Errorf("复制服务程序失败：%w", copyErr)
		}
	}

	svcConfig := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DisplayName:      linzhuoServiceDisplayName,
		Description:      linzhuoServiceDescription,
		ServiceStartName: "LocalSystem",
		BinaryPathName:   fmt.Sprintf(`"%s" --service`, dstExe),
	}

	if s != nil {
		if err := s.UpdateConfig(svcConfig); err != nil {
			return fmt.Errorf("更新系统服务配置失败：%w", err)
		}
	} else {
		created, err := m.CreateService(linzhuoServiceName, dstExe, svcConfig, "--service")
		if err != nil {
			return fmt.Errorf("注册 Windows 系统服务失败：%w", err)
		}
		s = created
		defer s.Close()
		initialize()
	}
	if registerOwner {
		if err := host.SetServicePairingOwner(); err != nil {
			return fmt.Errorf("无法配置机主的配对凭据权限：%w", err)
		}
	}

	// Configure automatic crash recovery (restart after 3s / 5s / 10s).
	_ = exec.Command("sc.exe", "failure", linzhuoServiceName, "reset=", "60", "actions=", "restart/3000/restart/5000/restart/10000").Run()

	startAttempted = true
	if err := startServiceAndWait(s, 10*time.Second); err != nil {
		return fmt.Errorf("启动无人值守系统服务失败：%w", err)
	}
	return nil
}

func uninstallLinzhuoService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("无法连接 Windows 服务管理器：%w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(linzhuoServiceName)
	if err != nil {
		return nil // Already uninstalled.
	}
	defer s.Close()
	if err := netrelay.EndFollowOnUninstall(); err != nil {
		return fmt.Errorf("请先在邻桌中解除机器级 WinHTTP 联动：%w", err)
	}
	_ = stopServiceAndWait(s, 8*time.Second)
	if err := s.Delete(); err != nil {
		return fmt.Errorf("删除无人值守系统服务失败：%w", err)
	}
	if p := diag.ServiceStatusPath(); p != "" {
		_ = os.Remove(p)
	}
	if p := diag.ServicePeersSnapshotPath(); p != "" {
		_ = os.Remove(p)
	}
	return nil
}

func stopServiceAndWait(s serviceControl, timeout time.Duration) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return err
		}
	}
	return waitServiceState(s, svc.Stopped, timeout)
}

func waitServiceState(s serviceControl, want svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		if want == svc.Running && st.State == svc.Stopped {
			if st.Win32ExitCode != 0 {
				return syscall.Errno(st.Win32ExitCode)
			}
			return windows.ERROR_SERVICE_NOT_ACTIVE
		}
		if time.Until(deadline) <= 0 {
			return fmt.Errorf("等待服务状态 %d 超时（当前状态 %d）", want, st.State)
		}
		time.Sleep(min(250*time.Millisecond, time.Until(deadline)))
	}
}

// Concurrent launches can leave more than one previous image mapped.
// Never overwrite the only working copy or a previous generation's backup.
func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".linzhuo-replace-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer os.Remove(tmp)
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	return publishReplacement(tmp, dst)
}

func publishReplacement(tmp, dst string) error {
	replaceErr := os.Rename(tmp, dst)
	if replaceErr == nil {
		return nil
	}
	if info, err := os.Lstat(dst); err != nil || !info.Mode().IsRegular() {
		return replaceErr
	}
	old := dst + ".old"
	// MoveFile fails if its destination exists. Do not remove another launcher's backup.
	if err := moveExclusive(dst, old); err != nil {
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return errors.Join(replaceErr, err)
		}
		old += "-" + filepath.Base(tmp)
		if err := moveExclusive(dst, old); err != nil {
			return err
		}
	}
	if err := moveExclusive(tmp, dst); err != nil {
		if restoreErr := moveExclusive(old, dst); restoreErr != nil {
			return fmt.Errorf("写入新版失败，已保留旧副本 %s：%w", filepath.Base(old), errors.Join(err, restoreErr))
		}
		return err
	}
	_ = os.Remove(old) // May remain mapped until the previous desktop exits.
	return nil
}

func moveExclusive(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

func ensureAllFirewallRules(serviceExe string) {
	ensureFirewallRuleForProgram("Linzhuo Unattended Service", serviceExe)
	// Also keep per-user desktop installations allowed across all firewall
	// profiles (Private/Public/Domain) on LAN subnets so users never have to
	// click manual firewall repair after any update.
	delUser := exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name=Linzhuo Desktop LAN")
	delUser.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	_ = delUser.Run()
	for _, userExe := range installedUserLinzhuoBinaries() {
		addFirewallRuleForProgram("Linzhuo Desktop LAN", userExe)
	}
}

func installedUserLinzhuoBinaries() []string {
	sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if sysDrive == "" {
		sysDrive = "C:"
	}
	matches, _ := filepath.Glob(filepath.Join(sysDrive+`\`, "Users", "*", "AppData", "Local", "Programs", "Linzhuo", "Linzhuo.exe"))
	var out []string
	for _, p := range matches {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

func syncInstalledUserBinaries(srcExe string) {
	for _, userExe := range installedUserLinzhuoBinaries() {
		if err := copyFileAtomic(srcExe, userExe); err != nil {
			log.Printf("[service-update] 同步桌面端副本 %s 跳过（可能正在运行）: %v", userExe, err)
		} else {
			log.Printf("[service-update] 已同步更新桌面端副本: %s", userExe)
		}
	}
}

func ensureFirewallRuleForProgram(ruleName, exePath string) {
	if exePath == "" {
		return
	}
	del := exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+ruleName)
	del.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	_ = del.Run()
	addFirewallRuleForProgram(ruleName, exePath)
}

func addFirewallRuleForProgram(ruleName, exePath string) {
	if exePath == "" {
		return
	}
	// Allow inbound LAN traffic (TCP + UDP) across ALL Windows Firewall profiles
	// (Private, Domain, and Public). Headless Windows PCs frequently classify
	// their Ethernet NIC as "Public", where profile=private silently drops every
	// inbound TCP SYN (dial tcp: i/o timeout) even though UDP discovery works.
	const lanScopes = "localsubnet,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
	for _, proto := range []string{"TCP", "UDP"} {
		cmd := exec.Command("netsh", "advfirewall", "firewall", "add", "rule",
			"name="+ruleName,
			"dir=in",
			"action=allow",
			"program="+exePath,
			"protocol="+proto,
			"remoteip="+lanScopes,
			"enable=yes",
			"profile=any",
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("[service] 添加防火墙规则(%s, %s, lanScopes)失败: %v (%s)，尝试 localsubnet 回退", ruleName, proto, err, strings.TrimSpace(string(out)))
			fallback := exec.Command("netsh", "advfirewall", "firewall", "add", "rule",
				"name="+ruleName,
				"dir=in",
				"action=allow",
				"program="+exePath,
				"protocol="+proto,
				"remoteip=localsubnet",
				"enable=yes",
				"profile=any",
			)
			fallback.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
			if out2, err2 := fallback.CombinedOutput(); err2 != nil {
				log.Printf("[service] 添加防火墙规则(%s, %s, fallback)失败: %v (%s)", ruleName, proto, err2, strings.TrimSpace(string(out2)))
			}
		}
	}
}

// startAutoSyncLocalService watches for a version mismatch between the freshly
// updated user desktop GUI and the background LocalSystem LinzhuoService, and
// automatically asks LinzhuoService to self-upgrade (updating binary + firewall
// rules silently with zero UAC prompts or manual clicks).
func startAutoSyncLocalService(ctx context.Context, desktopHost *host.Desktop) {
	if desktopHost == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if installed, running := queryLinzhuoServiceStatus(); installed && !running {
			if err := retryFailedServiceAtLaunch(); err != nil {
				log.Printf("[service-sync] 无法恢复异常停止的服务: %v", err)
			}
		}
		var nextAttempt time.Time
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			st := desktopHost.Status()
			if shouldSyncLocalService(st, nextAttempt, time.Now()) {
				log.Printf("[service-sync] 检测到后台服务版本 (v%s) 落后于桌面端 (v%s)，正在自动触发无人值守同步升级与防火墙刷新…",
					st.ServiceVersion, st.AppVersion)
				reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				if _, err := desktopHost.TriggerLocalServiceUpdate(reqCtx); err != nil {
					log.Printf("[service-sync] 自动触发后台服务升级失败（稍后重试）: %v", err)
				} else {
					// HTTP acceptance is not installation. Retry if the signed
					// download failed or the service is still behind later.
					nextAttempt = time.Now().Add(5 * time.Minute)
					log.Printf("[service-sync] 已派发后台服务升级任务，等待新版服务就绪")
				}
				cancel()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func shouldSyncLocalService(st host.DesktopStatus, next, now time.Time) bool {
	return st.ServiceManaged && st.Invite != "" && st.State == "waiting" &&
		st.ServiceVersion != "" && st.AppVersion != "" && !now.Before(next) &&
		update.IsNewerVersion(st.AppVersion, st.ServiceVersion)
}

// runWindowsService runs in Session 0 under the Windows Service Control Manager
// (LocalSystem). It keeps one LocalSystem --service-agent alive inside the
// active physical Console Session so capture and input work on the Lock Screen,
// UAC prompts, boot-time login, and headless PCs even after RDP disconnects.
func runWindowsService() error {
	closeLog := initServiceLog("service.log")
	defer closeLog()
	log.Printf("=== LinzhuoService %s Session-0 守护启动 (pid=%d) ===", update.BuildVersion, os.Getpid())
	return svc.Run(linzhuoServiceName, &linzhuoSCMHandler{})
}

type linzhuoSCMHandler struct{}

func (h *linzhuoSCMHandler) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange
	s <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	sessionChanged := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		superviseConsoleAgent(ctx, sessionChanged)
	}()

	s <- svc.Status{State: svc.Running, Accepts: accepted}
	// Neither SCM registration nor agent startup should wait for netsh or
	// driver probes. This also refreshes the rules after a service update.
	go func() {
		if exe, err := os.Executable(); err == nil {
			if resolved, err := filepath.EvalSymlinks(exe); err == nil {
				exe = resolved
			}
			ensureAllFirewallRules(exe)
		}
		if ok, _ := capture.VDDStatus(); ok {
			_ = capture.ConfigureVDDResolutions()
		}
	}()
	for {
		c := <-r
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.SessionChange:
			select {
			case sessionChanged <- struct{}{}:
			default:
			}
		case svc.Stop, svc.Shutdown:
			s <- svc.Status{State: svc.StopPending}
			cancel()
			<-done
			return false, 0
		}
	}
}

func activeConsoleSessionID() uint32 {
	id, _, _ := svcConsoleSession.Call()
	return uint32(id)
}

func signalAgentStopEvent() {
	ptr, err := windows.UTF16PtrFromString(serviceAgentStopEventName)
	if err != nil {
		return
	}
	if h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, ptr); err == nil && h != 0 {
		_ = windows.SetEvent(h)
		_ = windows.CloseHandle(h)
	}
}

func superviseConsoleAgent(ctx context.Context, sessionChanged <-chan struct{}) {
	exe, err := os.Executable()
	if err != nil {
		log.Printf("[service] 无法定位服务可执行文件: %v", err)
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	for ctx.Err() == nil {
		consoleID := activeConsoleSessionID()
		if consoleID == 0xFFFFFFFF {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
				continue
			}
		}

		log.Printf("[service] 正在物理控制台会话 %d 拉起系统级远控代理...", consoleID)
		procHandle, pid, err := launchAgentInSession(exe, consoleID)
		if err != nil {
			log.Printf("[service] 拉起控制台代理失败 (session=%d): %v", consoleID, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}
		log.Printf("[service] 控制台代理已启动 (session=%d pid=%d)", consoleID, pid)

		exited := make(chan struct{})
		go func(h windows.Handle) {
			_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
			close(exited)
		}(procHandle)

		checkTicker := time.NewTicker(2 * time.Second)
		stopAgent := func() {
			signalAgentStopEvent()
			select {
			case <-exited:
			case <-time.After(4 * time.Second):
				_ = windows.TerminateProcess(procHandle, 1)
				<-exited
			}
		}

	watchLoop:
		for {
			select {
			case <-ctx.Done():
				checkTicker.Stop()
				stopAgent()
				_ = windows.CloseHandle(procHandle)
				return
			case <-exited:
				checkTicker.Stop()
				_ = windows.CloseHandle(procHandle)
				log.Printf("[service] 控制台代理已退出 (session=%d pid=%d)，即将拉起", consoleID, pid)
				break watchLoop
			case <-sessionChanged:
				if next := activeConsoleSessionID(); next != 0xFFFFFFFF && next != consoleID {
					checkTicker.Stop()
					log.Printf("[service] 检测到物理控制台会话切换 %d -> %d，迁移代理...", consoleID, next)
					stopAgent()
					_ = windows.CloseHandle(procHandle)
					break watchLoop
				}
			case <-checkTicker.C:
				if next := activeConsoleSessionID(); next != 0xFFFFFFFF && next != consoleID {
					checkTicker.Stop()
					log.Printf("[service] 控制台会话变更 %d -> %d，迁移代理...", consoleID, next)
					stopAgent()
					_ = windows.CloseHandle(procHandle)
					break watchLoop
				}
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func launchAgentInSession(exePath string, sessionID uint32) (windows.Handle, uint32, error) {
	var selfToken windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &selfToken); err != nil {
		return 0, 0, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer selfToken.Close()

	var dupToken windows.Token
	if err := windows.DuplicateTokenEx(
		selfToken,
		windows.MAXIMUM_ALLOWED,
		nil,
		windows.SecurityIdentification,
		windows.TokenPrimary,
		&dupToken,
	); err != nil {
		return 0, 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer dupToken.Close()

	if err := windows.SetTokenInformation(
		dupToken,
		windows.TokenSessionId,
		(*byte)(unsafe.Pointer(&sessionID)),
		uint32(unsafe.Sizeof(sessionID)),
	); err != nil {
		return 0, 0, fmt.Errorf("SetTokenInformation(TokenSessionId=%d): %w", sessionID, err)
	}

	appPtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, 0, err
	}
	cmdPtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exePath, "--service-agent"}))
	if err != nil {
		return 0, 0, err
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return 0, 0, err
	}
	deskPtr, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return 0, 0, err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr

	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		dupToken,
		appPtr,
		cmdPtr,
		nil,
		nil,
		false,
		windows.CREATE_NO_WINDOW|windows.HIGH_PRIORITY_CLASS,
		nil,
		dirPtr,
		&si,
		&pi,
	); err != nil {
		return 0, 0, fmt.Errorf("CreateProcessAsUser(session=%d): %w", sessionID, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, pi.ProcessId, nil
}

func prepareConsoleCapture() {
	capture.BoostAppPriority()
	if dpi := user32.NewProc("SetProcessDpiAwarenessContext"); dpi.Find() == nil {
		const perMonitorV2 = ^uintptr(3)
		_, _, _ = dpi.Call(perMonitorV2)
	}
}

// runServiceAgent runs inside the active physical Console Session as LocalSystem.
// It hosts the LAN WebRTC remote desktop listener, handles Lock Screen / UAC
// capture and input, manages Parsec VDD automatically on headless PCs, and
// supports unattended LAN synchronized updates.
func runServiceAgent() error {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	prepareConsoleCapture()

	log.Printf("=== Linzhuo %s 无人值守系统代理启动 (pid=%d, build=%s logIO=async display=%s) ===",
		update.BuildVersion, os.Getpid(), update.BuildID, capture.DesktopDiagnostics().Format())
	go logConsoleComponents()
	if desktopInstall == "once" || desktopInstall == "resume" {
		go finishDesktopInstall()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go netrelay.WatchMachineFollow(ctx)
	stopPtr, _ := windows.UTF16PtrFromString(serviceAgentStopEventName)
	stopEv, evErr := windows.CreateEvent(nil, 1, 0, stopPtr)
	if evErr == nil && stopEv != 0 {
		_ = windows.ResetEvent(stopEv)
		defer windows.CloseHandle(stopEv)
		go func() {
			_, _ = windows.WaitForSingleObject(stopEv, windows.INFINITE)
			log.Printf("[service-agent] 收到服务停止信号，正在安全退出...")
			cancel()
		}()
	}

	go update.CleanupOldStages()
	go host.CleanupClipboardCache()
	input.EnableUserSessionClipboardHelper()

	desktopHost := host.NewDesktop(ctx)
	desktopHost.SetServiceMode(true)
	updater := newServiceUpdater(ctx, desktopHost)
	desktopHost.SetUpdater(updater)
	defer updater.close()

	localMCP := mcp.NewLocalMCPBridge(mcp.LocalMCPBridgeOptions{
		Version: update.BuildVersion,
		ResolveConfig: func() (mcp.HubConfig, error) {
			for _, p := range host.ActiveHubTrustConfigPaths(true) {
				if cfg, err := mcp.LoadHubConfig(p); err == nil {
					return cfg, nil
				}
			}
			return mcp.HubConfig{}, os.ErrNotExist
		},
	})
	defer localMCP.Close()
	go func() {
		if err := localMCP.Sync(); err != nil {
			log.Printf("[mcp-http] 启动本机 MCP 接口失败: %v", err)
		}
	}()
	host.SetHubTrustCallback(func(ev host.HubTrustEvent) {
		if err := localMCP.Sync(); err != nil {
			log.Printf("[mcp-http] 同步本机 MCP 接口失败: %v", err)
		}
		if !ev.Revoked && ev.PromptSetup {
			if err := host.WakeConsoleDesktopForHubSetup(); err != nil {
				log.Printf("[hub] 唤醒机主桌面显示 AI 接入弹窗失败: %v", err)
			}
		}
	})
	defer host.SetHubTrustCallback(nil)

	capture.StartHeadlessRecovery(ctx, serviceInstallDir())
	desktopHost.Start()
	<-ctx.Done()
	desktopHost.Close()
	log.Printf("=== Linzhuo 无人值守系统代理退出 (pid=%d) ===", os.Getpid())
	return nil
}

// The standard logger and slog submit one complete record per Write.
type serviceLogWriter struct{ io.Writer }

func (w serviceLogWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.Writer, diag.Sanitize(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func initServiceLog(filename string) func() {
	dir := diag.ServiceDataDir()
	if dir == "" {
		return func() {}
	}
	logPath := filepath.Join(dir, "logs", filename)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return func() {}
	}
	if filename == "linzhuo.log" {
		diag.SetLogFile(logPath)
	}
	disk := newDesktopLogWriter(&rotatingLog{path: logPath, mode: 0o644})
	sink := serviceLogWriter{diag.CaptureWriter(disk)}
	log.SetOutput(sink)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))
	return func() { disk.drain(logDrainTimeout) }
}

// serviceUpdater enables LAN synchronized updates (GET/POST /update) on
// headless machines managed by LinzhuoService without requiring a GUI window.
type serviceUpdater struct {
	ctx          context.Context
	cancel       context.CancelFunc
	client       *update.Client
	fallback     *update.Client
	activeClient *update.Client
	host         *host.Desktop
	mu           sync.Mutex
	downloads    sync.WaitGroup
	status       host.UpdateStatus
	release      *update.Release
	stage        *update.Stage
	autoInstall  bool
}

func newServiceUpdater(parent context.Context, desktopHost *host.Desktop) *serviceUpdater {
	ctx, cancel := context.WithCancel(parent)
	channel := update.LoadServiceChannel()
	u := &serviceUpdater{
		ctx:    ctx,
		cancel: cancel,
		host:   desktopHost,
		status: host.UpdateStatus{State: "unconfigured", Channel: channel, CurrentVersion: update.BuildVersion},
	}
	u.initClientsLocked(channel)
	return u
}

func (u *serviceUpdater) initClientsLocked(channel string) {
	channel = update.NormalizeChannel(channel)
	u.client = nil
	u.fallback = nil
	u.activeClient = nil
	u.status.Channel = channel
	if svcClient, err := update.NewServiceClientForChannel(channel); err == nil {
		u.client = svcClient
		u.activeClient = svcClient
		u.status = host.UpdateStatus{State: "idle", Channel: channel, CurrentVersion: svcClient.Version()}
	}
	if fbClient, err := update.NewClientForChannel(channel); err == nil {
		u.fallback = fbClient
		if u.client == nil {
			u.client = fbClient
			u.activeClient = fbClient
			u.status = host.UpdateStatus{State: "idle", Channel: channel, CurrentVersion: fbClient.Version()}
		}
	}
}

// TriggerLocalUpdate checks and installs an Ed25519-signed test package from a
// LAN HTTP server when LinzhuoService has opted into the Beta test channel.
func (u *serviceUpdater) TriggerLocalUpdate(baseURL string, install bool) (host.UpdateStatus, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌服务正在停止")
	}
	if u.status.Channel != update.ChannelBeta {
		return u.status, errors.New("无人值守服务未开启「接收测试版更新」，已拒绝局域网本地测试源")
	}
	if u.status.State == "installing" {
		return u.status, errors.New("无人值守服务正在安装更新")
	}
	svcURL, err := update.LocalManifestURL(baseURL, true)
	if err != nil {
		return u.status, err
	}
	svcClient, err := update.NewLocalClient(svcURL)
	if err != nil {
		return u.status, err
	}
	fbURL, err := update.LocalManifestURL(baseURL, false)
	if err == nil {
		if fbClient, err2 := update.NewLocalClient(fbURL); err2 == nil {
			u.fallback = fbClient
		}
	}
	u.client = svcClient
	u.activeClient = svcClient
	u.release = nil
	if u.stage != nil {
		_ = u.stage.Close()
		u.stage = nil
	}
	u.autoInstall = install
	u.status.AutoInstall = install
	u.status.Version, u.status.Notes, u.status.Message = "", "", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, 0
	u.status.State = "checking"
	go u.check()
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

// SetUpdateChannel updates the persisted channel for LinzhuoService and rebuilds
// its signed manifest clients.
func (u *serviceUpdater) SetUpdateChannel(channel string) (host.UpdateStatus, error) {
	channel = update.NormalizeChannel(channel)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌服务正在停止")
	}
	if u.status.State == "installing" {
		return u.status, errors.New("无人值守服务正在安装更新，暂无法切换通道")
	}
	if err := update.SaveServiceChannel(channel); err != nil {
		return u.status, fmt.Errorf("无法保存无人值守服务更新通道：%w", err)
	}
	u.release = nil
	if u.stage != nil {
		_ = u.stage.Close()
		u.stage = nil
	}
	u.autoInstall = false
	u.initClientsLocked(channel)
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *serviceUpdater) UpdateStatus() host.UpdateStatus {
	u.mu.Lock()
	st := u.status
	st.AutoInstall = u.autoInstall
	u.mu.Unlock()
	st.ServiceInstalled, st.ServiceMode, st.ServiceVersion = true, true, st.CurrentVersion
	if u.host != nil {
		st.DesktopVersion = runningDesktopVersion()
	}
	return st
}

func (u *serviceUpdater) TriggerRemoteUpdate(install bool) (host.UpdateStatus, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌服务正在停止")
	}
	if u.client == nil {
		return u.status, nil
	}
	if install {
		u.autoInstall = true
		u.status.AutoInstall = true
	}
	switch u.status.State {
	case "idle", "current", "error":
		u.status.State, u.status.Message = "checking", ""
		go u.check()
	case "available":
		u.startDownloadLocked(u.release)
	case "ready":
		if install {
			u.status.State, u.status.Message = "installing", ""
			go u.applyServiceInstall()
		}
	}
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *serviceUpdater) check() {
	u.mu.Lock()
	client, fallback := u.client, u.fallback
	u.mu.Unlock()
	if client == nil {
		return
	}
	chosenClient := client
	release, err := chosenClient.Check(u.ctx)
	if err != nil && fallback != nil && fallback != client {
		log.Printf("[service-update] 直装二进制清单检查失败（%v），回退标准安装包清单", err)
		chosenClient = fallback
		release, err = chosenClient.Check(u.ctx)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.client != client {
		return
	}
	if err != nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Message = "error", fmt.Sprintf("检查更新失败：%v", err)
		return
	}
	u.activeClient = chosenClient
	u.release = release
	if release == nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Version, u.status.Notes = "current", "", ""
		return
	}
	u.status.Version, u.status.Notes = release.Version(), release.Notes()
	u.startDownloadLocked(release)
}

func (u *serviceUpdater) startDownloadLocked(release *update.Release) {
	if release == nil {
		return
	}
	u.status.State, u.status.Message = "connecting", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, release.Size()
	u.downloads.Add(1)
	go u.download(u.activeClient, release)
}

func (u *serviceUpdater) download(client *update.Client, release *update.Release) {
	defer u.downloads.Done()
	if client == nil {
		client = u.client
	}
	stage, err := client.Stage(u.ctx, release, func(p update.DownloadProgress) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.status.State = string(p.Phase)
		u.status.ReceivedBytes, u.status.TotalBytes = p.Received, p.Total
	})
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		if stage != nil {
			_ = stage.Close()
		}
		return
	}
	if err != nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Message = "available", fmt.Sprintf("更新下载失败：%v", err)
		return
	}
	if u.stage != nil {
		_ = u.stage.Close()
	}
	u.stage = stage
	if u.autoInstall {
		u.status.State, u.status.Message = "installing", ""
		log.Printf("[service-update] 新版 v%s 校验完成，准备无人值守升级系统服务", u.status.Version)
		go u.applyServiceInstall()
		return
	}
	u.status.State = "ready"
}

func (u *serviceUpdater) applyServiceInstall() {
	u.mu.Lock()
	ver := u.status.Version
	stage := u.stage
	u.stage = nil
	u.mu.Unlock()
	if stage == nil {
		u.serviceInstallFailed(errors.New("升级包未就绪"))
		return
	}
	if u.host != nil {
		u.host.NotifyUpdating(ver)
		time.Sleep(250 * time.Millisecond)
	}
	if u.ctx.Err() != nil {
		_ = stage.Close()
		return
	}
	if err := dispatchServiceInstall(ver, stage.Path()); err != nil {
		_ = stage.Close()
		u.serviceInstallFailed(err)
	}
}

// If a helper could not start or exited before stopping this agent, allow
// the next sync to check the signed release again instead of staying busy.
func (u *serviceUpdater) serviceInstallFailed(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return
	}
	u.autoInstall, u.status.AutoInstall = false, false
	u.status.State, u.status.Message = "error", "无人值守升级未完成，将在下次同步时重试"
	log.Printf("[service-update] %s: %v", u.status.Message, err)
}

func dispatchServiceInstall(ver, payload string) error {
	// Copy current service binary to a temp helper so stopping LinzhuoService
	// never locks C:\Program Files\LinzhuoService\Linzhuo.exe during overwrite.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	helperDir, err := os.MkdirTemp("", "linzhuo-svc-upd-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(helperDir)
	helperExe := filepath.Join(helperDir, "LinzhuoUpdater.exe")
	if err := copyFileAtomic(exe, helperExe); err != nil {
		return err
	}
	cmd := exec.Command(helperExe, "--apply-service-update", payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS}
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Printf("[service-update] 已派发无人值守升级任务 (v%s)", ver)
	// This goroutine is independent of service shutdown. A successful
	// replacement terminates this process before the helper exits.
	return cmd.Wait()
}

func (u *serviceUpdater) close() {
	u.cancel()
	u.downloads.Wait()
	u.mu.Lock()
	stage := u.stage
	u.stage = nil
	u.mu.Unlock()
	if stage != nil {
		_ = stage.Close()
	}
}

func runApplyServiceUpdate(args []string) error {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	if len(args) < 1 || args[0] == "" {
		return errors.New("missing update payload path")
	}
	stagedExe := args[0]
	if info, err := os.Stat(stagedExe); err != nil {
		log.Printf("[service-update] 无法访问升级包: %v", err)
		return err
	} else if !info.Mode().IsRegular() {
		log.Printf("[service-update] 升级包不是普通文件")
		return errors.New("升级包不是普通文件")
	}

	m, err := mgr.Connect()
	if err != nil {
		log.Printf("[service-update] 连接 SCM 失败: %v", err)
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(linzhuoServiceName)
	if err != nil {
		log.Printf("[service-update] 打开无人值守服务失败: %v", err)
		return err
	}
	defer s.Close()
	if err := replaceRunningService(s, func() error {
		return applyServicePayload(stagedExe)
	}); err != nil {
		log.Printf("[service-update] 无人值守升级未完成: %v", err)
		return err
	}
	log.Printf("[service-update] LinzhuoService 升级完成，系统服务已运行")
	if err := exec.Command("sc.exe", "failure", linzhuoServiceName, "reset=", "60", "actions=", "restart/3000/restart/5000/restart/10000").Run(); err != nil {
		log.Printf("[service-update] 刷新故障恢复配置失败: %v", err)
	}
	return nil
}

func applyServicePayload(stagedExe string) error {
	svcDir := serviceInstallDir()
	dstExe := serviceBinaryPath()
	isInnoSetup := strings.Contains(strings.ToLower(filepath.Base(stagedExe)), "setup")
	log.Printf("[service-update] 开始执行无人值守升级: payload=%s directBinary=%v dir=%s", stagedExe, !isInnoSetup, svcDir)

	if !isInnoSetup {
		// Preferred path: directly overwrite C:\Program Files\LinzhuoService\Linzhuo.exe
		// with the Ed25519+SHA256 verified binary — zero Inno Setup / GUI / TEMP failure modes.
		if err := os.MkdirAll(svcDir, 0o755); err != nil {
			return fmt.Errorf("创建服务目录失败：%w", err)
		}
		var copyErr error
		for attempt := 0; attempt < 25; attempt++ {
			copyErr = copyFileAtomic(stagedExe, dstExe)
			if copyErr == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if copyErr != nil {
			return fmt.Errorf("替换服务主程序失败：%w", copyErr)
		}
		log.Printf("[service-update] 已原子替换服务主程序: %s", dstExe)
		syncInstalledUserBinaries(stagedExe)
	} else {
		// Legacy Inno Setup fallback with explicit C:\Windows\Temp environment.
		setupLog := ""
		if dataDir := diag.ServiceDataDir(); dataDir != "" {
			setupLog = filepath.Join(dataDir, "logs", "service-setup.log")
		}
		sysTemp := filepath.Join(os.Getenv("SystemRoot"), "Temp")
		if sysTemp == "" || sysTemp == "Temp" {
			sysTemp = `C:\Windows\Temp`
		}
		if err := os.MkdirAll(sysTemp, 0o755); err != nil {
			return fmt.Errorf("准备安装临时目录失败：%w", err)
		}
		installArgs := []string{
			"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NOLAUNCH", "/NOICONS",
			"/ALLUSERS", "/NOCLOSEAPPLICATIONS", "/NORESTARTAPPLICATIONS", "/TASKS=",
			"/DIR=" + svcDir,
		}
		if setupLog != "" {
			installArgs = append(installArgs, "/LOG="+setupLog)
		}
		cmd := exec.Command(stagedExe, installArgs...)
		cmd.Env = append(os.Environ(), "TEMP="+sysTemp, "TMP="+sysTemp)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("[service-update] 安装包退出异常: %v (%s)", err, strings.TrimSpace(string(out)))
			if setupLog != "" {
				if raw, rErr := os.ReadFile(setupLog); rErr == nil {
					tail := strings.TrimSpace(string(raw))
					if len(tail) > 1200 {
						tail = tail[len(tail)-1200:]
					}
					log.Printf("[service-update] Inno Setup 日志尾部:\n%s", tail)
				}
			}
			return fmt.Errorf("安装包覆盖升级失败：%w", err)
		}
		log.Printf("[service-update] 安装包覆盖升级完成")
	}
	return nil
}
