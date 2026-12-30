//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework WebKit -framework CoreGraphics -framework Foundation

#include <stdlib.h>
#include "webview_darwin.h"
*/
import "C"

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"lanremote/assets"
	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/update"
	"lanremote/internal/viewer"
)

const appTitle = "邻桌 Linzhuo"

type nativeShortcut struct {
	VK    uint32 `json:"vk"`
	Ctrl  bool   `json:"ctrl"`
	Alt   bool   `json:"alt"`
	Shift bool   `json:"shift"`
	Meta  bool   `json:"meta"`
}

type macBridgeState struct {
	desktopKey string
	cacheDir   string
	clipDevice *input.Controller
	updater    *desktopUpdater
}

var (
	bridgeMu           sync.RWMutex
	bridgeState        *macBridgeState
	macLaunchStart     = time.Now()
	macScreenPrompts   atomic.Int32
	macAccessPrompts   atomic.Int32
	macPermProbeMu     sync.Mutex
	macPermProbeLast   time.Time
	macPermProbeActive bool
)

const macBundleID = "cn.zj-ai.linzhuo"

type macPermProbeResult struct {
	Screen bool   `json:"screen"`
	Access bool   `json:"access"`
	Detail string `json:"detail"`
}

func main() {
	if handled, err := maybeRunMCPMode(os.Args[1:]); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "--probe-permissions" {
		screenOK, accessOK := capture.PlatformPermissions()
		_ = json.NewEncoder(os.Stdout).Encode(macPermProbeResult{
			Screen: screenOK,
			Access: accessOK,
			Detail: capture.PlatformPermissionsDetail(),
		})
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := run(); err != nil {
		showMacError(err.Error())
		os.Exit(1)
	}
}

// probeFreshMacPermissions launches a short-lived child of the current binary
// to read macOS TCC without this process's stale WindowServer/TCC cache.
// On macOS 12+, checking Screen Recording in System Settings does not update
// CGPreflightScreenCaptureAccess() inside an already-running process until relaunch.
func probeFreshMacPermissions() (macPermProbeResult, bool) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return macPermProbeResult{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "--probe-permissions").Output()
	if err != nil {
		return macPermProbeResult{}, false
	}
	var res macPermProbeResult
	if err := json.Unmarshal(out, &res); err != nil {
		return macPermProbeResult{}, false
	}
	return res, true
}

func probeMacPermissionsAfterFocus() {
	screenOK, _ := capture.PlatformPermissions()
	if screenOK || capture.ScreenPermissionPendingRestart() {
		return
	}
	macPermProbeMu.Lock()
	if macPermProbeActive || time.Since(macPermProbeLast) < 2500*time.Millisecond {
		macPermProbeMu.Unlock()
		return
	}
	macPermProbeActive = true
	macPermProbeLast = time.Now()
	macPermProbeMu.Unlock()
	defer func() {
		macPermProbeMu.Lock()
		macPermProbeActive = false
		macPermProbeMu.Unlock()
	}()

	res, ok := probeFreshMacPermissions()
	if !ok {
		return
	}
	if res.Screen {
		capture.SetScreenPermissionPendingRestart(true)
		log.Printf("[perm] 切回窗口检测到系统已勾选「屏幕录制」，需重启邻桌生效 (fresh=[%s])", res.Detail)
	}
}

