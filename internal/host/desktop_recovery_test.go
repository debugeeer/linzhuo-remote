package host

import (
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
)

func TestLocalServiceConfirmationEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linzhuo.log")
	if got := serviceConfirmationEvents(path); len(got) != 0 {
		t.Fatal(got)
	}
	raw := "unrelated event\n" + strings.Repeat("[host] 暂无法在机主桌面确认连接: 原因 lanremote://private\n", 6)
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	got := serviceConfirmationEvents(path)
	text := strings.Join(got, "\n")
	if len(got) != 5 || strings.Contains(text, "private") || strings.Contains(text, "unrelated") || !strings.Contains(text, "原因") {
		t.Fatal(got)
	}
}

func TestLocalServiceAccessEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linzhuo.log")
	if got := serviceAccessEvents(path); len(got) != 0 {
		t.Fatal(got)
	}
	raw := "unrelated event\n" + strings.Repeat("time=2026-12-28T20:00:00+08:00 level=INFO msg=\"[access] 已保存被控权限 (active=true) lanremote://secret\"\n", 10)
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	got := serviceAccessEvents(path)
	text := strings.Join(got, "\n")
	if len(got) != 8 || strings.Contains(text, "secret") || strings.Contains(text, "unrelated") || !strings.Contains(text, "[access] 已保存被控权限") {
		t.Fatal(got)
	}
}

func TestDesktopDiscoveryFollowsDelayedIPv4(t *testing.T) {
	ipv6 := netip.MustParseAddrPort("[fe80::1%eth0]:48731")
	ipv4 := netip.MustParseAddrPort("192.168.7.10:48731")
	peer := netip.MustParseAddr("192.168.7.11")
	excluded := netip.MustParseAddr("192.168.7.12")
	n := &networkListeners{
		options:  Options{NetworkScope: pairing.ScopeCustom, AllowedCIDRs: []netip.Prefix{netip.PrefixFrom(peer, 32)}},
		bindings: make(map[netip.AddrPort]*networkBinding),
	}
	add := func(local netip.AddrPort) *networkBinding {
		b := &networkBinding{local: local, allows: n.admission(local.Addr(), nil)}
		b.ready.Store(true)
		n.bindings[local] = b
		return b
	}
	add(ipv6)
	invite := pairing.Invite{Address: ipv6, Fingerprint: [32]byte{1, 2, 3}}
	device, opts := n.desktopDiscovery("Office", invite)
	if device.Name != "Office" || device.Address != "0.0.0.0:48731" ||
		device.Fingerprint != hex.EncodeToString(invite.Fingerprint[:]) {
		t.Fatal("discovery lost the hostname, identity or shared port before DHCP")
	}
	if opts.AllowLocal(ipv4.Addr()) || opts.AllowPeer(peer) {
		t.Fatal("discovery advertised before the IPv4 listener was ready")
	}
	// Keep using the original discovery instance as DHCP comes and goes.
	lease := add(ipv4)
	if !opts.AllowLocal(ipv4.Addr()) || !opts.AllowPeer(peer) {
		t.Fatal("discovery did not recover when IPv4 became available")
	}
	if opts.AllowLocal(excluded) || opts.AllowPeer(excluded) {
		t.Fatal("discovery ignored the local bindings or custom peer permissions")
	}
	lease.ready.Store(false)
	if opts.AllowLocal(ipv4.Addr()) || opts.AllowPeer(peer) {
		t.Fatal("discovery advertised an inactive IPv4 listener")
	}
}

func TestServiceListenerRecovery(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		run := &desktopRun{ctx: ctx, cancel: cancel}
		d := &Desktop{ctx: ctx, serviceMode: true, run: run}
		tries := 0
		last := time.Now()
		wantWait := []time.Duration{0, 1, 2, 4, 8, 15, 15}
		err := d.serveUntilStopped(run, func(current *desktopRun) string {
			if current != run || tries >= len(wantWait) || time.Since(last) != wantWait[tries]*time.Second {
				t.Fatalf("invalid retry %d after %s", tries, time.Since(last))
			}
			last = time.Now()
			tries++
			if tries > 1 {
				snap, ok := readServiceStatusSnapshot()
				if !ok || snap.OwnerPID != os.Getpid() || snap.State != "starting" ||
					!strings.Contains(snap.Detail, "自动重试") || snap.Invite != "" || snap.Address != "" {
					t.Fatalf("missing or stale retry state: %+v", snap)
				}
			}
			if tries < len(wantWait) {
				return "等待局域网"
			}
			return ""
		})
		if err != "" || tries != len(wantWait) {
			t.Fatalf("attempts=%d error=%s", tries, err)
		}
	})
}

func TestServiceRetryCanceledByStop(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		run := &desktopRun{ctx: ctx, cancel: cancel}
		d := &Desktop{ctx: ctx, serviceMode: true, run: run}
		tries := 0
		go d.serveUntilStopped(run, func(*desktopRun) string {
			tries++
			return "等待端口"
		})
		synctest.Wait()
		d.stop(false)
		time.Sleep(time.Minute)
		if tries != 1 {
			t.Fatalf("unexpected retry after stop, attempts=%d", tries)
		}
	})
}

