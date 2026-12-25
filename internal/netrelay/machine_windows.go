package netrelay

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winHTTPDirect = 1 // WINHTTP_ACCESS_TYPE_NO_PROXY
	winHTTPNamed  = 3 // WINHTTP_ACCESS_TYPE_NAMED_PROXY
)

var (
	getMachineProxy = windows.NewLazySystemDLL("winhttp.dll").NewProc("WinHttpGetDefaultProxyConfiguration")
	machineExecute  = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	machinePrompt   atomic.Bool
)

// Raw machine settings stay in this adapter. Neither policy values nor
// unrelated endpoints are forwarded to the local UI or diagnostic logs.
type machineProxy struct {
	access         uint32
	server, bypass string
}

func readMachineProxy() machineProxy {
	var info struct { // WINHTTP_PROXY_INFO
		access         uint32
		server, bypass *uint16
	}
	if getMachineProxy.Find() != nil {
		return machineProxy{}
	}
	ok, _, _ := getMachineProxy.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return machineProxy{}
	}
	if info.server != nil {
		defer freeInternetOption.Call(uintptr(unsafe.Pointer(info.server)))
	}
	if info.bypass != nil {
		defer freeInternetOption.Call(uintptr(unsafe.Pointer(info.bypass)))
	}
	return machineProxy{info.access, windows.UTF16PtrToString(info.server), windows.UTF16PtrToString(info.bypass)}
}

func validMachineTarget(selected string) bool {
	ep, err := netip.ParseAddrPort(selected)
	return err == nil && validLANProxy(ep) && ep.String() == selected
}

func (v machineProxy) status(selected string) (string, string) {
	switch v.access {
	case winHTTPDirect:
		if v.server == "" && v.bypass == "" {
			return "direct", ""
		}
	case winHTTPNamed:
		// A reset would also discard custom bypass rules. Never offer to
		// reset a proxy list or another application's exceptions.
		if validMachineTarget(selected) && v.server == selected && (v.bypass == "" || v.bypass == proxyBypassWindows()) {
			return "matching", selected
		}
	default:
		return "unavailable", ""
	}
	return "other", ""
}

func machineStatus(selected string) (state string, endpoint string) {
	return readMachineProxy().status(selected)
}

type machineResult uint32

const (
	machineFailed     machineResult = 1
	machineCanceled   machineResult = 4
	machinePolicy     machineResult = 5
	machineChanged    machineResult = 6
	machineIdentity   machineResult = 7
	machineInstall    machineResult = 8
	machineInvalid    machineResult = 9
	machineUnreadable machineResult = 10
)

func (r machineResult) Error() string {
	switch r {
	case machineCanceled:
		return "已取消本次操作，未修改全机 WinHTTP 代理。"
	case machinePolicy:
		return "无法排除全机高级代理策略，已保留现有 WinHTTP 设置。"
	case machineChanged:
		return "全机 WinHTTP 设置已变化或包含其他代理、例外规则，请刷新后核对。"
	case machineIdentity:
		return "请从当前电脑登录用户的邻桌桌面端操作，并在 Windows 提示时授予管理员权限。"
	case machineInstall:
		return "请使用安装在 Program Files 中的正式邻桌程序修改全机 WinHTTP 代理。"
	case machineInvalid:
		return "请确认已选择有效的局域网 IPv4 地址和代理端口。"
	case machineUnreadable:
		return "无法确认当前全机 WinHTTP 设置，已停止操作。"
	default:
		return "未能完成并验证全机 WinHTTP 设置，请刷新后核对。"
	}
}

// MachineProxyExitCode communicates only a bounded error category to the
// requesting desktop. Never include netsh output or other proxy settings.
func MachineProxyExitCode(err error) int {
	if err == nil {
		return 0
	}
	if result, ok := err.(machineResult); ok {
		return int(result)
	}
	return int(machineFailed)
}

func (v machineProxy) plan(action, selected string) ([]string, error) {
	if !validMachineTarget(selected) || (action != "sync" && action != "clear") {
		return nil, machineInvalid
	}
	state, _ := v.status(selected)
	switch {
	case state == "unavailable":
		return nil, machineUnreadable
	case action == "sync" && state == "direct":
		return []string{"winhttp", "set", "proxy", "proxy-server=" + selected, "bypass-list=" + proxyBypassWindows()}, nil
	case action == "clear" && state == "matching":
		return []string{"winhttp", "reset", "proxy"}, nil
	default:
		return nil, machineChanged
	}
}

func machineInteractive(elevated bool) bool {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
		session == 0 || session == ^uint32(0) || session != windows.WTSGetActiveConsoleSessionId() {
		return false
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil || user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return false
	}
	member := func(kind windows.WELL_KNOWN_SID_TYPE) bool {
		sid, err := windows.CreateWellKnownSid(kind)
		if err != nil {
			return false
		}
		ok, err := windows.Token(0).IsMember(sid)
		return err == nil && ok
	}
	return member(windows.WinInteractiveSid) && (!elevated || (token.IsElevated() && member(windows.WinBuiltinAdministratorsSid)))
}

// Only elevate the same installed binary. Never accept paths from the UI,
// the command line, the environment, user-writable copies or junctions.
func machineExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", machineInstall
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX64} {
		base, err := windows.KnownFolderPath(id, 0)
		if err != nil || !filepath.IsAbs(base) {
			continue
		}
		for _, dir := range []string{"Linzhuo", "LinzhuoService"} {
			path := filepath.Join(base, dir, "Linzhuo.exe")
			if !strings.EqualFold(exe, path) {
				continue
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err == nil && strings.EqualFold(resolved, path) {
				return path, nil
			}
		}
	}
	return "", machineInstall
}

