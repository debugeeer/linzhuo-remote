package netrelay

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const machineKey = `SYSTEM\CurrentControlSet\Services\LinzhuoService`
const followValue = "LinzhuoWinHTTPFollowV1"

func readFollowActive() (bool, error) {
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, machineKey, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer k.Close()
	g, e := loadFollow(k)
	return g.Owner != "", e
}

const legacyTrayBypass = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.2*;172.30.*;172.31.*;192.168.*;*.local;<local>"

// Log only whether this installation can offer the legacy migration.
func LegacyMachineRecognized() bool {
	v, ok := readMachineProxy().known()
	return ok && v.Bypass == legacyTrayBypass
}

// Only exact, known bypass lists can be backed up and replayed by the service.
// No credentials, scripts, paths or arguments are accepted from the user.
type machineSetting struct{ Address, Bypass string }

func (s machineSetting) valid() bool {
	if s.Address == "" {
		return s.Bypass == ""
	}
	return validMachineTarget(s.Address) && (s.Bypass == "" || s.Bypass == proxyBypassWindows() || s.Bypass == legacyTrayBypass)
}
func (v machineProxy) known() (machineSetting, bool) {
	if v == (machineProxy{access: winHTTPDirect}) {
		return machineSetting{}, true
	}
	s := machineSetting{v.server, v.bypass}
	return s, v.access == winHTTPNamed && s.Address != "" && s.valid()
}

type followGrant struct {
	Owner             string
	Original, Applied machineSetting
	Approved          []string
	Pending           *machineSetting `json:",omitempty"`
	Blocked           bool
}

func (g followGrant) valid() bool {
	if g.Owner == "" || len(g.Approved) == 0 || len(g.Approved) > 32 || !g.Original.valid() {
		return false
	}
	for _, a := range g.Approved {
		if !validMachineTarget(a) {
			return false
		}
	}
	allowed := func(s machineSetting) bool {
		return s.valid() && (s.Address == "" || slices.Contains(g.Approved, s.Address))
	}
	return allowed(g.Original) && allowed(g.Applied) && (g.Pending == nil || allowed(*g.Pending))
}
func (g followGrant) target(addr string) machineSetting {
	if !slices.Contains(g.Approved, addr) {
		return machineSetting{}
	}
	if addr == g.Original.Address {
		return g.Original
	}
	return machineSetting{addr, proxyBypassWindows()}
}
func (g followGrant) accepts(current machineSetting) bool {
	return current == g.Applied || (g.Pending != nil && current == *g.Pending)
}
func loadFollow(k registry.Key) (followGrant, error) {
	raw, _, err := k.GetStringValue(followValue)
	if errors.Is(err, registry.ErrNotExist) {
		return followGrant{}, nil
	}
	var g followGrant
	if err != nil || len(raw) > 8192 || json.Unmarshal([]byte(raw), &g) != nil || !g.valid() {
		return followGrant{}, machineUnreadable
	}
	return g, nil
}
func saveFollow(k registry.Key, g followGrant) error {
	if !g.valid() {
		return machineInvalid
	}
	b, err := json.Marshal(g)
	if err != nil || k.SetStringValue(followValue, string(b)) != nil {
		return machineFailed
	}
	return nil
}
func followSID() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return u.User.Sid.String()
}
func followName(addr string) *uint16 {
	p, _ := windows.UTF16PtrFromString(`Local\Linzhuo-ActiveProxy-` + addr)
	return p
}

// A lifetime-bound request can select only an administrator-approved address.
// There is no network listener, command message or SYSTEM-supplied program path.
type FollowSignal struct {
	active string
	h      windows.Handle
}

func createFollowEvent(name *uint16) (windows.Handle, error) {
	var sa *windows.SecurityAttributes
	var sd *windows.SECURITY_DESCRIPTOR
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil && u != nil && u.User.Sid != nil {
		if s, err := windows.NewSecurityDescriptor(); err == nil && s.SetOwner(u.User.Sid, false) == nil {
			sd = s
			sa = &windows.SecurityAttributes{
				Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
				SecurityDescriptor: sd,
			}
		}
	}
	h, err := windows.CreateEvent(sa, 1, 1, name)
	runtime.KeepAlive(sa)
	runtime.KeepAlive(sd)
	runtime.KeepAlive(u)
	return h, err
}

