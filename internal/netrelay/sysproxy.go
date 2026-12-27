package netrelay

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	errProxyBusy        = errors.New("已有邻桌实例正在管理网络代理")
	errProxyChanged     = errors.New("检测到外部代理设置变更，已停止自动接管。请核对设置后重新启用")
	errProxySnapshot    = errors.New("无法安全读写代理恢复记录，请检查配置目录和权限")
	errProxyRestore     = errors.New("部分代理设置未能恢复，已保留恢复记录。请检查权限并重试")
	errProxyUnsupported = errors.New("当前系统无法安全切换代理，请检查桌面环境或系统策略")
)

type proxyRequest struct {
	Address                      string
	System, Environment, WinHTTP bool
}

// One entry corresponds to a setting the platform can replace in a single
// operation. Before/After are opaque, including absent values and native types.
type proxyEntry struct {
	Key, Before, After string
	Pending            bool
}
type proxyJournal struct {
	Version     int
	OS, Session string
	Request     proxyRequest
	Entries     []proxyEntry
	Adopted     bool `json:",omitempty"`
}

type proxyBackend interface {
	plan(proxyRequest) ([]proxyEntry, error)
	conflicts([]proxyEntry, string) ([]string, error)
	read(key string) (string, error)
	write(key, expected, value string) error
	// Confirm platform-specific scope and any additional consumers.
	confirm(proxyRequest, []proxyEntry) error
}

// Native representations may change when the OS serializes preferences.
// Retain the original journal and consent bytes for exact restoration and
// reconnect authorization. Only the platform adapter can declare equivalence.
func (p *SystemProxy) compare(want, current string) error {
	if want == current {
		return nil
	}
	if native, ok := p.backend.(interface{ compare(string, string) error }); ok {
		return native.compare(want, current)
	}
	return errProxyChanged
}

// The code and label are fixed by the adapter. Values, names and PAC URLs
// must never become diagnostic fields.
type proxyChangeError struct {
	code, label string
}

func (e *proxyChangeError) Error() string {
	switch e.code {
	case "auth":
		return "当前 macOS 代理包含认证设置，无法保证完整还原，已取消切换"
	case "service":
		return "当前网络服务已切换，请在新网络上重新选择出口"
	}
	return "检测到" + e.label + "变化，已停止自动接管。请核对设置后重新启用"
}

func (e *proxyChangeError) Unwrap() error {
	if e.code == "service" || e.code == "auth" {
		return nil // Requires a new selection or owner intervention.
	}
	return errProxyChanged
}

// SystemProxy owns an OS file lock for the entire lease, including temporary
// fallback. A process crash releases the lock but leaves the write-ahead record.
type SystemProxy struct {
	mu        sync.Mutex
	dir       string
	backend   proxyBackend
	lock      *os.File
	journal   *proxyJournal
	suspended bool
	pending   *proxyConfirmation
	original  []proxyEntry
}

// Only the random handle and non-sensitive categories go to the local UI.
// PAC links, proxy credentials and their digest never leave this process.
type ProxyConflict struct {
	Token       string
	Kinds       []string
	Adoption    bool
	AdoptedKeys []string
}

func (c *ProxyConflict) Error() string {
	if c.Adoption {
		msg := "检测到同地址的" + strings.Join(c.AdoptedKeys, "、") + "。备份并接管后，断开会移除这些代理，保留其他设置。"
		if len(c.Kinds) > 0 {
			msg += "其他冲突项将临时替换，断开还原。"
		}
		return msg
	}
	return "本机已启用" + strings.Join(c.Kinds, "、") + "。切换后会暂时替换这些设置，断开时恢复。"
}

type proxyConfirmation struct {
	token    string
	until    time.Time
	snapshot [32]byte
}