func setMachine(action, selected string) error {
	if !machineInteractive(false) {
		return machineIdentity
	}
	exe, err := machineExecutable()
	if err != nil {
		return err
	}
	if !validMachineTarget(selected) {
		return machineInvalid
	}
	if _, err := readMachineProxy().plan(action, selected); err != nil && action != "follow" && action != "unfollow" {
		return err
	}
	if !machinePrompt.CompareAndSwap(false, true) {
		return errors.New("已有一次全机 WinHTTP 操作正在等待确认，请先完成或取消该操作。")
	}
	done := make(chan error, 1)
	go func() {
		defer machinePrompt.Store(false)
		done <- requestMachineConfirmation(exe, action, selected)
	}()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		if action == "follow" || action == "unfollow" {
			return nil
		}
		return verifyMachine(action, selected)
	case <-time.After(90 * time.Second):
		// The helper may still be waiting for the user. Retain its handle
		// and the single-operation guard until the process actually exits.
		return errors.New("等待管理员确认超时，操作可能尚未结束。请完成或取消 Windows 提示后刷新状态。")
	}
}

func requestMachineConfirmation(exe, action, selected string) error {
	if userWinHTTP("") != nil {
		return machinePolicy
	}
	process, err := startMachineConfirmation(exe, action, selected)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	event, err := windows.WaitForSingleObject(process, windows.INFINITE)
	if err != nil || event != windows.WAIT_OBJECT_0 {
		return machineFailed
	}
	var code uint32
	if windows.GetExitCodeProcess(process, &code) != nil {
		return machineFailed
	}
	if code != 0 {
		return machineResult(code)
	}
	return nil
}

// Release the shell's COM apartment before waiting for the helper.
func startMachineConfirmation(exe, action, selected string) (windows.Handle, error) {
	if machineExecute.Find() != nil {
		return 0, machineFailed
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err != nil && err != syscall.Errno(1) { // S_FALSE is also success.
		return 0, machineFailed
	}
	defer windows.CoUninitialize()
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	params, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{"--confirm-machine-winhttp", action, selected}))
	if err != nil {
		return 0, machineInvalid
	}
	const noCloseProcess, noAsync, noUI = 0x40, 0x100, 0x400
	var info struct { // SHELLEXECUTEINFOW
		size, mask                        uint32
		hwnd                              uintptr
		verb, file, params, dir           *uint16
		show                              int32
		instance, idList, class, classKey uintptr
		hotKey                            uint32
		icon                              uintptr
		process                           windows.Handle
	}
	info.size, info.mask = uint32(unsafe.Sizeof(info)), noCloseProcess|noAsync|noUI
	info.verb, info.file, info.params, info.dir = verb, file, params, dir
	info.show = windows.SW_SHOWNORMAL
	ok, _, callErr := machineExecute.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 && errors.Is(callErr, windows.ERROR_CANCELLED) {
		return 0, machineCanceled
	}
	if ok == 0 || info.process == 0 {
		return 0, machineFailed
	}
	return info.process, nil
}

func verifyMachine(action, selected string) error {
	after := readMachineProxy()
	if action == "clear" && after == (machineProxy{access: winHTTPDirect}) {
		return nil
	}
	if action == "sync" && after == (machineProxy{winHTTPNamed, selected, proxyBypassWindows()}) {
		return nil
	}
	return machineFailed
}

// ConfirmMachineProxy runs only in the interactive elevated helper. Arguments
// alone never authorize a write, even when this process already has admin rights.
func ConfirmMachineProxy(action, selected string) error {
	if !machineInteractive(true) {
		return machineIdentity
	}
	if _, err := machineExecutable(); err != nil {
		return err
	}
	if action == "follow" || action == "unfollow" {
		return editFollow(action, selected)
	}
	if k, e := readFollowActive(); e != nil || k {
		return machineChanged
	}
	before := readMachineProxy()
	if _, err := before.plan(action, selected); err != nil {
		return err
	}
	if userWinHTTP("") != nil {
		return machinePolicy
	}
	title, _ := windows.UTF16PtrFromString("邻桌 · 确认修改全机 WinHTTP")
	prompt := "将全机 WinHTTP 代理设置为 " + selected + "？"
	if action == "clear" {
		prompt = "清除全机 WinHTTP 代理 " + selected + "，恢复直接连接？"
	}
	message, _ := windows.UTF16PtrFromString(prompt + "\n\n此操作会影响本机所有用户和使用 WinHTTP 的系统服务，断开邻桌后仍会保留这项更改。")
	const idYes = 6
	answer, err := windows.MessageBox(0, message, title, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	if err != nil || answer != idYes {
		return machineCanceled
	}

	system, err := windows.GetSystemDirectory()
	if err != nil || !filepath.IsAbs(system) {
		return machineFailed
	}
	if !machineInteractive(true) {
		return machineIdentity
	}
	if userWinHTTP("") != nil {
		return machinePolicy
	}
	current := readMachineProxy()
	if current != before {
		return machineChanged
	}
	args, err := current.plan(action, selected)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "netsh.exe"), args...)
	cmd.Dir = system
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if cmd.Run() != nil {
		return machineFailed
	}
	return verifyMachine(action, selected)
}