func resolveMacAppTarget() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	// .../Linzhuo.app/Contents/MacOS/Linzhuo -> .../Linzhuo.app
	cur := exe
	for i := 0; i < 4; i++ {
		if strings.HasSuffix(strings.ToLower(cur), ".app") {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return exe
}

func relaunchMacApp(resetTCC bool) {
	target := resolveMacAppTarget()
	if target == "" {
		return
	}
	pid := os.Getpid()
	log.Printf("[perm] 正在重启邻桌使 macOS 权限生效 (resetTCC=%v): %s", resetTCC, target)
	resetCmd := ""
	if resetTCC {
		resetCmd = `/usr/bin/tccutil reset ScreenCapture cn.zj-ai.linzhuo 2>/dev/null || true
/usr/bin/tccutil reset Accessibility cn.zj-ai.linzhuo 2>/dev/null || true
`
	}
	var launchCmd string
	if strings.HasSuffix(strings.ToLower(target), ".app") {
		launchCmd = `/usr/bin/open -n "$2"`
	} else {
		launchCmd = `"$2" >/dev/null 2>&1 &`
	}
	script := `PID="$1"
i=0
while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 60 ]; do
  sleep 0.1
  i=$((i + 1))
done
` + resetCmd + launchCmd
	cmd := exec.Command("/bin/sh", "-c", script, "_", strconv.Itoa(pid), target)
	if err := cmd.Start(); err != nil {
		log.Printf("[perm] 启动重启脚本失败: %v", err)
		return
	}
	_ = cmd.Process.Release()
	C.linzhuoMacQuit()
}

func run() error {
	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法打开本机应用目录：%w", err)
	}
	closeLog := initDesktopLog(cache)
	defer closeLog()

	guard, err := acquireMacInstance(cache)
	if errors.Is(err, errAlreadyRunning) {
		log.Printf("邻桌已在运行，已切换到现有窗口 (pid=%d)", os.Getpid())
		return nil
	}
	if err != nil {
		return err
	}
	defer guard.release()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go update.CleanupOldStages()
	go host.CleanupClipboardCache()

	macLaunchStart = time.Now()
	launchURL, desktopHost, stop, err := viewer.StartDesktopWithOptions(ctx, viewer.DesktopOptions{
		OnBringToFront: func() { C.linzhuoMacRestoreWindow() },
	})
	if err != nil {
		return fmt.Errorf("无法启动本机界面：%w", err)
	}
	defer stop()
	log.Printf("[startup] StartDesktop 就绪 (%dms) perms=[%s]", time.Since(macLaunchStart).Milliseconds(), capture.PlatformPermissionsDetail())
	if desktopHost.StartDarwinHostIfReady() {
		log.Printf("[startup] macOS 权限已就绪，自动开启被控模式")
	}

	_, desktopKey, ok := strings.Cut(launchURL, "#desktop=")
	if !ok || desktopKey == "" {
		return errors.New("无法初始化本机界面密钥")
	}

	clipDev, err := input.New()
	if err != nil {
		log.Printf("[clipboard] 本机输入/剪贴板初始化告警: %v", err)
	}

	updater := newDesktopUpdater(ctx, desktopKey, desktopHost, func() {
		C.linzhuoMacQuit()
	})
	updater.saveSessions = func() {
		script := C.CString("window.linzhuoSaveSessionsForUpdate?.(true)")
		defer C.free(unsafe.Pointer(script))
		C.linzhuoMacEvalJS(script)
	}
	desktopHost.SetUpdater(updater)
	defer updater.close()

	bridgeMu.Lock()
	bridgeState = &macBridgeState{
		desktopKey: desktopKey,
		cacheDir:   cache,
		clipDevice: clipDev,
		updater:    updater,
	}
	bridgeMu.Unlock()
	defer func() {
		bridgeMu.Lock()
		bridgeState = nil
		bridgeMu.Unlock()
	}()

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	guard.watch(stopWatch,
		func() { C.linzhuoMacRestoreWindow() },
		func() { C.linzhuoMacQuit() },
	)

	iconPNG, _ := assets.Brand.ReadFile("brand/linzhuo-app-icon.png")
	cURL := C.CString(launchURL)
	defer C.free(unsafe.Pointer(cURL))

	var iconPtr *C.uint8_t
	var iconLen C.size_t
	if len(iconPNG) > 0 {
		cIcon := C.CBytes(iconPNG)
		defer C.free(cIcon)
		iconPtr = (*C.uint8_t)(cIcon)
		iconLen = C.size_t(len(iconPNG))
	}

	startMin := C.int(0)
	if hasMinimizedArg(os.Args[1:]) {
		startMin = 1
	}

	log.Printf("[startup] 正在打开 macOS 窗口与 WebView (%dms)", time.Since(macLaunchStart).Milliseconds())
	C.linzhuoMacRun(cURL, iconPtr, iconLen, startMin)
	return nil
}

