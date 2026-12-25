package netrelay

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// The backup contains only entries that unambiguously pointed at this exact
// HTTP endpoint. Before is the clean, disconnected state. After is the value
// the user can explicitly recover. Never include PAC or unrelated proxies.
func adoptionPlan(c Config, entries []proxyEntry, address string) ([]proxyEntry, []string) {
	if !c.Adopt || c.ReconnectGrant != "" {
		return nil, nil
	}
	var backup []proxyEntry
	var labels []string
	for _, e := range entries {
		clean, ok := legacyBaseline(e, address)
		if !ok {
			continue
		}
		backup = append(backup, proxyEntry{Key: e.Key, Before: clean, After: e.Before})
		label := e.Key
		if e.Key == "wininet" {
			label = "系统代理"
		}
		labels = append(labels, label)
	}
	return backup, labels
}

func adoptedSetting(j *proxyJournal, e proxyEntry) bool {
	if !j.Adopted {
		return false
	}
	clean, ok := legacyBaseline(proxyEntry{Key: e.Key, Before: e.After}, j.Request.Address)
	return ok && clean == e.Before
}

func (p *SystemProxy) backupPath() string { return filepath.Join(p.dir, "netrelay-adopted.json") }

func (p *SystemProxy) hasBackup() bool {
	info, err := os.Lstat(p.backupPath())
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 2*maxProxySnapshot
}

func (p *SystemProxy) applyAndAdopt(c Config) error {
	j := p.journal
	plan, _ := adoptionPlan(c, j.Entries, j.Request.Address)
	if len(plan) == 0 {
		return p.apply()
	}
	// Stage the protected copy before any write. Keep an outstanding backup
	// intact even when the next target happens to use the same port.
	if _, err := os.Lstat(p.backupPath()); !errors.Is(err, os.ErrNotExist) {
		return errors.New("已有接管备份。请先恢复原备份，或选择仅临时使用")
	}
	backup := &proxyJournal{Version: 2, OS: runtime.GOOS, Session: j.Session, Request: proxyRequest{Address: j.Request.Address, System: true}, Entries: plan, Adopted: true}
	if err := p.saveJournal(p.backupPath(), backup); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(p.backupPath())
		}
	}()
	if err := p.apply(); err != nil {
		return err
	}
	if err := p.check(); err != nil {
		return err
	}
	// Switch rollback baselines atomically only after the normal transaction
	// completed. Until then, a crash recovers the exact pre-switch settings.
	original := append([]proxyEntry(nil), j.Entries...)
	for i := range j.Entries {
		for _, b := range plan {
			if b.Key == j.Entries[i].Key {
				j.Entries[i].Before = b.Before
				j.Entries[i].Pending = true
			}
		}
	}
	j.Adopted = true
	if err := p.save(); err != nil {
		j.Entries, j.Adopted = original, false
		return err
	}
	p.original = original
	committed = true
	return nil
}

// AbortStart is used only when verification or storing the startup preference
// failed before the new session was handed to the user.
func (m *Manager) AbortStart() error {
	if p, ok := m.proxy.(*SystemProxy); ok {
		p.mu.Lock()
		if p.original != nil && p.journal != nil && p.journal.Adopted {
			previous := *p.journal
			previous.Adopted, previous.Entries = false, p.original
			if err := p.saveJournal(p.statePath(), &previous); err != nil {
				p.mu.Unlock()
				return err
			}
			p.journal, p.original = &previous, nil
			_ = os.Remove(p.backupPath())
		}
		p.mu.Unlock()
	}
	return m.Stop()
}

func (m *Manager) RestoreBackup() error {
	p, ok := m.proxy.(*SystemProxy)
	if !ok || m.Active() || runtime.GOOS != "windows" {
		return errors.New("请先断开网络出口")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.acquire(); err != nil {
		return err
	}
	defer p.release()
	if _, err := os.Lstat(p.statePath()); !errors.Is(err, os.ErrNotExist) {
		return errors.New("请先还原当前代理设置")
	}
	if err := p.loadJournal(p.backupPath()); err != nil {
		return err
	}
	j := p.journal
	if j == nil || j.Version != 2 || !j.Adopted || j.Request.WinHTTP || len(j.Entries) > 4 {
		return errProxySnapshot
	}
	for i, e := range j.Entries {
		if !adoptedSetting(j, e) || e.Pending {
			return errProxySnapshot
		}
		value, err := p.backend.read(e.Key)
		if err != nil {
			return err
		}
		if value == e.After {
			j.Entries[i].Before = value
			continue
		}
		if value != e.Before {
			return errors.New("系统代理或环境变量已被更改，未覆盖当前设置")
		}
	}
	j.Adopted = false
	if err := p.apply(); err != nil {
		return errors.Join(err, p.restore())
	}
	// Commit a user-requested permanent recovery, retaining the backup if
	// interrupted. Repeating after a successful write is harmless.
	if err := os.Remove(p.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errProxyRestore, p.restore())
	}
	if err := os.Remove(p.backupPath()); err != nil {
		return errors.New("已还原代理，但未能移除备份")
	}
	return nil
}
