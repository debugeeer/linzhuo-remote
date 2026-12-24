package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/update"
	"lanremote/internal/viewer"
)

const appTitle = "邻桌 Linzhuo"

var user32 = windows.NewLazySystemDLL("user32.dll")

func main() {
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
	launchURL, desktopHost, stop, err := viewer.StartDesktopWithOptions(ctx, viewer.DesktopOptions{
		ServiceBridge: &winServiceBridge{},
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
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	guard.watch(stopWatch,
		func() { window.Dispatch(func() { restoreFromTray(hwnd) }) },
		func() { window.Dispatch(func() { quitApp(hwnd) }) },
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
		case "seq":
			return strconv.FormatUint(device.ClipboardSeq(), 10), nil
		case "has-files":
			if device.ClipboardHasFiles() {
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
// - --use-fake-ui-for-media-stream: auto-grant local mic stream without popup.
// - --disable-features=CalculateNativeWinOcclusion: prevent Win11 frameless
//   (WM_NCCALCSIZE) windows from staying stuck occluded/black after minimize -> restore.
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