func showMacError(message string) {
	cTitle := C.CString(appTitle)
	cMsg := C.CString(message)
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cMsg))
	C.linzhuoMacShowError(cTitle, cMsg)
}

func desktopLogPath(cache string) string {
	return filepath.Join(cache, "Linzhuo", "logs", "linzhuo.log")
}

func initDesktopLog(cache string) func() {
	logPath := desktopLogPath(cache)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return func() {}
	}
	if info, err := os.Stat(logPath); err == nil && info.Size() > 2<<20 {
		_ = os.Remove(logPath + ".old")
		_ = os.Rename(logPath, logPath+".old")
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return func() {}
	}
	diag.SetLogFile(logPath)
	sink := diag.CaptureWriter(file)
	log.SetOutput(sink)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))
	log.Printf("=== Linzhuo %s macOS 启动 (pid=%d arch=%s) ===", update.BuildVersion, os.Getpid(), runtime.GOARCH)
	return func() {
		log.Printf("=== Linzhuo macOS 退出 (pid=%d) ===", os.Getpid())
		_ = file.Close()
	}
}

type bridgeRequest struct {
	ID   int64             `json:"id"`
	Name string            `json:"name"`
	Args []json.RawMessage `json:"args"`
}

//export linzhuoGoWebEvent
func linzhuoGoWebEvent(kind *C.char, detail *C.char) {
	k := C.GoString(kind)
	d := C.GoString(detail)
	if k == "windowFocus" {
		go probeMacPermissionsAfterFocus()
		return
	}
	if d != "" {
		log.Printf("[webview] %s (%dms): %s", k, time.Since(macLaunchStart).Milliseconds(), d)
	} else {
		log.Printf("[webview] %s (%dms)", k, time.Since(macLaunchStart).Milliseconds())
	}
}

//export linzhuoGoBridgeMessage
func linzhuoGoBridgeMessage(raw *C.char) {
	msg := C.GoString(raw)
	go handleBridgeMessage(msg)
}

//export linzhuoGoSwitchSession
func linzhuoGoSwitchSession(dir *C.char) {
	d := C.GoString(dir)
	js := fmt.Sprintf("window.__linzhuoSwitchSession && window.__linzhuoSwitchSession(%q)", d)
	cJS := C.CString(js)
	defer C.free(unsafe.Pointer(cJS))
	C.linzhuoMacEvalJS(cJS)
}

//export linzhuoGoNativeKey
func linzhuoGoNativeKey(code *C.char, down C.int) {
	c := C.GoString(code)
	js := fmt.Sprintf("window.__linzhuoNativeKey && window.__linzhuoNativeKey(%q, %t)", c, down != 0)
	cJS := C.CString(js)
	defer C.free(unsafe.Pointer(cJS))
	C.linzhuoMacEvalJS(cJS)
}

func replyBridge(id int64, val any, err error) {
	if err != nil {
		cErr := C.CString(err.Error())
		defer C.free(unsafe.Pointer(cErr))
		C.linzhuoMacBridgeReply(C.int64_t(id), 0, cErr)
		return
	}
	encoded, mErr := json.Marshal(val)
	if mErr != nil {
		cErr := C.CString(mErr.Error())
		defer C.free(unsafe.Pointer(cErr))
		C.linzhuoMacBridgeReply(C.int64_t(id), 0, cErr)
		return
	}
	cPay := C.CString(string(encoded))
	defer C.free(unsafe.Pointer(cPay))
	C.linzhuoMacBridgeReply(C.int64_t(id), 1, cPay)
}