func (p *SystemProxy) authorize(c Config, entries []proxyEntry, address string) error {
	previous := p.pending
	labels, err := p.backend.conflicts(entries, address)
	if err != nil {
		return err
	}
	p.pending = nil
	if c.ReconnectGrant != "" {
		return p.checkGrant(c, entries)
	}
	_, keys := adoptionPlan(c, entries, address)
	if len(labels) == 0 && len(keys) == 0 {
		if c.Confirmation != "" {
			return errors.New("代理设置已变化，请重新切换出口")
		}
		return nil
	}
	// Consent covers the exact LAN endpoint, network and previous settings.
	before := make([][2]string, len(entries))
	for i, e := range entries {
		before[i] = [2]string{e.Key, e.Before}
	}
	snapshot := sha256.Sum256([]byte(proxyJSON([]any{address, c, c.Adopt, before})))
	if previous != nil && c.Confirmation == previous.token && time.Now().Before(previous.until) && previous.snapshot == snapshot {
		return nil
	}
	p.pending = &proxyConfirmation{token: rand.Text(), until: time.Now().Add(90 * time.Second), snapshot: snapshot}
	return &ProxyConflict{Token: p.pending.token, Kinds: labels, Adoption: len(keys) > 0, AdoptedKeys: keys}
}

func NewSystemProxy(dir string) *SystemProxy {
	return &SystemProxy{dir: dir, backend: &nativeProxy{}}
}

func (p *SystemProxy) statePath() string { return filepath.Join(p.dir, "netrelay-state.json") }

func (p *SystemProxy) acquire() error {
	if p.lock != nil {
		return errProxyBusy
	}
	if !filepath.IsAbs(p.dir) || os.MkdirAll(p.dir, 0700) != nil {
		return errProxySnapshot
	}
	path := filepath.Join(p.dir, "netrelay-state.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errProxySnapshot
	}
	if err = lockProxyFile(f); err != nil {
		f.Close()
		return errProxyBusy
	}
	p.lock = f
	return nil
}
func (p *SystemProxy) release() {
	if p.lock != nil {
		p.lock.Close()
	}
	p.lock = nil
	p.journal = nil
	p.original = nil
	p.suspended = false
}

const maxProxySnapshot = 1 << 20

func (p *SystemProxy) save() error {
	return p.saveJournal(p.statePath(), p.journal)
}

func (p *SystemProxy) saveJournal(dest string, j *proxyJournal) error {
	data, err := json.Marshal(j)
	if err != nil || len(data) > maxProxySnapshot {
		return errProxySnapshot
	}
	data, err = protectProxy(data)
	if err != nil || len(data) > 2*maxProxySnapshot {
		return errProxySnapshot
	}
	tmp, err := os.CreateTemp(p.dir, ".netrelay-state-*")
	if err != nil {
		return errProxySnapshot
	}
	path := tmp.Name()
	defer os.Remove(path)
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil || os.Rename(path, dest) != nil {
		return errProxySnapshot
	}
	return nil
}

func validProxyJournal(j proxyJournal) bool {
	ep, err := netip.ParseAddrPort(j.Request.Address)
	if err != nil {
		return false
	}
	// Version 1 used a local gateway. It is accepted for recovery only.
	if j.Version == 1 {
		return ep.Addr() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) && ep.Port() != 0
	}
	return j.Version == 2 && validLANProxy(ep)
}

func (p *SystemProxy) load() error {
	return p.loadJournal(p.statePath())
}

func (p *SystemProxy) loadJournal(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2*maxProxySnapshot {
		return errProxySnapshot
	}
	file, err := os.Open(path)
	if err != nil {
		return errProxySnapshot
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return errProxySnapshot
	}
	data, err := io.ReadAll(io.LimitReader(file, 2*maxProxySnapshot+1))
	if err != nil || len(data) == 0 || len(data) > 2*maxProxySnapshot {
		return errProxySnapshot
	}
	data, err = unprotectProxy(data)
	var j proxyJournal
	if err != nil || json.Unmarshal(data, &j) != nil || j.OS != runtime.GOOS || j.Session == "" || !validProxyJournal(j) || len(j.Entries) == 0 || len(j.Entries) > 64 {
		return errProxySnapshot
	}
	seen := map[string]bool{}
	for _, e := range j.Entries {
		if e.Key == "" || seen[e.Key] {
			return errProxySnapshot
		}
		seen[e.Key] = true
	}
	p.journal = &j
	return nil
}

// Recover only settings covered by a saved journal. An existing proxy
// pointing at the same host may be owned by another application.
func (p *SystemProxy) Recover() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lock != nil {
		return errProxyBusy
	}
	if _, err := os.Lstat(p.statePath()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := p.acquire(); err != nil {
		return err
	}
	defer p.release()
	if err := p.load(); err != nil {
		return err
	}
	return p.restore()
}

func (p *SystemProxy) Apply(address string, system, environment, winHTTP bool) error {
	return p.applyForExit(address, Config{System: system, Environment: environment, WinHTTP: winHTTP}, nil)
}

