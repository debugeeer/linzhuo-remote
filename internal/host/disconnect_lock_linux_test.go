package host

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/godbus/dbus/v5"
)

const testLoginPath = dbus.ObjectPath("/org/freedesktop/login1/session/c2")

type fakeLoginBus struct {
	t         *testing.T
	props     map[string]dbus.Variant
	pidError  error
	lockError error
	byID      int
	locks     int
	polls     int
	confirmAt int
}

func fakeLogin(t *testing.T) *fakeLoginBus {
	return &fakeLoginBus{t: t, props: map[string]dbus.Variant{
		"User": dbus.MakeVariantWithSignature([]any{uint32(1000), dbus.ObjectPath("/org/freedesktop/login1/user/_1000")}, dbus.ParseSignatureMust("(uo)")),
		"Id":   dbus.MakeVariant("c2"), "TimestampMonotonic": dbus.MakeVariant(uint64(123)),
		"Type": dbus.MakeVariant("wayland"), "Class": dbus.MakeVariant("user"),
		"Active": dbus.MakeVariant(true), "Remote": dbus.MakeVariant(false),
		"LockedHint": dbus.MakeVariant(false),
	}}
}

type fakeLoginObject struct {
	dbus.BusObject
	bus  *fakeLoginBus
	path dbus.ObjectPath
}

func (bus *fakeLoginBus) Object(dest string, path dbus.ObjectPath) dbus.BusObject {
	if dest != loginService {
		bus.t.Fatalf("unexpected destination %s", dest)
	}
	return fakeLoginObject{bus: bus, path: path}
}

func (o fakeLoginObject) Path() dbus.ObjectPath { return o.path }

func (o fakeLoginObject) CallWithContext(ctx context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call {
	bus := o.bus
	if ctx.Err() != nil {
		return &dbus.Call{Err: ctx.Err()}
	}
	if flags != 0 {
		bus.t.Fatal("unexpected D-Bus flags")
	}
	if o.path == "/org/freedesktop/login1" {
		switch method {
		case loginService + ".Manager.GetSessionByPID":
			if args[0] != uint32(os.Getpid()) {
				bus.t.Fatal("wrong pid")
			}
			return &dbus.Call{Body: []any{testLoginPath}, Err: bus.pidError}
		case loginService + ".Manager.GetSession":
			bus.byID++
			if args[0] != "c2" {
				bus.t.Fatal("wrong session id")
			}
			return &dbus.Call{Body: []any{testLoginPath}}
		}
	}
	if o.path != testLoginPath {
		bus.t.Fatalf("unexpected path %s", o.path)
	}
	switch method {
	case loginProperties + ".GetAll":
		return &dbus.Call{Body: []any{bus.props}}
	case loginSession + ".Lock":
		bus.locks++
		return &dbus.Call{Err: bus.lockError}
	case loginProperties + ".Get":
		if args[0] != loginSession || args[1] != "LockedHint" {
			bus.t.Fatalf("unexpected property request %v", args)
		}
		bus.polls++
		return &dbus.Call{Body: []any{dbus.MakeVariant(bus.polls == bus.confirmAt)}}
	}
	bus.t.Fatalf("unexpected method %s", method)
	return nil
}

func TestLinuxLockTargetsOnlyOriginalLocalSession(t *testing.T) {
	for name, value := range map[string]any{
		"User":   []any{uint32(1001), dbus.ObjectPath("/another")},
		"Active": false, "Remote": true, "Class": "greeter", "Type": "tty",
		"Id": "c3", "TimestampMonotonic": uint64(456), "LockedHint": "unknown",
	} {
		t.Run(name, func(t *testing.T) {
			bus := fakeLogin(t)
			target, err := bindLoginSession(t.Context(), bus, 1000, "wayland", "c2")
			if err != nil {
				t.Fatal(err)
			}
			bus.props[name] = dbus.MakeVariant(value)
			if err := target.lock(t.Context(), bus); err == nil || bus.locks != 0 {
				t.Fatalf("changed %s: lock calls %d, err %v", name, bus.locks, err)
			}
		})
	}
}

func TestLinuxLockBindsOnlyKnownSession(t *testing.T) {
	bus := fakeLogin(t)
	bus.props["Type"] = dbus.MakeVariant("x11")
	if _, err := bindLoginSession(t.Context(), bus, 1000, "x11", "c3"); err == nil {
		t.Fatal("accepted a conflicting XDG session")
	}
	bus.pidError = dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"}
	if _, err := bindLoginSession(t.Context(), bus, 1000, "x11", "c2"); err == nil || bus.byID != 0 {
		t.Fatal("retried after access denied")
	}
	bus.pidError = dbus.Error{Name: loginService + ".NoSessionForPID"}
	if _, err := bindLoginSession(t.Context(), bus, 1000, "x11", ""); err == nil || bus.byID != 0 {
		t.Fatal("guessed a session without a pid or XDG session")
	}
	if _, err := bindLoginSession(t.Context(), bus, 1001, "x11", "c2"); err == nil {
		t.Fatal("accepted another user's XDG session")
	}
	if _, err := bindLoginSession(t.Context(), bus, 1000, "x11", "c2"); err != nil || bus.byID != 2 || bus.locks != 0 {
		t.Fatalf("XDG binding: lookups %d, lock calls %d, err %v", bus.byID, bus.locks, err)
	}
}

func TestLinuxLockNeedsDesktopConfirmation(t *testing.T) {
	denied := errors.New("denied")
	for _, tc := range []struct {
		name             string
		locked           bool
		confirmAt        int
		lockErr, wantErr error
		wantLocks        int
	}{
		{"already locked", true, 0, nil, nil, 0},
		{"confirmed later", false, 3, nil, nil, 1},
		{"unsupported", false, 0, nil, context.DeadlineExceeded, 1},
		{"refused", false, 0, denied, denied, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bus := fakeLogin(t)
				bus.lockError, bus.confirmAt = tc.lockErr, tc.confirmAt
				target, err := bindLoginSession(t.Context(), bus, 1000, "wayland", "")
				if err != nil {
					t.Fatal(err)
				}
				bus.props["LockedHint"] = dbus.MakeVariant(tc.locked)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err := target.lock(ctx, bus); !errors.Is(err, tc.wantErr) || bus.locks != tc.wantLocks {
					t.Fatalf("lock calls %d, err %v", bus.locks, err)
				}
			})
		})
	}
}
