//go:build windows

package host

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var wtsSendMessage = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSSendMessageW")

func promptInteractiveOwner(ctx context.Context, request ApprovalRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return err
	}
	if err := checkInteractiveOwnerDesktop(); err != nil {
		return err
	}
	return confirmInteractiveRequest(ctx, request, session, windows.WTSGetActiveConsoleSessionId(), sendOwnerPrompt)
}

type ownerPromptSender func(session uint32, title, body string, style, timeout uint32) (uint32, error)

func confirmInteractiveRequest(ctx context.Context, request ApprovalRequest, session, console uint32, send ownerPromptSender) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if session == 0 || session == ^uint32(0) || session != console {
		return errInteractiveDenied
	}
	// Keep the self-reported name on its own line. validComputerName rejects
	// control and format characters, including directional overrides.
	addr, err := netip.ParseAddr(request.Address)
	if err != nil || !validComputerName(request.Name) || strings.ContainsAny(request.Name, "\u2028\u2029") {
		return errors.New("连接请求中的设备信息无效")
	}
	body := fmt.Sprintf("允许以下设备远程控制本机吗？\r\n\r\n来源地址　%s\r\n对方填写的名称　%s\r\n\r\n对方可以查看屏幕、操作键鼠、传输音频和文件，并访问剪贴板。\r\n仅允许本次连接，锁屏即断开。请只允许你认识并信任的设备。", addr.WithZone(""), request.Name)
	const style = windows.MB_YESNO | windows.MB_DEFBUTTON2 | windows.MB_ICONWARNING
	response, err := send(session, "邻桌 · 远程控制请求", body, style, 18)
	// WTSSendMessageW is synchronous. A canceled request cannot receive a grant
	// even if the owner accepted while the remote device was disconnecting.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	switch response {
	case 6: // IDYES
		return nil
	case 32000: // IDTIMEOUT
		return context.DeadlineExceeded
	default:
		return errInteractiveDenied
	}
}

func sendOwnerPrompt(session uint32, title, body string, style, timeout uint32) (uint32, error) {
	t, err := windows.UTF16FromString(title)
	if err != nil {
		return 0, err
	}
	b, err := windows.UTF16FromString(body)
	if err != nil {
		return 0, err
	}
	var response uint32
	// WTSSendMessageW takes UTF-16 byte lengths excluding the trailing NUL.
	ok, _, callErr := wtsSendMessage.Call(0, uintptr(session),
		uintptr(unsafe.Pointer(&t[0])), uintptr(2*(len(t)-1)),
		uintptr(unsafe.Pointer(&b[0])), uintptr(2*(len(b)-1)),
		uintptr(style), uintptr(timeout), uintptr(unsafe.Pointer(&response)), 1)
	if ok == 0 {
		return 0, fmt.Errorf("WTSSendMessageW: %w", callErr)
	}
	return response, nil
}
