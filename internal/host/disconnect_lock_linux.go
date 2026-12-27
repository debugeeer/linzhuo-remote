package host

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/godbus/dbus/v5"

	"lanremote/internal/linuxdesktop"
)

const (
	systemBusSocket = "/run/dbus/system_bus_socket"
	loginService    = "org.freedesktop.login1"
	loginSession    = loginService + ".Session"
	loginProperties = "org.freedesktop.DBus.Properties"
)

func canLockOnDisconnect() bool {
	if os.Getuid() <= 0 || os.Geteuid() != os.Getuid() {
		return false
	}
	if _, err := linuxdesktop.X11Display(); err != nil && !linuxdesktop.IsWayland() {
		return false
	}
	info, err := os.Stat(systemBusSocket)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func bindDisconnectLock(service bool) (func() error, error) {
	if service || !canLockOnDisconnect() {
		return nil, errors.New("Linux 锁屏需要在本机用户的图形桌面中运行并可访问系统 D-Bus")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	bus, err := openLoginBus(ctx)
	if err != nil {
		return nil, err
	}
	defer bus.Close()
	desktop := "x11"
	if linuxdesktop.IsWayland() {
		desktop = "wayland"
	}
	target, err := bindLoginSession(ctx, bus, uint32(os.Getuid()), desktop, os.Getenv("XDG_SESSION_ID"))
	if err != nil {
		return nil, err
	}
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		bus, err := openLoginBus(ctx)
		if err != nil {
			return err
		}
		defer bus.Close()
		return target.lock(ctx, bus)
	}, nil
}

// Include the socket dial, authentication and Hello in the same time budget.
func openLoginBus(ctx context.Context) (*dbus.Conn, error) {
	socket, err := (&net.Dialer{}).DialContext(ctx, "unix", systemBusSocket)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err = socket.SetDeadline(deadline); err != nil {
		socket.Close()
		return nil, err
	}
	conn, err := dbus.NewConn(socket, dbus.WithContext(ctx))
	if err != nil {
		socket.Close()
		return nil, err
	}
	if err = conn.Auth(nil); err == nil {
		err = conn.Hello()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

type loginBus interface {
	Object(string, dbus.ObjectPath) dbus.BusObject
}

type linuxLockTarget struct {
	path    dbus.ObjectPath
	id      string
	uid     uint32
	desktop string
	started uint64
}

func bindLoginSession(ctx context.Context, bus loginBus, uid uint32, desktop, sessionID string) (linuxLockTarget, error) {
	manager := bus.Object(loginService, "/org/freedesktop/login1")
	var path dbus.ObjectPath
	err := manager.CallWithContext(ctx, loginService+".Manager.GetSessionByPID", 0, uint32(os.Getpid())).Store(&path)
	// Apps started by a user manager can lack a session scope. Never guess
	// from a list of seats or use the currently foreground user's session.
	var busErr dbus.Error
	if sessionID != "" && errors.As(err, &busErr) && busErr.Name == loginService+".NoSessionForPID" {
		err = manager.CallWithContext(ctx, loginService+".Manager.GetSession", 0, sessionID).Store(&path)
	}
	if err != nil {
		return linuxLockTarget{}, fmt.Errorf("无法定位当前登录会话：%w", err)
	}
	target, _, err := inspectLoginSession(ctx, bus.Object(loginService, path), uid, desktop)
	if err == nil && sessionID != "" && target.id != sessionID {
		return linuxLockTarget{}, errors.New("图形桌面与当前登录会话不符")
	}
	return target, err
}

func inspectLoginSession(ctx context.Context, session dbus.BusObject, uid uint32, desktop string) (linuxLockTarget, bool, error) {
	var props map[string]dbus.Variant
	if err := session.CallWithContext(ctx, loginProperties+".GetAll", 0, loginSession).Store(&props); err != nil {
		return linuxLockTarget{}, false, err
	}
	user, _ := props["User"].Value().([]any) // login1 User is a (uo) pair.
	id, _ := props["Id"].Value().(string)
	started, _ := props["TimestampMonotonic"].Value().(uint64)
	locked, ok := props["LockedHint"].Value().(bool)
	if len(user) != 2 || user[0] != uid || id == "" || started == 0 || !ok ||
		props["Remote"].Value() != false || props["Active"].Value() != true ||
		props["Class"].Value() != "user" || props["Type"].Value() != desktop {
		return linuxLockTarget{}, false, errors.New("未确认当前用户的本机活动图形会话或锁屏状态")
	}
	return linuxLockTarget{session.Path(), id, uid, desktop, started}, locked, nil
}

func (target linuxLockTarget) lock(ctx context.Context, bus loginBus) error {
	session := bus.Object(loginService, target.path)
	current, locked, err := inspectLoginSession(ctx, session, target.uid, target.desktop)
	if err != nil {
		return err
	}
	if current != target {
		return errors.New("原登录会话已更换，已跳过锁屏")
	}
	if locked {
		return nil
	}
	if err = session.CallWithContext(ctx, loginSession+".Lock", 0).Err; err != nil {
		return fmt.Errorf("系统拒绝锁屏请求：%w", err)
	}
	// Lock only emits a signal. A successful method reply does not mean the
	// desktop actually handled it.
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		var hint dbus.Variant
		if err = session.CallWithContext(ctx, loginProperties+".Get", 0, loginSession, "LockedHint").Store(&hint); err != nil {
			return fmt.Errorf("无法确认桌面已锁定：%w", err)
		}
		if hint.Value() == true {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("桌面环境未确认锁屏：%w", ctx.Err())
		case <-ticker.C:
		}
	}
}