func argString(args []json.RawMessage, idx int) string {
	if idx >= len(args) {
		return ""
	}
	var s string
	_ = json.Unmarshal(args[idx], &s)
	return s
}

func argBool(args []json.RawMessage, idx int) bool {
	if idx >= len(args) {
		return false
	}
	var b bool
	_ = json.Unmarshal(args[idx], &b)
	return b
}

func handleBridgeMessage(raw string) {
	var req bridgeRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return
	}
	bridgeMu.RLock()
	st := bridgeState
	bridgeMu.RUnlock()
	if st == nil {
		replyBridge(req.ID, nil, errors.New("邻桌正在关闭"))
		return
	}

	switch req.Name {
	case "lanremoteWindow":
		act := argString(req.Args, 0)
		switch act {
		case "drag":
			// Already handled synchronously on the main thread in WKScriptMessageHandler.
			replyBridge(req.ID, false, nil)
		case "open-logs":
			logPath := desktopLogPath(st.cacheDir)
			_ = exec.Command("/usr/bin/open", "-R", logPath).Start()
			replyBridge(req.ID, false, nil)
		case "open-vbcable":
			_ = exec.Command("/usr/bin/open", "https://existential.audio/blackhole/").Start()
			replyBridge(req.ID, false, nil)
		case "open-privacy-screen":
			_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
			replyBridge(req.ID, false, nil)
		case "open-privacy-accessibility":
			_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Start()
			replyBridge(req.ID, false, nil)
		case "open-privacy-mic":
			_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone").Start()
			replyBridge(req.ID, false, nil)
		case "request-privacy-screen":
			screenOK, _ := capture.PlatformPermissions()
			if !screenOK {
				if fresh, ok := probeFreshMacPermissions(); ok && fresh.Screen {
					capture.SetScreenPermissionPendingRestart(true)
					log.Printf("[perm] 屏幕录制已在系统中勾选，标记需重启生效 (fresh=[%s])", fresh.Detail)
					replyBridge(req.ID, true, nil)
					return
				}
				attempt := macScreenPrompts.Add(1)
				granted := capture.RequestScreenPermission()
				log.Printf("[perm] 请求屏幕录制授权 attempt=%d granted=%v detail=[%s]", attempt, granted, capture.PlatformPermissionsDetail())
				if !granted && attempt >= 2 {
					_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
				}
			} else {
				_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
			}
			replyBridge(req.ID, false, nil)
		case "request-privacy-accessibility":
			_, accessOK := capture.PlatformPermissions()
			if !accessOK {
				attempt := macAccessPrompts.Add(1)
				granted := capture.RequestAccessibilityPermission()
				log.Printf("[perm] 请求辅助功能授权 attempt=%d granted=%v detail=[%s]", attempt, granted, capture.PlatformPermissionsDetail())
				if !granted && attempt >= 2 {
					_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Start()
				}
			} else {
				_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Start()
			}
			replyBridge(req.ID, false, nil)
		case "relaunch":
			replyBridge(req.ID, true, nil)
			go relaunchMacApp(false)
		case "reset-privacy-relaunch":
			replyBridge(req.ID, true, nil)
			go relaunchMacApp(true)
		default:
			cAct := C.CString(act)
			zoomed := C.linzhuoMacWindowAction(cAct) != 0
			C.free(unsafe.Pointer(cAct))
			replyBridge(req.ID, zoomed, nil)
		}

	case "lanremoteFullscreen":
		active := argBool(req.Args, 0)
		v := C.int(0)
		if active {
			v = 1
		}
		ok := C.linzhuoMacSetFullscreen(v) != 0
		replyBridge(req.ID, ok, nil)

	case "lanremoteClipboard":
		action := argString(req.Args, 0)
		text := argString(req.Args, 1)
		capKey := argString(req.Args, 2)
		if subtle.ConstantTimeCompare([]byte(st.desktopKey), []byte(capKey)) != 1 {
			replyBridge(req.ID, "", errors.New("请在当前远控窗口操作剪贴板"))
			return
		}
		if st.clipDevice == nil {
			replyBridge(req.ID, "", errors.New("本机剪贴板暂不可用"))
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		switch action {
		case "seq":
			replyBridge(req.ID, strconv.FormatUint(st.clipDevice.ClipboardSeq(), 10), nil)
		case "has-files":
			if st.clipDevice.ClipboardHasFiles() {
				replyBridge(req.ID, "1", nil)
			} else {
				replyBridge(req.ID, "0", nil)
			}
		case "read":
			got, err := st.clipDevice.ClipboardRead(ctx)
			replyBridge(req.ID, got, err)
		case "write-report":
			err := st.clipDevice.ClipboardWriteReport(ctx, text)
			if err != nil {
				log.Printf("[clipboard] 复制本机诊断报告失败 (%d bytes): %v", len(text), err)
			}
			replyBridge(req.ID, "", err)
		case "write":
			err := st.clipDevice.ClipboardWrite(ctx, text)
			replyBridge(req.ID, "", err)
		default:
			replyBridge(req.ID, "", errors.New("剪贴板操作无效"))
		}

	case "linzhuoAutoStart":
		action := argString(req.Args, 0)
		capKey := argString(req.Args, 1)
		if subtle.ConstantTimeCompare([]byte(st.desktopKey), []byte(capKey)) != 1 {
			replyBridge(req.ID, false, errors.New("请在当前邻桌窗口修改设置"))
			return
		}
		switch action {
		case "status":
			replyBridge(req.ID, isAutoStartEnabled(), nil)
		case "enable":
			if err := setAutoStart(true); err != nil {
				replyBridge(req.ID, isAutoStartEnabled(), err)
				return
			}
			replyBridge(req.ID, true, nil)
		case "disable":
			if err := setAutoStart(false); err != nil {
				replyBridge(req.ID, isAutoStartEnabled(), err)
				return
			}
			replyBridge(req.ID, false, nil)
		default:
			replyBridge(req.ID, false, errors.New("无效的自启操作"))
		}

	case "lanremoteKeyboardHook":
		active := argBool(req.Args, 0)
		v := C.int(0)
		if active {
			v = 1
		}
		ok := C.linzhuoMacSetKeyboardHook(v) != 0
		replyBridge(req.ID, ok, nil)

	case "lanremoteSwitchShortcuts":
		var prev, next nativeShortcut
		if len(req.Args) >= 1 {
			_ = json.Unmarshal(req.Args[0], &prev)
		}
		if len(req.Args) >= 2 {
			_ = json.Unmarshal(req.Args[1], &next)
		}
		boolToInt := func(b bool) C.int {
			if b {
				return 1
			}
			return 0
		}
		C.linzhuoMacSetSwitchShortcuts(
			C.LinzhuoShortcutSpec{
				vk: C.uint32_t(prev.VK), ctrl: boolToInt(prev.Ctrl), alt: boolToInt(prev.Alt),
				shift: boolToInt(prev.Shift), meta: boolToInt(prev.Meta),
			},
			C.LinzhuoShortcutSpec{
				vk: C.uint32_t(next.VK), ctrl: boolToInt(next.Ctrl), alt: boolToInt(next.Alt),
				shift: boolToInt(next.Shift), meta: boolToInt(next.Meta),
			},
		)
		replyBridge(req.ID, true, nil)

	case "linzhuoUpdate":
		action := argString(req.Args, 0)
		capKey := argString(req.Args, 1)
		if st.updater == nil {
			replyBridge(req.ID, host.UpdateStatus{State: "unconfigured", CurrentVersion: update.BuildVersion}, nil)
			return
		}
		res, err := st.updater.action(action, capKey)
		replyBridge(req.ID, res, err)

	default:
		replyBridge(req.ID, nil, fmt.Errorf("未知桌面桥接操作：%s", req.Name))
	}
}
