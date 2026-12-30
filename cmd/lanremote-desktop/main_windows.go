package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/netrelay"
	"lanremote/internal/update"
	"lanremote/internal/viewer"
)

const appTitle = "邻桌 Linzhuo"

var user32 = windows.NewLazySystemDLL("user32.dll")

func main() {
	if handled, err := maybeRunMCPMode(os.Args[1:]); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--confirm-machine-winhttp" {
		if len(os.Args) != 4 {
			os.Exit(1)
		}
		if err := netrelay.ConfirmMachineProxy(os.Args[2], os.Args[3]); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(netrelay.MachineProxyExitCode(err))
		}
		return
	}
	if handled, err := maybeRunSpecialMode(os.Args[1:]); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			// The interactive Windows installer reports the optional driver
			// separately from the already completed service action.
			if errors.Is(err, errInstallerVDD) {
				os.Exit(2)
			}
			if errors.Is(err, errVDDDriverWarning) {
				os.Exit(3)
			}
			os.Exit(1)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := run(); err != nil {
		showError(err.Error())
		os.Exit(1)
	}
}

func run() error {
	version, err := webviewloader.GetInstalledVersion()
	if err != nil || version == "" {
		return errors.New("找不到 Microsoft Edge WebView2 运行时。请安装 Microsoft Edge WebView2 Runtime 后重新打开邻桌。")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法打开本机应用目录：%w", err)
	}
	closeLog := initDesktopLog(cache, version)
	defer closeLog()
	autoStart := repairAutoStart()
	if autoStart == autoStartRepaired {
		log.Print("[autostart] 已修复失效的邻桌开机自启项")
	}
	if (desktopInstall == "once" || desktopInstall == "resume") && len(os.Args) == 2 && os.Args[1] == "--finish-desktop-install" && installedDesktopImage() {
		lease, same := reportInstallProxy(autoStart)
		if desktopInstall == "resume" && lease != installIdle && (lease != installManaged || !same || !canFinishUserInstall(false)) {
			log.Print("[install] 保留当前桌面和代理，等待机主手动切换")
			return nil
		}
		if lease == installUnknown {
			log.Print("[install] 代理状态不明，保留当前桌面会话")
			return nil
		}
		if lease != installIdle && desktopInstall == "once" {
			// Leave an active user's system proxy alone. The regular installer
			// can continue only with a local decision and a fresh safety check.
			title, _ := windows.UTF16PtrFromString("邻桌已更新")
			if lease == installHeld && same {
				msg, _ := windows.UTF16PtrFromString("当前系统代理与邻桌上次选择的地址一致。现在重新打开新版邻桌吗？\n\n系统代理将保持原样。打开新版后，请在「网络出口」里重新选择是否接入。取消可继续使用旧版。")
				const mbOKCancel, mbIconInformation, idOK = 1, 0x40, 1
				answer, _, _ := user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), mbOKCancel|mbIconInformation)
				if answer != idOK || !canFinishUserInstall(true) {
					return nil
				}
			} else {
				msg, _ := windows.UTF16PtrFromString("新版已安装，当前代理会话已保留。准备好切换时，请在旧版「网络出口」断开，从托盘完全退出邻桌，再双击桌面「邻桌」。接入后展开「机器级 WinHTTP」可授权全机联动。")
				user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
				return nil
			}
		}
		if !finishReplacedDesktop(lease == installHeld && same) && desktopInstall == "resume" {
			return nil
		}
	}
	guard, err := acquireInstance()
	if errors.Is(err, errAlreadyRunning) {
		log.Printf("邻桌已在运行，已切换到现有窗口 (pid=%d)", os.Getpid())
		return nil
	}
	if err != nil {
		return err
	}
	defer guard.release()
	profile := filepath.Join(cache, "Linzhuo", "WebView2")
	if err := os.MkdirAll(profile, 0700); err != nil {
		return fmt.Errorf("无法准备本机应用目录：%w", err)
	}
	ensureWebViewBrowserArgs()
	capture.BoostAppPriority()
	if dpi := user32.NewProc("SetProcessDpiAwarenessContext"); dpi.Find() == nil {
		const perMonitorV2 = ^uintptr(3)
		_, _, _ = dpi.Call(perMonitorV2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go update.CleanupOldStages()
	go host.CleanupClipboardCache()
	relayReport := diag.NewRelayReport(update.BuildVersion, update.BuildID)
	defer relayReport.Close()
	var windowMu sync.Mutex
	var activeWindow webview.WebView
	var activeHWND uintptr

	launchURL, desktopHost, stop, err := viewer.StartDesktopWithOptions(ctx, viewer.DesktopOptions{
		ServiceBridge:    &winServiceBridge{},
		ReportRelay:      relayReport.Record,
		ReportRelayState: relayReport.RecordState,
		OnBringToFront: func() {
			windowMu.Lock()
			w := activeWindow
			h := activeHWND
			windowMu.Unlock()
			if w != nil && h != 0 {
				w.Dispatch(func() { restoreFromTray(h) })
			}
		},
	})
	if err != nil {
		return fmt.Errorf("无法启动本机界面：%w", err)
	}
	defer stop()

	width, height, minWidth, minHeight := windowSizes()
	window := newWinWebView(webview.WebViewOptions{
		DataPath:  profile,
		AutoFocus: true,
		WindowOptions: webview.WindowOptions{
			Title:  appTitle,
			Width:  width,
			Height: height,
			Center: true,
			IconId: 1,
		},
	})
	if window == nil {
		return errors.New("无法打开邻桌窗口。请重新启动应用，或修复 Microsoft Edge WebView2 Runtime 后再试。")
	}
	defer window.Destroy()
	window.SetSize(minWidth, minHeight, webview.HintMin)
	if err := installWindowFrame(window); err != nil {
		return err
	}
	if err := bindFullscreen(window); err != nil {
		return err
	}
	if err := bindClipboard(window, launchURL); err != nil {
		return err
	}
	if err := bindAutoStart(window, launchURL); err != nil {
		return err
	}
	stopKeyboardHook, err := bindKeyboardHook(window)
	if err != nil {
		return err
	}
	defer stopKeyboardHook()
	stopUpdate, updater, err := bindUpdate(ctx, window, launchURL, desktopHost)
	if err != nil {
		return err
	}
	desktopHost.SetUpdater(updater)
	defer stopUpdate()
	if desktopHost.StartWindowsHostIfReady() {
		log.Printf("[host] Windows 启动时自动开启被控模式")
	}
	startAutoSyncLocalService(ctx, desktopHost)
	hwnd := uintptr(window.Window())
	windowMu.Lock()
	activeWindow = window
	activeHWND = hwnd
	windowMu.Unlock()
	defer func() {
		windowMu.Lock()
		activeWindow = nil
		activeHWND = 0
		windowMu.Unlock()
	}()
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	guard.watch(stopWatch,
		func() { window.Dispatch(func() { restoreFromTray(hwnd) }) },
		func() { window.Dispatch(func() { quitApp(hwnd) }) },
		updater.saveForServiceUpdate,
	)
	if hasMinimizedArg(os.Args[1:]) {
		hideToTray(hwnd)
	}
	window.Navigate(launchURL)
	window.Run()
	return nil
}

func bindClipboard(window webview.WebView, launchURL string) error {
	_, key, found := strings.Cut(launchURL, "#desktop=")
	if !found || key == "" {
		return errors.New("无法初始化本机剪贴板")
	}
	device, err := input.New()
	if err != nil {
		return fmt.Errorf("无法初始化本机剪贴板：%w", err)
	}
	return window.Bind("lanremoteClipboard", func(action, text, capability string) (string, error) {
		if subtle.ConstantTimeCompare([]byte(key), []byte(capability)) != 1 {
			return "", errors.New("请在当前远控窗口操作剪贴板")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		switch action {
		case "paste-snapshot", "write-if-current":
			res, err := clipboardTextAction(ctx, device, action, text)
			if err != nil {
				log.Printf("[clipboard] 本机 %s 失败: %v", action, err)
			}
			return res, err
		case "seq":
			return strconv.FormatUint(device.ClipboardSeq(), 10), nil
		case "has-files":
			if device.ClipboardHasFiles() {
				return "1", nil
			}
			return "0", nil
		case "has-image":
			if device.ClipboardHasImage() {
				return "1", nil
			}
			return "0", nil
		case "read":
			got, err := device.ClipboardRead(ctx)
			if err != nil {
				log.Printf("[clipboard] 本机读取失败: %v", err)
			}
			return got, err
		case "write-report":
			err := device.ClipboardWriteReport(ctx, text)
			if err != nil {
				log.Printf("[clipboard] 复制本机诊断报告失败 (%d bytes): %v", len(text), err)
			}
			return "", err
		case "write":
			err := device.ClipboardWrite(ctx, text)
			if err != nil {
				log.Printf("[clipboard] 本机写入失败: %v", err)
			}
			return "", err
		default:
			return "", errors.New("剪贴板操作无效")
		}
	})
}

type clipboardTextDevice interface {
	ClipboardPasteSnapshot(context.Context, uint32, bool) (uint32, string, string, error)
	ClipboardWriteIfCurrent(context.Context, string, uint32) (bool, uint32, error)
}

// Called only after bindClipboard validates the desktop capability. Keep
// malformed requests and clipboard contents out of errors and logs.
func clipboardTextAction(ctx context.Context, device clipboardTextDevice, action, payload string) (string, error) {
	invalid := errors.New("剪贴板参数无效")
	var request struct {
		ExpectedSeq *string `json:"expectedSeq"`
		Text        *string `json:"text"`
	}
	rawSeq := payload
	switch action {
	case "paste-snapshot":
	case "write-if-current":
		// Allow for escaped JSON code units while bounding the decoded text.
		if len(payload) > 6*input.MaxClipboardBytes+256 || json.Unmarshal([]byte(payload), &request) != nil ||
			request.ExpectedSeq == nil || request.Text == nil || len(*request.Text) > input.MaxClipboardBytes {
			return "", invalid
		}
		rawSeq = *request.ExpectedSeq
	default:
		return "", invalid
	}
	// "" means no sequence is known yet. "0" is a real Windows value: the
	// clipboard has not changed since boot.
	var expected uint32
	known := rawSeq != ""
	if known {
		n, err := strconv.ParseUint(rawSeq, 10, 32)
		if err != nil {
			return "", invalid
		}
		expected = uint32(n)
	}
	var reply struct {
		Seq     string `json:"seq"`
		Kind    string `json:"kind,omitempty"`
		Text    string `json:"text,omitempty"`
		Skipped *bool  `json:"skipped,omitempty"`
	}
	var seq uint32
	var err error
	reported := false
	if action == "paste-snapshot" {
		seq, reply.Kind, reply.Text, err = device.ClipboardPasteSnapshot(ctx, expected, known)
		reported = true
		if strings.HasPrefix(update.BuildID, "trial-") {
			diag.CountPasteCheck(reply.Kind, err != nil)
			if err == nil && seq == 0 {
				diag.CountZeroSequence()
			}
		}
	} else {
		skipped := true
		if known {
			skipped, seq, err = device.ClipboardWriteIfCurrent(ctx, *request.Text, expected)
			reported = true
		}
		reply.Skipped = &skipped
	}
	if err != nil {
		return "", err
	}
	if reported {
		reply.Seq = strconv.FormatUint(uint64(seq), 10)
	}
	data, err := json.Marshal(reply)
	return string(data), err
}

func showError(message string) {
	const errorIcon = 0x10
	title, _ := windows.UTF16PtrFromString(appTitle)
	text, _ := windows.UTF16PtrFromString(message)
	_, _, _ = user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), errorIcon)
}