func TestServiceCanRecoverFromOccupiedPort(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())
	tcp, udp, err := listenPair(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	defer udp.Close()
	addr := netip.MustParseAddrPort(tcp.Addr().String())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := &desktopRun{ctx: ctx, cancel: cancel}
	d := &Desktop{ctx: ctx, serviceMode: true, run: run}
	tries := 0
	d.serveUntilStopped(run, func(*desktopRun) string {
		tries++
		listener, socket, err := listenPair(addr)
		if err != nil {
			if tries > 1 {
				t.Fatal(err)
			}
			tcp.Close()
			udp.Close()
			return "监听端口占用"
		}
		listener.Close()
		socket.Close()
		return ""
	})
	if tries != 2 || ctx.Err() != nil {
		t.Fatalf("attempts=%d, context=%v", tries, ctx.Err())
	}
}

type recoveryBridge struct {
	installed, running bool
}

func (b *recoveryBridge) ServiceStatus() (bool, bool) { return b.installed, b.running }
func (*recoveryBridge) SetupHeadless(context.Context, bool, bool, string) error {
	return errors.New("unexpected install")
}
func (*recoveryBridge) UninstallService(context.Context) error {
	return errors.New("unexpected uninstall")
}

func TestWindowsStartupHonorsServiceAndPause(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows desktop launch")
	}
	t.Setenv("APPDATA", t.TempDir())
	b := &recoveryBridge{installed: true}
	d := &Desktop{ctx: t.Context(), serviceBridge: b}
	if d.StartWindowsHostIfReady() || d.run != nil {
		t.Fatal("started a competing desktop while service was between versions")
	}
	b.installed = false
	saveWindowsHostPaused(true)
	if d.StartWindowsHostIfReady() || d.run != nil || !loadWindowsHostPaused() {
		t.Fatal("startup overrode manual pause")
	}
}

func TestWindowsIdleStopCannotDisableStartup(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows desktop preferences")
	}
	t.Setenv("APPDATA", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &recoveryBridge{}
	d := &Desktop{ctx: ctx, serviceBridge: b, micChecked: time.Now(), vddChecked: time.Now()}
	d.status = d.statusFor("idle")
	if err := d.setWindowsShareOnLaunchLocked(true); err != nil {
		t.Fatal(err)
	}
	if got := d.Stop(); loadWindowsHostPaused() || !got.ShareOnLaunch {
		t.Fatal("idle stop changed the next-launch preference")
	}
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	d.run = &desktopRun{ctx: runCtx, cancel: stopRun}
	d.status = d.statusFor("waiting")
	if got := d.Stop(); !loadWindowsHostPaused() || got.ShareOnLaunch || runCtx.Err() == nil {
		t.Fatal("a real user pause did not stop and persist")
	}
	b.installed = true
	if _, err := d.SetShareOnLaunch(true); err == nil || !loadWindowsHostPaused() {
		t.Fatal("a service-managed desktop changed the user's launch preference")
	}
}

func TestWindowsUpgradeKeepsEnabledPreference(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows desktop preferences")
	}
	t.Setenv("APPDATA", t.TempDir())
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	runCtx, stop := context.WithCancel(parent)
	defer stop()
	d := &Desktop{ctx: parent, run: &desktopRun{ctx: runCtx, cancel: stop},
		micChecked: time.Now(), vddChecked: time.Now()}
	d.status = d.statusFor("waiting")
	got, err := d.SetShareOnLaunch(true)
	if err != nil || !got.ShareOnLaunch || got.State != "waiting" || runCtx.Err() != nil {
		t.Fatalf("changing startup disrupted sharing: %v", err)
	}
	d.stop(false)
	d.Stop()
	if loadWindowsHostPaused() || !d.status.ShareOnLaunch {
		t.Fatal("handoff or shutdown disabled the next launch")
	}
}

func TestServiceHandoffPreservesConnectedSession(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &recoveryBridge{installed: true, running: true}
	d := &Desktop{
		ctx: ctx, serviceBridge: b, run: &desktopRun{ctx: ctx, cancel: cancel},
		micChecked: time.Now(), vddChecked: time.Now(),
	}
	writeServiceStatusSnapshot(diag.ServiceStatusPath(), ServiceStatusSnapshot{
		State: "starting", Detail: "正在重试", UpdatedAt: time.Now(),
	})
	d.status.State = "connected"
	d.Status()
	if ctx.Err() != nil {
		t.Fatal("interrupted a connected user")
	}
	d.status = DesktopStatus{State: "waiting", Invite: "obsolete", Address: "old"}
	st := d.Status()
	if ctx.Err() == nil || !st.ServiceManaged || st.State != "starting" || st.Detail != "正在重试" ||
		st.Invite != "" || st.Address != "" {
		t.Fatalf("desktop did not yield to restarting service: %+v", st)
	}
}