func (f *FollowSignal) Publish(m *Manager) {
	next := ""
	if m != nil && m.Active() && !m.frozen && !m.suspended && (m.online || m.config.Wait) && m.verification != "failed" {
		next = m.config.endpoint().String()
	}
	if next == f.active {
		return
	}
	if f.h != 0 {
		windows.ResetEvent(f.h)
		windows.CloseHandle(f.h)
		*f = FollowSignal{}
	}
	if !validMachineTarget(next) || !machineInteractive(false) {
		return
	}
	h, err := createFollowEvent(followName(next))
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return
	}
	f.h, f.active = h, next
}
func followSelected(owner, addr string) bool {
	if owner == "" || !validMachineTarget(addr) {
		return false
	}
	h, err := windows.OpenEvent(windows.SYNCHRONIZE|windows.READ_CONTROL, false, followName(addr))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	sid, _, err := sd.Owner()
	if err != nil || sid == nil || sid.String() != owner {
		return false
	}
	result, err := windows.WaitForSingleObject(h, 0)
	return err == nil && result == windows.WAIT_OBJECT_0
}

func fillFollow(s *Status, selected string) {
	if v := readMachineProxy(); v.access == winHTTPNamed && v.server == selected && validMachineTarget(selected) && v.bypass == legacyTrayBypass {
		s.MachineProxy = "legacy"
		s.MachineEndpoint = selected
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, machineKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	g, err := loadFollow(k)
	if err != nil {
		s.MachineFollow = "blocked"
		return
	}
	if g.Owner == "" {
		return
	}
	if g.Owner != followSID() {
		s.MachineFollow = "foreign"
		return
	}
	current, known := readMachineProxy().known()
	switch {
	case g.Blocked || !known || !g.accepts(current):
		s.MachineFollow = "blocked"
	case !slices.Contains(g.Approved, selected):
		s.MachineFollow = "approval"
	case s.Config.Mode != "client" || s.Paused:
		s.MachineFollow = "idle"
	case current.Address == selected:
		s.MachineFollow = "active"
	default:
		s.MachineFollow = "pending"
	}
}

func exclusiveFollow(fn func(registry.Key) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := windows.UTF16PtrFromString(`Global\Linzhuo-WinHTTP-Write-V1`)
	h, _ := windows.CreateMutex(nil, false, name)
	if h == 0 {
		return machineFailed
	}
	defer windows.CloseHandle(h)
	n, err := windows.WaitForSingleObject(h, 10000)
	if err != nil || (n != windows.WAIT_OBJECT_0 && n != windows.WAIT_ABANDONED) {
		return machineFailed
	}
	defer windows.ReleaseMutex(h)
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, machineKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return machineInstall
	}
	defer k.Close()
	return fn(k)
}

func writeFollow(k registry.Key, g *followGrant, want machineSetting) error {
	return applyFollow(g, want, followIO{read: readMachineProxy, policy: checkProxyPolicy, save: func(v followGrant) error { return saveFollow(k, v) }, run: runMachineNetsh})
}

type followIO struct {
	read   func() machineProxy
	policy func() error
	save   func(followGrant) error
	run    func([]string) error
}

