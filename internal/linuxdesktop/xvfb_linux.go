package linuxdesktop

import (
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/res"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/sys/unix"
)

// The owner supplies the isolated display. Never create an X server, change
// DISPLAY or switch an already running controller to a different desktop.
func XvfbRequested() bool { return os.Getenv("LINZHUO_XVFB_CURTAIN") == "1" }

type Xvfb struct {
	input   *xgb.Conn
	video   atomic.Pointer[int]
	checkMu sync.Mutex
	resInit bool
}

// Each launch gets a distinct identity, even if Linux reuses a PID.
func (x *Xvfb) BindVideo(pid int) func() {
	x.video.Store(&pid)
	return func() { x.video.CompareAndSwap(&pid, nil) }
}

var virtualDisplay = regexp.MustCompile("^:([1-9][0-9]{0,4})([.]0)?$")
var virtualSize = regexp.MustCompile("^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}x24$")

// Accept the single-screen xvfb-run invocation. An allowlist excludes -ac,
// network listeners, shared framebuffer files, XDMCP and nested desktops.
func privateServerArgs(argv []string, number, auth string) bool {
	if len(argv) < 2 || argv[1] != ":"+number || !filepath.IsAbs(auth) {
		return false
	}
	var screen, private, local, noReset bool
	for i := 2; i < len(argv); {
		switch {
		case !screen && argv[i] == "-screen" && i+2 < len(argv) && argv[i+1] == "0" && virtualSize.MatchString(argv[i+2]):
			screen = true
			i += 3
		case !private && argv[i] == "-auth" && i+1 < len(argv) && argv[i+1] == auth:
			private = true
			i += 2
		case !local && argv[i] == "-nolisten" && i+1 < len(argv) && argv[i+1] == "tcp":
			local = true
			i += 2
		case !noReset && argv[i] == "-noreset":
			noReset = true
			i++
		default:
			return false
		}
	}
	return screen && private && local
}

// Authenticate the Unix peer before presenting the owner's X11 credential.
// Checking DISPLAY, argv[0], RandR outputs or an X vendor string alone would
// also admit a physical Xorg desktop or a nested window.
func privateServer(socket *net.UnixConn, number, auth string) bool {
	raw, err := socket.SyscallConn()
	if err != nil {
		return false
	}
	var peer *unix.Ucred
	err = raw.Control(func(fd uintptr) {
		peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peer == nil || peer.Pid <= 0 || peer.Uid != uint32(os.Getuid()) {
		return false
	}
	proc := "/proc/" + strconv.Itoa(int(peer.Pid))
	exe, err := os.Stat(proc + "/exe")
	if err != nil {
		return false
	}
	system, err := os.Stat("/usr/bin/Xvfb")
	if err != nil || !os.SameFile(exe, system) || !system.Mode().IsRegular() ||
		system.Mode().Perm()&0022 != 0 || system.Sys().(*syscall.Stat_t).Uid != 0 {
		return false
	}
	args, err := os.ReadFile(proc + "/cmdline")
	return err == nil && privateServerArgs(strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00"), number, auth)
}

// NewConnNetWithCookieHex binds XGB directly to the checked socket. It cannot
// fall back to a new DISPLAY or connect without an authority record.
func privateCookie(raw []byte, hostname, number string) string {
	const familyLocal = 256
	if len(raw) < 2 || binary.BigEndian.Uint16(raw) != familyLocal {
		return ""
	}
	raw = raw[2:]
	var fields [4][]byte
	for i := range fields {
		if len(raw) < 2 {
			return ""
		}
		size := int(binary.BigEndian.Uint16(raw))
		raw = raw[2:]
		if size > len(raw) {
			return ""
		}
		fields[i], raw = raw[:size], raw[size:]
	}
	if len(raw) != 0 || string(fields[0]) != hostname || string(fields[1]) != number ||
		string(fields[2]) != "MIT-MAGIC-COOKIE-1" || len(fields[3]) != 16 {
		return ""
	}
	return hex.EncodeToString(fields[3])
}

func displayCookie(path, number string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 ||
		info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return ""
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return ""
	}
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return ""
	}
	return privateCookie(data, host, number)
}

// OpenXvfb returns nil on any mismatch. Callers must not fall back to the
// ordinary desktop when the owner explicitly selected this mode.
func OpenXvfb(display string) (*xgb.Conn, *Xvfb) {
	m := virtualDisplay.FindStringSubmatch(display)
	if m == nil || os.Getuid() <= 0 || os.Getuid() != os.Geteuid() || !XvfbRequested() || IsWayland() {
		return nil, nil
	}
	number, auth := m[1], os.Getenv("XAUTHORITY")
	socket, err := net.DialTimeout("unix", "/tmp/.X11-unix/X"+number, 350*time.Millisecond)
	if err != nil {
		return nil, nil
	}
	if !privateServer(socket.(*net.UnixConn), number, auth) {
		socket.Close()
		return nil, nil
	}
	cookie := displayCookie(auth, number)
	if cookie == "" || socket.SetDeadline(time.Now().Add(time.Second)) != nil {
		socket.Close()
		return nil, nil
	}
	conn, err := xgb.NewConnNetWithCookieHex(socket, cookie)
	if err != nil || socket.SetDeadline(time.Time{}) != nil {
		socket.Close()
		return nil, nil
	}
	if len(xproto.Setup(conn).Roots) != 1 {
		conn.Close()
		return nil, nil
	}
	return conn, &Xvfb{input: conn}
}

func includesClient(ids []res.ClientIdValue, pid int) bool {
	for _, id := range ids {
		if id.Spec.Mask == res.ClientIdMaskLocalClientPID && len(id.Value) == 1 && pid > 0 && id.Value[0] == uint32(pid) {
			return true
		}
	}
	return false
}

// Ask the *actual input connection* whether this host's running FFmpeg is
// connected to it. A new encoder, a revoked access control list or loss of
// the X server invalidates the guard. No windows or images are inspected.
func (x *Xvfb) verify(pid *int) bool {
	if !x.resInit {
		if res.Init(x.input) != nil {
			return false
		}
		x.resInit = true
	}
	hosts, err := xproto.ListHosts(x.input).Reply()
	if err != nil || hosts == nil || hosts.Mode != 1 || len(hosts.Hosts) != 0 {
		return false
	}
	specs := []res.ClientIdSpec{{Mask: res.ClientIdMaskLocalClientPID}}
	reply, err := res.QueryClientIds(x.input, 1, specs).Reply()
	return err == nil && reply != nil && includesClient(reply.Ids, *pid)
}

// VideoCheck pins one encoder instance, not just a possibly recycled PID.
// Keep the bound on a stalled X server without changing the shared socket's
// deadline or letting a second check queue up behind the first.
func (x *Xvfb) VideoCheck() func() bool {
	pid := x.video.Load()
	return func() bool {
		if pid == nil || pid != x.video.Load() || !x.checkMu.TryLock() {
			return false
		}
		result := make(chan bool, 1)
		go func() {
			ok := x.verify(pid)
			x.checkMu.Unlock()
			result <- ok
		}()
		select {
		case ok := <-result:
			return ok && pid == x.video.Load()
		case <-time.After(350 * time.Millisecond):
			return false
		}
	}
}
