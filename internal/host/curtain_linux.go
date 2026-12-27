package host

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"

	"lanremote/internal/linuxdesktop"
)

// Permit the owner to configure the opt-in on the ordinary X11 desktop.
// A session still needs an authenticated private X server and a real seat.
func curtainSupported() bool {
	return !linuxdesktop.IsWayland() && canLockOnDisconnect()
}

func prepareCurtain(service bool, device inputDevice) (curtainPlatform, error) {
	if service || !curtainSupported() {
		return curtainPlatform{}, curtainUnavailable("Linux 保密屏需要非 root 机主的本机 X11 登录会话及系统锁屏服务。")
	}
	if !linuxdesktop.XvfbRequested() {
		return curtainPlatform{}, curtainUnavailable("请让机主在独立 Xvfb 桌面中以 LINZHUO_XVFB_CURTAIN=1 启动邻桌。普通桌面无法开启保密屏。")
	}
	input, ok := device.(interface{ Xvfb() *linuxdesktop.Xvfb })
	if !ok || input.Xvfb() == nil {
		return curtainPlatform{}, curtainUnavailable("未确认机主独享的单屏 Xvfb。请检查私有 Xauthority、禁用 TCP 监听及显示配置。")
	}
	video := input.Xvfb().VideoCheck()
	if !video() {
		return curtainPlatform{}, curtainUnavailable("无法确认采集和键鼠均连接到同一台 Xvfb。请检查 XRes 1.2、访问控制及远程画面。")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	bus, err := openLoginBus(ctx)
	if err != nil {
		return curtainPlatform{}, curtainUnavailable("无法访问系统锁屏服务，请让机主检查系统 D-Bus。")
	}
	defer bus.Close()
	target, err := bindLoginSession(ctx, bus, uint32(os.Getuid()), "x11", os.Getenv("XDG_SESSION_ID"))
	if err != nil || !hasPhysicalSeat(ctx, bus, target.path) {
		return curtainPlatform{}, curtainUnavailable("未确认机主的本机活动 X11 桌面。请从已登录的实体桌面启动邻桌。")
	}
	return isolatedCurtain(video, target.curtainLocked, target.curtainLock), nil
}

func hasPhysicalSeat(ctx context.Context, bus loginBus, path dbus.ObjectPath) bool {
	var seat dbus.Variant
	obj := bus.Object(loginService, path)
	if err := obj.CallWithContext(ctx, loginProperties+".Get", 0, loginSession, "Seat").Store(&seat); err != nil {
		return false
	}
	pair, ok := seat.Value().([]any)
	if !ok || len(pair) != 2 {
		return false
	}
	name, _ := pair[0].(string)
	return name != ""
}

// Keep referring to the original physical session, never to a new foreground
// user or another seat. A failed read cannot be interpreted as still locked.
func (target linuxLockTarget) curtainLocked() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	bus, err := openLoginBus(ctx)
	if err != nil {
		return false, err
	}
	defer bus.Close()
	now, locked, err := inspectLoginSession(ctx, bus.Object(loginService, target.path), target.uid, target.desktop)
	if err != nil || now != target {
		return false, errors.New("无法确认原本机登录会话")
	}
	return locked, nil
}

func (target linuxLockTarget) curtainLock() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	bus, err := openLoginBus(ctx)
	if err != nil {
		return errors.New("无法访问本机锁屏服务")
	}
	defer bus.Close()
	if target.lock(ctx, bus) != nil {
		return errors.New("未确认本机桌面已锁定")
	}
	return nil
}

func isolatedCurtain(video func() bool, locked func() (bool, error), lock func() error) curtainPlatform {
	// The shared guard checks valid both before and during activation. Only
	// run may signal readiness, and only after a confirmed system lock.
	var armed atomic.Bool
	lockOnce := sync.OnceValue(lock)
	valid := func() bool {
		if armed.Load() {
			if yes, err := locked(); err != nil || !yes {
				return false
			}
		}
		return video()
	}
	return curtainPlatform{
		valid: valid,
		lock: func() error {
			if err := lockOnce(); err != nil {
				return err
			}
			// An owner who unlocked to retake control must not be locked
			// out again by the disconnect cleanup.
			if yes, err := locked(); err != nil || !yes {
				return errors.New("现场已解锁或无法确认原会话，未重复锁屏")
			}
			return nil
		},
		run: func(ctx context.Context, _ string, ready func(int), stop func(string)) error {
			if err := lockOnce(); err != nil {
				return err
			}
			armed.Store(true)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// The common guard calls valid before sending verification
			// and periodically afterwards, including while awaiting input.
			ready(1)
			timer := time.NewTimer(15 * time.Minute)
			defer timer.Stop()
			select {
			case <-ctx.Done():
			case <-timer.C:
				stop("虚拟桌面保密会话已达 15 分钟")
			}
			return nil
		},
	}
}