func runMachineNetsh(args []string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil || !filepath.IsAbs(dir) {
		return machineFailed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "netsh.exe"), args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func applyFollow(g *followGrant, want machineSetting, io followIO) error {
	if !g.valid() || !want.valid() || (want.Address != "" && !slices.Contains(g.Approved, want.Address)) {
		return machineInvalid
	}
	if g.Blocked {
		return machineChanged
	}
	current, ok := io.read().known()
	if !ok || !g.accepts(current) {
		g.Blocked = true
		_ = io.save(*g)
		return machineChanged
	}
	if io.policy() != nil {
		return machinePolicy
	}
	if current != want {
		args := []string{"winhttp", "reset", "proxy"}
		if want.Address != "" {
			args = []string{"winhttp", "set", "proxy", "proxy-server=" + want.Address}
			if want.Bypass != "" {
				args = append(args, "bypass-list="+want.Bypass)
			}
		}
		g.Applied = current
		g.Pending = &want
		if err := io.save(*g); err != nil {
			return err
		}
		if before, ok := io.read().known(); !ok || before != current {
			g.Blocked = true
			_ = io.save(*g)
			return machineChanged
		}
		runErr := io.run(args)
		if result, ok := io.read().known(); !ok || result != want {
			g.Blocked = true
			_ = io.save(*g)
			if runErr != nil {
				return machineFailed
			}
			return machineChanged
		}
	}
	g.Applied = want
	g.Pending = nil
	return io.save(*g)
}

func editFollow(action, addr string) error {
	if !validMachineTarget(addr) || (action != "follow" && action != "unfollow") {
		return machineInvalid
	}
	before := readMachineProxy()
	owner := followSID()
	if !machineInteractive(true) || owner == "" || userWinHTTP("") != nil {
		return machinePolicy
	}
	text := "允许邻桌服务为当前机主联动机器级 WinHTTP？\n\n本次授权 " + addr + "，影响所有用户和系统服务。将备份原配置。断开时改为直连，重新接入已授权地址时自动同步。"
	if before.bypass == legacyTrayBypass {
		text += "\n已识别旧代理的绕过规则，将原样备份。"
	}
	if action == "unfollow" {
		text = "解除所有机器级联动授权，恢复首次接管前的全机 WinHTTP 配置？如果其他软件已修改配置，则保留当前值。"
	}
	title, _ := windows.UTF16PtrFromString("邻桌 · 全机代理授权")
	msg, _ := windows.UTF16PtrFromString(text)
	answer, err := windows.MessageBox(0, msg, title, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	if err != nil || answer != 6 {
		return machineCanceled
	}
	return exclusiveFollow(func(k registry.Key) error {
		if !machineInteractive(true) || readMachineProxy() != before || userWinHTTP("") != nil {
			return machineChanged
		}
		sid, _, err := k.GetStringValue("PairingOwnerSID")
		if err != nil || sid != owner {
			return machineIdentity
		}
		g, err := loadFollow(k)
		if err != nil {
			return err
		}
		current, ok := before.known()
		if g.Owner != "" && g.Owner != owner {
			return machineIdentity
		}
		if action == "unfollow" {
			if g.Owner == "" {
				return machineChanged
			}
			if ok && g.accepts(current) && !g.Blocked {
				if err := writeFollow(k, &g, g.Original); err != nil {
					return err
				}
			}
			return k.DeleteValue(followValue)
		}
		if !ok || g.Blocked || !followSelected(owner, addr) {
			return machineChanged
		}
		if g.Owner == "" {
			if current.Address != "" && current.Address != addr {
				return machineChanged
			}
			g = followGrant{Owner: owner, Original: current, Applied: current}
		} else if !g.accepts(current) {
			return machineChanged
		}
		if !slices.Contains(g.Approved, addr) {
			g.Approved = append(g.Approved, addr)
		}
		return writeFollow(k, &g, g.target(addr))
	})
}

// An explicit service uninstall must not strand the last followed endpoint.
// Never restore over changes belonging to another application.
func EndFollowOnUninstall() error {
	active, err := readFollowActive()
	if err != nil || !active {
		return err
	}
	return exclusiveFollow(func(k registry.Key) error {
		g, err := loadFollow(k)
		if err != nil || g.Owner == "" {
			return err
		}
		if current, ok := readMachineProxy().known(); ok && !g.Blocked && g.accepts(current) {
			if err := writeFollow(k, &g, g.Original); err != nil {
				return err
			}
		}
		return k.DeleteValue(followValue)
	})
}

// Run in the installed service's console agent only. Changes by other tools
// stop the lease, even when they point to a previously approved endpoint.
func WatchMachineFollow(ctx context.Context) {
	if followSID() != "S-1-5-18" {
		return
	}
	if _, err := machineExecutable(); err != nil {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var previous string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, machineKey, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		g, err := loadFollow(k)
		k.Close()
		if err != nil || g.Owner == "" || g.Blocked {
			continue
		}
		err = exclusiveFollow(func(k registry.Key) error {
			g, err := loadFollow(k)
			if err != nil || g.Owner == "" || g.Blocked {
				return err
			}
			owner, _, err := k.GetStringValue("PairingOwnerSID")
			if err != nil || owner != g.Owner {
				return machineIdentity
			}
			var session uint32
			if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 || session != windows.WTSGetActiveConsoleSessionId() {
				return machineIdentity
			}
			desired := ""
			for _, a := range g.Approved {
				if followSelected(owner, a) {
					if desired != "" {
						return machineChanged
					}
					desired = a
				}
			}
			want := g.target(desired)
			cur, ok := readMachineProxy().known()
			if ok && cur == g.Applied && cur == want && g.Pending == nil {
				return nil
			}
			return writeFollow(k, &g, want)
		})
		status := "verified"
		if err != nil {
			status = err.Error()
		}
		if previous != status {
			log.Printf("[winhttp] %s", status)
			previous = status
		}
	}
}
