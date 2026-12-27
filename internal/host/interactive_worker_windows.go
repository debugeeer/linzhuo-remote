//go:build windows

package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"lanremote/internal/capture"
	"lanremote/internal/pairing"
)

// The agent owns the consent dialog and the lifetime of its child. Independently
// check that Windows actually started us as the owner's non-elevated desktop.
func interactiveWorkerAllowed() bool {
	if capture.IsRunningAsSystem() || elevatedDesktop() || windows.RtlGetVersion().MajorVersion < 10 {
		return false
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	if admin, err := windows.Token(0).IsMember(admins); err != nil || admin {
		return false
	}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil {
		return false
	}
	info, ok := readSessionInfo(session)
	if !ok {
		return false
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	owner, err := pairingOwnerSID(key)
	key.Close()
	if err != nil || owner == "" {
		return false
	}
	user, err := validateDesktopToken(windows.GetCurrentProcessToken(), owner, session, false)
	return err == nil &&
		info.allowsApproval(windows.WTSGetActiveConsoleSessionId(), owner, user.sid, capture.ActiveInputDesktop())
}

func interactiveWorkerOptions(r *bufio.Reader) (Options, netip.Addr, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return Options{}, netip.Addr{}, errors.New("缺少临时桌面连接参数")
	}
	lock := bytes.HasSuffix(line, []byte(" lock-on-disconnect\n"))
	if lock {
		line = append(bytes.TrimSuffix(line, []byte(" lock-on-disconnect\n")), '\n')
	}
	denyFiles := bytes.HasSuffix(line, []byte(" deny-files\n"))
	if denyFiles {
		line = bytes.TrimSuffix(line, []byte(" deny-files\n"))
	}
	var localText, peerText string
	_, scanErr := fmt.Fscanln(bytes.NewReader(line), &localText, &peerText)
	local, localErr := netip.ParseAddr(localText)
	peer, peerErr := netip.ParseAddr(peerText)
	local, peer = local.Unmap(), peer.Unmap()
	if scanErr != nil || localErr != nil || peerErr != nil || local.BitLen() != peer.BitLen() ||
		!pairing.IsLocal(local) || !pairing.IsLocal(peer) || local.IsLoopback() || peer.IsLoopback() || local == peer {
		return Options{}, netip.Addr{}, errors.New("临时桌面需要两台设备的私网地址")
	}
	return Options{
		policy: &policyStore{report: AccessReport{LockOnDisconnect: lock, AccessPolicy: AccessPolicy{
			Mode: "strict", DenyFiles: denyFiles, DenyLogs: true, DenyUpdates: true,
		}}},
		Listen:        netip.AddrPortFrom(local, 0),
		NetworkScope:  pairing.ScopeCustom,
		AllowedCIDRs:  []netip.Prefix{netip.PrefixFrom(peer, peer.BitLen())},
		Encoder:       "auto",
		approvals:     true,
		requireInvite: true,
	}, peer, nil
}

// Only the single-use grant leaves this process. The owner's token remains
// private, so the controller cannot administer this host or request more grants.
func interactiveGrant(h *host, peer netip.Addr) (pairing.Invite, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil || h.grant != nil || h.active != nil {
		return pairing.Invite{}, errors.New("临时桌面连接已失效或已发出")
	}
	token, err := h.issueGrant(rand.Text(), peer)
	if err != nil {
		return pairing.Invite{}, err
	}
	invite := h.invite
	invite.Token = token
	return invite, nil
}

// RunInteractiveDesktop handles exactly one approved connection. The service
// closes stdin when revoked. The worker never publishes a discovery record.
func RunInteractiveDesktop() error {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		if kind, err := windows.GetFileType(windows.Handle(f.Fd())); err != nil || kind != windows.FILE_TYPE_PIPE {
			return errors.New("临时桌面需要服务管道")
		}
	}
	reader := bufio.NewReader(os.Stdin)
	options, peer, err := interactiveWorkerOptions(reader)
	if err != nil {
		return err
	}
	if !interactiveWorkerAllowed() {
		return errors.New("请在机主已解锁的普通桌面确认")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		cancel()
	}()
	options.FFmpeg = locateExistingFFmpeg()
	if options.FFmpeg == "" {
		return errors.New("未找到 FFmpeg 视频组件")
	}
	device, stream, err := openHostDesktop(ctx, cancel, options.FFmpeg)
	if err != nil {
		return err
	}
	defer device.Close()
	options.onSession = func(connected bool, _ string) {
		if !connected || ctx.Err() != nil || !interactiveWorkerAllowed() {
			cancel()
			return
		}
		if _, err := fmt.Fprintln(os.Stdout, "connected"); err != nil {
			cancel()
		}
	}
	var expiry *time.Timer
	var readyErr error
	err = serve(ctx, options, device, stream, log.New(io.Discard, "", 0), func(_ pairing.Invite, h *host) {
		invite, err := interactiveGrant(h, peer)
		if err == nil {
			_, err = fmt.Fprintln(os.Stdout, invite.String())
		}
		if err != nil {
			readyErr = err
			cancel()
			return
		}
		// Once /connect consumes the grant, session.negotiate and session.run
		// enforce their own deadlines and always call onSession(false) on exit.
		expiry = time.AfterFunc(grantWindow, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.active == nil {
				h.grant = nil
				cancel()
			}
		})
	})
	if expiry != nil {
		expiry.Stop()
	}
	if readyErr != nil {
		return readyErr
	}
	return err
}