func desktopLogPath(cache string) string {
	return filepath.Join(cache, "Linzhuo", "logs", "linzhuo.log")
}

// ensureWebViewBrowserArgs configures WebView2 startup flags:
//   - --use-fake-ui-for-media-stream: auto-grant local mic stream without popup.
//   - --disable-features=CalculateNativeWinOcclusion: prevent Win11 frameless
//     (WM_NCCALCSIZE) windows from staying stuck occluded/black after minimize -> restore.
func ensureWebViewBrowserArgs() {
	flags := []string{
		"--use-fake-ui-for-media-stream",
		"--disable-features=CalculateNativeWinOcclusion",
	}
	current := strings.TrimSpace(os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"))
	for _, flag := range flags {
		if strings.Contains(current, flag) {
			continue
		}
		if current == "" {
			current = flag
		} else {
			current += " " + flag
		}
	}
	_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", current)
}

func initDesktopLog(cache, webviewVersion string) func() {
	logPath := desktopLogPath(cache)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return func() {}
	}
	diag.SetLogFile(logPath)
	disk := newDesktopLogWriter(&rotatingLog{path: logPath, mode: 0o600})
	sink := diag.CaptureWriter(disk)
	log.SetOutput(sink)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))
	log.Printf("=== Linzhuo %s 启动 (pid=%d webview2=%s logIO=async build=%s) ===", update.BuildVersion, os.Getpid(), webviewVersion, update.BuildID)
	return func() {
		log.Printf("=== Linzhuo 退出 (pid=%d) ===", os.Getpid())
		disk.drain(logDrainTimeout)
	}
}
