package main

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"lanremote/internal/diag"
	"lanremote/internal/update"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const uninstallEntry = `Software\Microsoft\Windows\CurrentVersion\Uninstall\{D829ABAA-9505-4431-ADBD-4009C03DC4BF}_is1`

func staleInstaller(name, publisher, version, expected, path, dir string) bool {
	return version == expected && publisher == "Linzhuo Project" && strings.HasPrefix(name, "邻桌 Linzhuo") &&
		filepath.IsAbs(dir) && strings.EqualFold(filepath.Clean(path), dir)
}

// Back up the original leaf (all Inno values, no children). Only remove
// the two obsolete registrations verified for this migration.
func archiveInstaller(root registry.Key, view uint32, dir, expected string) string {
	k, err := registry.OpenKey(root, uninstallEntry, registry.READ|view)
	if errors.Is(err, registry.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return "unreadable"
	}
	defer func() {
		if k != 0 {
			k.Close()
		}
	}()
	str := func(key string) string { s, _, _ := k.GetStringValue(key); return s }
	if !strings.HasPrefix(str("DisplayName"), "邻桌") && !strings.HasPrefix(str("DisplayName"), "Linzhuo") {
		return "name-mismatch"
	}
	loc := filepath.Clean(str("InstallLocation"))
	if root == registry.LOCAL_MACHINE && strings.EqualFold(loc, serviceInstallDir()) && installedDesktopImage() && diag.DesktopBinaryVersion(serviceBinaryPath()) == update.BuildVersion+".0" {
		expected = str("DisplayVersion")
		if expected == "" || expected == update.BuildVersion {
			return "current"
		}
		// A valid Inno uninstall command may be servicing this very image.
		// Preserve the command and only repair stale display metadata.
		w, e := registry.OpenKey(root, uninstallEntry, registry.SET_VALUE|view)
		if e != nil {
			return "readonly"
		}
		defer w.Close()
		original := str("DisplayName")
		if str("DisplayVersion") != expected || w.SetStringValue("DisplayVersion", update.BuildVersion) != nil {
			return "preserved"
		}
		if strings.Contains(original, expected) {
			if w.SetStringValue("DisplayName", strings.ReplaceAll(original, expected, update.BuildVersion)) != nil {
				return "name-pending"
			}
		}
		if str("DisplayVersion") == update.BuildVersion {
			return "updated"
		}
		return "unverified"
	}
	if str("DisplayVersion") != expected {
		return "version-changed"
	}
	if !strings.EqualFold(loc, dir) {
		return "other-location"
	}
	if _, e := os.Lstat(filepath.Join(dir, "Linzhuo.exe")); !errors.Is(e, os.ErrNotExist) {
		return "image-present"
	}
	if root == registry.CURRENT_USER && expected == "1.0.15" {
		return archiveUserLeaf(k, dir)
	}
	valid := func() bool {
		info, e := k.Stat()
		if e != nil || info.SubKeyCount != 0 || !staleInstaller(str("DisplayName"), str("Publisher"), str("DisplayVersion"), expected, str("InstallLocation"), dir) {
			return false
		}
		_, e = os.Lstat(filepath.Join(dir, "Linzhuo.exe"))
		return errors.Is(e, os.ErrNotExist)
	}
	if !valid() {
		return "preserved"
	}
	parent, err := registry.OpenKey(root, filepath.Dir(uninstallEntry), registry.READ|registry.WRITE|view)
	if err != nil {
		return "preserved"
	}
	defer parent.Close()
	dst, existing, err := registry.CreateKey(root, `Software\Linzhuo\ArchivedInstallers\`+expected, registry.READ|registry.WRITE|view)
	if err != nil {
		return "backup-failed"
	}
	defer dst.Close()
	if existing {
		return "preserved"
	}
	stamp, e := k.Stat()
	if e != nil {
		return "preserved"
	}
	copyKey := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCopyTreeW")
	result, _, _ := copyKey.Call(uintptr(k), 0, uintptr(dst))
	saved, e := dst.Stat()
	if result != 0 || e != nil || saved.ValueCount != stamp.ValueCount {
		return "backup-failed"
	}
	latest, e := k.Stat()
	if e != nil || !latest.ModTime().Equal(stamp.ModTime()) || !valid() {
		return "preserved"
	}
	if registry.DeleteKey(parent, filepath.Base(uninstallEntry)) != nil {
		return "preserved"
	}
	k.Close()
	k = 0
	if again, e := registry.OpenKey(parent, filepath.Base(uninstallEntry), registry.READ); e == nil {
		again.Close()
		return "unverified"
	} else if !errors.Is(e, registry.ErrNotExist) {
		return "unverified"
	}
	return "archived"
}

// Older Inno builds used different publisher strings. The GUID, target,
// version, absent executable and product name all have to agree. Reuse
// a previous backup only after checking every value byte for byte.
func archiveUserLeaf(k registry.Key, dir string) string {
	valid := func() bool {
		name, _, a := k.GetStringValue("DisplayName")
		path, _, b := k.GetStringValue("InstallLocation")
		ver, _, c := k.GetStringValue("DisplayVersion")
		_, missing := os.Lstat(filepath.Join(dir, "Linzhuo.exe"))
		return a == nil && b == nil && c == nil && ver == "1.0.15" && strings.EqualFold(filepath.Clean(path), dir) &&
			(strings.HasPrefix(name, "邻桌") || strings.HasPrefix(name, "Linzhuo")) && errors.Is(missing, os.ErrNotExist)
	}
	if !valid() {
		return "preserved"
	}
	info, e := k.Stat()
	if e != nil {
		return "preserved"
	}
	backup, exists, e := registry.CreateKey(registry.CURRENT_USER, `Software\Linzhuo\ArchivedInstallers\1.0.15-verified`, registry.READ|registry.WRITE)
	if e == nil {
		defer backup.Close()
		if !exists {
			copyTree := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCopyTreeW")
			copyTree.Call(uintptr(k), 0, uintptr(backup))
		}
		if info.SubKeyCount == 0 && sameLegacyLeaf(k, backup) && valid() {
			if registry.DeleteKey(registry.CURRENT_USER, uninstallEntry) == nil {
				test, e := registry.OpenKey(registry.CURRENT_USER, uninstallEntry, registry.QUERY_VALUE)
				if e == nil {
					test.Close()
				} else if errors.Is(e, registry.ErrNotExist) || errors.Is(e, windows.ERROR_KEY_DELETED) {
					return "archived"
				}
			}
		}
	}
	// A retained uninstaller with subkeys must not be forcibly removed. Hide
	// only its obsolete Programs entry and retain every original value.
	if !valid() {
		return "preserved"
	}
	w, e := registry.OpenKey(registry.CURRENT_USER, uninstallEntry, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return "preserved"
	}
	defer w.Close()
	if old, _, err := w.GetIntegerValue("SystemComponent"); err == nil {
		if old == 1 {
			return "hidden"
		}
		return "preserved"
	} else if !errors.Is(err, registry.ErrNotExist) {
		return "preserved"
	}
	if valid() && w.SetDWordValue("SystemComponent", 1) == nil {
		if n, _, err := w.GetIntegerValue("SystemComponent"); err == nil && n == 1 {
			return "hidden"
		}
	}
	return "preserved"
}

func sameLegacyLeaf(a, b registry.Key) bool {
	names, e := a.ReadValueNames(-1)
	info, err := b.Stat()
	if e != nil || err != nil || info.SubKeyCount != 0 || len(names) == 0 || len(names) != int(info.ValueCount) {
		return false
	}
	x, y := make([]byte, 65536), make([]byte, 65536)
	for _, name := range names {
		n, t, e := a.GetValue(name, x)
		m, u, f := b.GetValue(name, y)
		if e != nil || f != nil || t != u || m != n || !bytes.Equal(x[:n], y[:m]) {
			return false
		}
	}
	return true
}

func cleanupUserInstall() byte {
	base, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil || windows.GetCurrentProcessToken().IsElevated() {
		return 0
	}
	dir := filepath.Join(base, "Programs", "Linzhuo")
	var code byte
	entry := archiveInstaller(registry.CURRENT_USER, 0, dir, "1.0.15")
	if entry == "archived" {
		code |= 1
	}
	if entry == "absent" {
		code |= 4
	}
	if entry == "hidden" {
		code |= 16
	}
	if entry == "version-changed" {
		code |= 8
	}
	if entry == "other-location" {
		code |= 32
	}
	if entry == "preserved" {
		code |= 64
	}
	old := filepath.Join(dir, "Linzhuo.exe.old")
	dst := filepath.Join(base, "Linzhuo", "ArchivedInstallers", "Linzhuo-1.0.15.exe.disabled")
	if _, e := os.Lstat(old); errors.Is(e, os.ErrNotExist) {
		code |= 128
		if diag.ArchivedBinaryVersion(dst) == "1.0.15.0" {
			code |= 2
		}
		return code
	}
	if _, err := os.Lstat(filepath.Join(dir, "Linzhuo.exe")); !errors.Is(err, os.ErrNotExist) || diag.DesktopBinaryVersion(old) != "1.0.15.0" {
		return code
	}
	archive := filepath.Join(base, "Linzhuo", "ArchivedInstallers")
	if os.MkdirAll(archive, 0700) != nil {
		return code
	}
	canonical, err := filepath.EvalSymlinks(archive)
	if err != nil || !strings.EqualFold(canonical, archive) {
		return code
	}
	from, _ := windows.UTF16PtrFromString(old)
	to, _ := windows.UTF16PtrFromString(dst)
	if windows.MoveFile(from, to) == nil && diag.ArchivedBinaryVersion(dst) == "1.0.15.0" {
		code |= 2
	}
	return code
}

func cleanupMachineInstall() {
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		id := windows.FOLDERID_ProgramFilesX64
		if view == registry.WOW64_32KEY {
			id = windows.FOLDERID_ProgramFilesX86
		}
		if pf, err := windows.KnownFolderPath(id, 0); err == nil {
			log.Printf("[install] legacy registration view=%d result=%s", view, archiveInstaller(registry.LOCAL_MACHINE, view, filepath.Join(pf, "Linzhuo"), "0.7.8"))
		}
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return
	}
	// A fixed local maintenance operation. No arguments from LAN, user files
	// or registry records are interpreted as commands.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, `WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-NonInteractive", "-Command", cleanupFirewall)
	cmd.Dir = system
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	data, err := cmd.Output()
	n, parse := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || parse != nil {
		log.Printf("[install] legacy firewall unverified (%v)", err)
		return
	}
	log.Printf("[install] stale inbound rules disabled=%d unresolved=%d", n%1000, n/1000)
}

const cleanupFirewall = `
$ErrorActionPreference='Stop'
Import-Module (Join-Path $PSHOME 'Modules\NetSecurity\NetSecurity.psd1')
$count=0
$failed=0
$rules=Get-NetFirewallRule -PolicyStore PersistentStore -Direction Inbound -Action Allow -Enabled True
foreach($rule in $rules){
 if ($rule.DisplayName -notmatch 'Linzhuo') {continue}
 try{
 $program=($rule|Get-NetFirewallApplicationFilter).Program
 if ($program -notmatch '^(?:D:\\test\\linzhuo(?:\\[^\\:.]+)*|C:\\Users\\[^\\:.]+\\AppData\\Local\\Programs\\Linzhuo|C:\\Program Files(?: \(x86\))?\\Linzhuo)\\Linzhuo\.exe$'){continue}
 if ([IO.Path]::GetFullPath($program) -ne $program) {continue}
 if (([IO.DriveInfo]::new([IO.Path]::GetPathRoot($program))).DriveType -ne 'Fixed') {continue}
 try { [void][IO.File]::GetAttributes($program); continue } catch [IO.FileNotFoundException] {} catch [IO.DirectoryNotFoundException] {} catch {continue}
 $rule | Disable-NetFirewallRule | Out-Null
 $changed=Get-NetFirewallRule -PolicyStore PersistentStore -Name ([WildcardPattern]::Escape($rule.Name))
 if([string]$changed.Enabled -eq 'False' -or [int]$changed.Enabled -eq 2){$count++}else{$failed++}
 }catch{$failed++}
}
[Console]::WriteLine([int]($count+$failed*1000))
`
