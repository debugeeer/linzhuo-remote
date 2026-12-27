package netrelay

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type nativeProxy struct{}

func desktopSupport() (string, string) {
	desktop := linuxDesktop()
	var scope string
	switch desktop {
	case "gnome":
		scope = "GNOME 桌面系统代理"
	case "kde5", "kde6":
		scope = "KDE Plasma " + strings.TrimPrefix(desktop, "kde") + " 桌面代理"
	default:
		return "", "请在 GNOME、Ubuntu 或 Unity 桌面安装 gsettings，或在 KDE Plasma 安装匹配的 kreadconfig 和 kwriteconfig 5/6。其他桌面可手动设置终端代理。"
	}
	// Planning reads only local desktop settings. The placeholder address
	// never reaches a socket or a write operation.
	if _, err := (&nativeProxy{}).plan(proxyRequest{Address: "192.168.1.1:7890", System: true}); err != nil {
		return scope, err.Error()
	}
	return scope, ""
}

const (
	linuxEnvKey    = "environment.d"
	linuxEnvHeader = "# Linzhuo relay - temporary\n"
	kdeMissing     = "__Linzhuo_missing_proxy_key__"
	gnomeUnset     = "unset:"
)

func linuxEnvPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) {
		return "", errProxyUnsupported
	}
	return filepath.Join(dir, "environment.d", "linzhuo-relay.conf"), nil
}
func linuxEnvData(address string) string {
	var b strings.Builder
	b.WriteString(linuxEnvHeader)
	for _, name := range []string{"http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		value := "http://" + address
		if name == "no_proxy" {
			value = proxyNoProxy
		}
		b.WriteString(name + "=" + value + "\n" + strings.ToUpper(name) + "=" + value + "\n")
	}
	return b.String()
}
func readLinuxEnv() (string, error) {
	path, err := linuxEnvPath()
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return "", errProxyUnsupported
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errProxyUnsupported
	}
	return "file:" + string(data), nil
}
func writeLinuxEnv(value string) error {
	path, err := linuxEnvPath()
	if err != nil {
		return err
	}
	if value == "" {
		if os.Remove(path) != nil {
			return errProxyRestore
		}
		return nil
	}
	if !strings.HasPrefix(value, "file:"+linuxEnvHeader) {
		return errProxySnapshot
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return errProxyUnsupported
	}
	// A hard link creates a complete file without replacing any concurrent
	// edit, even if another program took this name since the preflight.
	tmp, err := os.CreateTemp(dir, ".linzhuo-env-*")
	if err != nil {
		return errProxyUnsupported
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(strings.TrimPrefix(value, "file:"))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil || os.Link(tmp.Name(), path) != nil {
		return errProxyUnsupported
	}
	return nil
}

func linuxDesktop() string {
	name := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP") + ":" + os.Getenv("DESKTOP_SESSION"))
	switch {
	case strings.Contains(name, "kde"), strings.Contains(name, "plasma"):
		for _, n := range []string{"6", "5"} {
			_, a := exec.LookPath("kreadconfig" + n)
			_, b := exec.LookPath("kwriteconfig" + n)
			if a == nil && b == nil {
				return "kde" + n
			}
		}
	case strings.Contains(name, "gnome"), strings.Contains(name, "ubuntu"), strings.Contains(name, "unity"):
		if _, err := exec.LookPath("gsettings"); err == nil {
			return "gnome"
		}
	}
	return ""
}

func linuxDesktopEntries(desktop, address string) []proxyEntry {
	host, port, _ := net.SplitHostPort(address)
	var entries []proxyEntry
	add := func(k, v string) { entries = append(entries, proxyEntry{Key: desktop + ":" + k, After: v}) }
	switch desktop {
	case "gnome":
		add("http.use-authentication", "false")
		for _, scheme := range []string{"http", "https"} {
			add(scheme+".host", "'"+host+"'")
			add(scheme+".port", port)
		}
		// Disable a stale SOCKS fallback without changing its port.
		add("socks.host", "''")
		add("ignore-hosts", "['"+strings.ReplaceAll(proxyNoProxy, ",", "', '")+"']")
		add("mode", "'manual'")
	case "kde5", "kde6":
		add("httpProxy", "http://"+host+" "+port)
		add("httpsProxy", "http://"+host+" "+port)
		add("socksProxy", "")
		add("NoProxyFor", proxyNoProxy)
		add("ReversedException", "false")
		add("ProxyType", "1")
	}
	return entries
}

func (*nativeProxy) plan(r proxyRequest) ([]proxyEntry, error) {
	if r.WinHTTP {
		return nil, errProxyUnsupported
	}
	var entries []proxyEntry
	if r.System {
		desktop := linuxDesktop()
		entries = linuxDesktopEntries(desktop, r.Address)
		if len(entries) == 0 {
			return nil, errProxyUnsupported
		}
		if strings.HasPrefix(desktop, "kde") {
			help, err := proxyCommand(nil, "kwriteconfig"+strings.TrimPrefix(desktop, "kde"), "--help")
			if err != nil || !strings.Contains(help, "--delete") {
				return nil, errors.New("当前 KDE 工具不支持安全删除配置，无法保证断开后还原。请检查 kwriteconfig 版本")
			}
		}
		for i, e := range entries {
			if strings.HasPrefix(e.Key, "gnome:") {
				schema, key := gnomeProxyKey(strings.TrimPrefix(e.Key, "gnome:"))
				if writable, err := proxyCommand(nil, "gsettings", "writable", schema, key); err != nil || writable != "true" {
					return nil, errors.New("GNOME 代理设置不可写，请检查当前用户的桌面会话及管理策略")
				}
				// Keep an unset schema value unset when its inherited default
				// already matches what we need.
				if value, err := desktopProxyOption(e.Key, nil); err != nil {
					return nil, err
				} else if value == gnomeUnset+e.After {
					entries[i].After = value
				}
			}
		}
	}
	if r.Environment {
		if old, err := readLinuxEnv(); err != nil || old != "" {
			return nil, errors.New("environment.d 中存在同名文件或无法确认归属，未改动终端设置")
		}
		entries = append(entries, proxyEntry{Key: linuxEnvKey, After: "file:" + linuxEnvData(r.Address)})
	}
	return entries, nil
}

func gnomeProxyKey(name string) (string, string) {
	schema := "org.gnome.system.proxy"
	if group, key, ok := strings.Cut(name, "."); ok {
		return schema + "." + group, key
	}
	return schema, name
}

// Use the effective GSettings value even when it came from a schema default.
// Ignore saved servers when the active mode is automatic or disabled.
func (*nativeProxy) conflicts(entries []proxyEntry, _ string) ([]string, error) {
	changed := false
	var mode string
	for _, e := range entries {
		desktop, key, ok := strings.Cut(e.Key, ":")
		if !ok {
			continue
		}
		value := e.Before
		if desktop == "gnome" {
			value = strings.Trim(strings.TrimPrefix(value, gnomeUnset), "'\"")
		}
		changed = changed || e.Before != e.After
		if key == "mode" || key == "ProxyType" {
			mode = value
		}
	}
	if !changed {
		return nil, nil
	}
	switch mode {
	case "", "none", "0", kdeMissing:
		return nil, nil
	case "auto":
		return []string{"自动代理"}, nil
	case "2":
		return []string{"自动配置脚本（PAC）"}, nil
	case "3":
		return []string{"自动检测代理"}, nil
	case "4":
		return []string{"代理环境变量"}, nil
	case "manual", "1":
		return []string{"手动代理"}, nil
	default:
		return nil, errProxyUnsupported
	}
}

// A stale or malformed on-disk record cannot select an arbitrary tool,
// configuration file, schema, or key.
func desktopProxyOption(key string, write *string) (string, error) {
	desktop, name, _ := strings.Cut(key, ":")
	known := key == "gnome:socks.port" // Legacy gateway journal only.
	for _, e := range linuxDesktopEntries(desktop, "127.0.0.1:1") {
		if key == e.Key {
			known = true
			break
		}
	}
	if !known {
		return "", errProxySnapshot
	}
	if desktop == "gnome" {
		schema, k := gnomeProxyKey(name)
		if write == nil {
			v, err := proxyCommand(nil, "gsettings", "get", schema, k)
			if err != nil {
				return "", err
			}
			if _, err := exec.LookPath("dconf"); err == nil && (os.Getenv("GSETTINGS_BACKEND") == "" || os.Getenv("GSETTINGS_BACKEND") == "dconf") {
				path := "/system/proxy/" + strings.ReplaceAll(name, ".", "/")
				stored, err := proxyCommand(nil, "dconf", "read", path)
				if err != nil {
					return "", err
				}
				if stored == "" {
					return gnomeUnset + v, nil
				}
			}
			return v, nil
		}
		if strings.HasPrefix(*write, gnomeUnset) {
			return proxyCommand(nil, "gsettings", "reset", schema, k)
		}
		return proxyCommand(nil, "gsettings", "set", schema, k, *write)
	}
	ver := strings.TrimPrefix(desktop, "kde")
	args := []string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", name}
	if write == nil {
		v, err := proxyCommand(nil, "kreadconfig"+ver, append(args, "--default", kdeMissing)...)
		if strings.Contains(v, "@") && strings.HasSuffix(name, "Proxy") {
			return "", errors.New("当前 KDE 代理包含认证信息，无法保证完整还原，已取消切换")
		}
		return v, err
	}
	if *write == kdeMissing {
		args = append(args, "--delete")
	} else {
		args = append(args, "--", *write)
	}
	return proxyCommand(nil, "kwriteconfig"+ver, args...)
}

func (*nativeProxy) read(key string) (string, error) {
	if key == linuxEnvKey {
		return readLinuxEnv()
	}
	return desktopProxyOption(key, nil)
}
func (*nativeProxy) write(key, expected, value string) error {
	if key == linuxEnvKey {
		if current, err := readLinuxEnv(); err != nil || current != expected {
			return errProxyChanged
		}
		return writeLinuxEnv(value)
	}
	_, err := desktopProxyOption(key, &value)
	return err
}
func (*nativeProxy) confirm(r proxyRequest, entries []proxyEntry) error {
	if r.System && !strings.HasPrefix(entries[0].Key, linuxDesktop()+":") {
		return errProxyChanged
	}
	return nil
}

func (p *nativeProxy) releaseEditedGroups(entries []proxyEntry) {
	// An edit to just the host still owns its current port and the manual
	// mode. Reverting either would silently disable the replacement proxy.
	var prefixes []string
	for _, e := range entries {
		if !e.Pending && e.Before != e.After {
			continue
		}
		desktop, name, _ := strings.Cut(e.Key, ":")
		group, part, _ := strings.Cut(name, ".")
		if desktop == "gnome" && part != "host" && part != "port" {
			continue
		}
		if desktop != "gnome" && !strings.HasSuffix(name, "Proxy") {
			continue
		}
		value, err := p.read(e.Key)
		if err != nil || value == e.After || value == e.Before {
			continue
		}
		if desktop == "gnome" {
			prefixes = append(prefixes, "gnome:"+group+".", "gnome:mode")
		} else {
			prefixes = append(prefixes, desktop+":ProxyType")
		}
	}
	for i, e := range entries {
		for _, prefix := range prefixes {
			if strings.HasPrefix(e.Key, prefix) {
				entries[i].Pending = false
				break
			}
		}
	}
}