func (p *SystemProxy) applyForExit(address string, c Config, ready func()) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lock != nil {
		return errProxyBusy
	}
	if !c.System && !c.Environment && !c.WinHTTP {
		return errProxyUnsupported
	}
	ep, err := netip.ParseAddrPort(address)
	if err != nil || !validLANProxy(ep) || ep.String() != address ||
		(c.Host != "" || c.Port != 0) && (c.Host != ep.Addr().String() || c.Port != ep.Port()) {
		return errors.New("局域网代理地址或端口无效")
	}
	if err := p.acquire(); err != nil {
		return err
	}
	if err := p.load(); err != nil {
		p.release()
		return err
	}
	if p.journal != nil {
		p.release()
		return errors.New("存在尚未恢复的代理设置，请先执行修复")
	}
	req := proxyRequest{address, c.System, c.Environment, c.WinHTTP}
	entries, err := p.backend.plan(req)
	if err != nil {
		p.release()
		return err
	}
	if len(entries) == 0 || len(entries) > 64 {
		p.release()
		return errProxyUnsupported
	}
	for i := range entries {
		value, err := p.backend.read(entries[i].Key)
		if err != nil {
			p.release()
			return err
		}
		// A platform plan may depend on an existing setting that must be
		// preserved. Do not overwrite it if the preflight read went stale.
		if entries[i].Before != "" || (runtime.GOOS == "windows" && entries[i].Key == "NO_PROXY") {
			if err := p.compare(entries[i].Before, value); err != nil {
				p.release()
				return err
			}
		}
		entries[i].Before = value
	}
	adopted := p.useApprovedPlan(c, entries)
	if err := p.authorize(c, entries, address); err != nil {
		p.release()
		return err
	}
	if ready != nil {
		ready()
	}
	p.journal = &proxyJournal{Version: 2, OS: runtime.GOOS, Session: rand.Text(), Request: req, Entries: entries, Adopted: adopted}
	if err := p.applyAndAdopt(c); err != nil {
		if restoreErr := p.restore(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		p.release()
		return err
	}
	return nil
}

func (p *SystemProxy) apply() error {
	for i := range p.journal.Entries {
		e := &p.journal.Entries[i]
		if e.Before == e.After {
			current, err := p.backend.read(e.Key)
			if err != nil {
				return err
			}
			if err := p.compare(e.Before, current); err != nil {
				return err
			}
			continue
		}
		// Publish intent first. A crash before the write is harmless: rollback
		// compares against the actual native value, even for incomplete writes.
		e.Pending = true
		if err := p.save(); err != nil {
			e.Pending = false
			return err
		}
		current, err := p.backend.read(e.Key)
		if err != nil {
			e.Pending = false
			return err
		}
		if err := p.compare(e.Before, current); err != nil {
			e.Pending = false
			return err
		}
		if writer, ok := p.backend.(interface {
			writeUserHTTP(proxyEntry, string) error
		}); ok && e.Key == "wininet" && p.journal.Request.WinHTTP {
			err = writer.writeUserHTTP(*e, p.journal.Request.Address)
		} else {
			err = p.backend.write(e.Key, e.Before, e.After)
		}
		if err != nil {
			// On macOS the authorization prompt may have been open for a
			// while. The native adapter reports this specific error only
			// before writing. Never roll back someone else's confirmed edit.
			var change *proxyChangeError
			if errors.As(err, &change) {
				e.Pending = false
			}
			return err
		}
		if current, err = p.backend.read(e.Key); err != nil {
			var change *proxyChangeError
			if errors.As(err, &change) {
				return err
			}
			return errors.New("代理写入后校验失败，请检查系统权限或管理策略")
		}
		if err = p.compare(e.After, current); err != nil {
			var change *proxyChangeError
			if errors.As(err, &change) {
				return fmt.Errorf("接入后系统回读与预期不符。%w", err)
			}
			return errors.New("代理写入后校验失败，请检查系统权限或管理策略")
		}
	}
	if err := p.backend.confirm(p.journal.Request, p.journal.Entries); err != nil {
		return err
	}
	p.notify()
	return nil
}

func (p *SystemProxy) notify() {
	if n, ok := p.backend.(interface{ notify([]proxyEntry) }); ok {
		n.notify(p.journal.Entries)
	}
}

// An atomic platform object can contain several fields. If another tool
// edited only one of them, allow the adapter to release the remaining fields.
type proxyMerger interface {
	mergeRestore(e proxyEntry, current string) (string, error)
}

func (p *SystemProxy) restoreOne(e proxyEntry) error {
	current, err := p.backend.read(e.Key)
	if err != nil {
		return err
	}
	if current == e.Before {
		return nil
	}
	target := e.Before
	if current != e.After {
		merger, ok := p.backend.(proxyMerger)
		if !ok {
			return nil
		}
		target, err = merger.mergeRestore(e, current)
		if err != nil || current == target {
			return err
		}
	}
	if err = p.backend.write(e.Key, current, target); err != nil {
		return err
	}
	if current, err = p.backend.read(e.Key); err != nil || p.compare(target, current) != nil {
		return errProxyRestore
	}
	return nil
}

func (p *SystemProxy) restore() error {
	if p.journal == nil || p.suspended {
		return nil
	}
	// A platform may represent a single endpoint as several keys. Release
	// the complete group if an external edit has replaced its endpoint.
	if g, ok := p.backend.(interface{ releaseEditedGroups([]proxyEntry) }); ok {
		g.releaseEditedGroups(p.journal.Entries)
	}
	failed := false
	for i := len(p.journal.Entries) - 1; i >= 0; i-- {
		e := &p.journal.Entries[i]
		if !e.Pending {
			continue
		}
		if p.restoreOne(*e) != nil {
			failed = true
			continue
		}
		e.Pending = false
	}
	p.notify()
	if failed {
		// Preserve the old record if the disk is unavailable. Already restored
		// entries can be safely revisited after a restart.
		_ = p.save()
		return errProxyRestore
	}
	if err := os.Remove(p.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errProxySnapshot
	}
	return nil
}

func (p *SystemProxy) Restore() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.restore(); err != nil {
		return err
	}
	p.release()
	return nil
}

func (p *SystemProxy) Suspend() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.journal == nil || p.suspended {
		return nil
	}
	if err := p.restore(); err != nil {
		return err
	}
	p.suspended = true
	return p.check()
}

func (p *SystemProxy) Resume() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.journal == nil || !p.suspended {
		return nil
	}
	if err := p.check(); err != nil {
		return err
	}
	// The desktop service, network service UUID or user policy can change
	// during a suspension even when all the old values still match.
	next, err := p.backend.plan(p.journal.Request)
	if err != nil {
		return err
	}
	if len(next) != len(p.journal.Entries) {
		return errProxyChanged
	}
	for i, e := range p.journal.Entries {
		if next[i].Key != e.Key {
			return errProxyChanged
		}
		if err := p.compare(e.After, next[i].After); err != nil && !adoptedSetting(p.journal, e) {
			return err
		}
		if next[i].Before != "" {
			if err := p.compare(e.Before, next[i].Before); err != nil {
				return err
			}
		}
	}
	p.suspended = false
	if err := p.apply(); err != nil {
		if restoreErr := p.restore(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		p.suspended = true
		return err
	}
	return nil
}

func (p *SystemProxy) Check() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.check()
}

func (p *SystemProxy) check() error {
	if p.journal == nil {
		return nil
	}
	for _, e := range p.journal.Entries {
		want := e.After
		if p.suspended {
			want = e.Before
		}
		value, err := p.backend.read(e.Key)
		if err != nil {
			return err
		}
		// A dormant endpoint may change without affecting an active lease.
		// Never use this relaxed comparison before writes or while suspended.
		if active, ok := p.backend.(interface{ compareActive(string, string) error }); ok && !p.suspended && value != want {
			if err := active.compareActive(want, value); err != nil {
				return err
			}
			continue
		}
		if err := p.compare(want, value); err != nil {
			return err
		}
	}
	if p.suspended {
		return nil
	}
	return p.backend.confirm(p.journal.Request, p.journal.Entries)
}

func proxyBypassWindows() string {
	list := []string{"localhost", "127.*", "[::1]", "10.*"}
	for i := 16; i <= 31; i++ {
		list = append(list, fmt.Sprintf("172.%d.*", i))
	}
	return strings.Join(append(list, "192.168.*", "*.local", "<local>"), ";")
}

const proxyNoProxy = "localhost,127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,.local"

func proxyJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}
