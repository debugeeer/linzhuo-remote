package netrelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type nativeProxy struct{}

func desktopSupport() (string, string) {
	return "Windows 当前用户系统代理", ""
}

func lockProxyFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

// Original PAC URLs and environment variables may include credentials.
// Protect the complete record under the interactive user's DPAPI context.
func proxyDPAPI(data []byte, seal bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errProxySnapshot
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	return bytes.Clone(unsafe.Slice(out.Data, out.Size)), nil
}
func protectProxy(data []byte) ([]byte, error) {
	sealed, err := proxyDPAPI(data, true)
	if err != nil {
		return nil, err
	}
	return json.Marshal(sealed)
}
func unprotectProxy(data []byte) ([]byte, error) {
	var sealed []byte
	if err := json.Unmarshal(data, &sealed); err != nil {
		return nil, err
	}
	return proxyDPAPI(sealed, false)
}

var (
	proxyWininet        = windows.NewLazySystemDLL("wininet.dll")
	queryInternetOption = proxyWininet.NewProc("InternetQueryOptionW")
	setInternetOption   = proxyWininet.NewProc("InternetSetOptionW")
	freeInternetOption  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
	proxySendMessage    = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	errProxyINet        = errors.New("无法读写当前用户的系统代理，请检查权限和网络策略")
	errProxyEnv         = errors.New("无法安全读写当前用户的代理环境变量")
	errProxyWinHTTP     = errors.New("WinHTTP 用户代理不可用或受策略管理，请关闭 WinHTTP 同步后重试")
)

const (
	proxyPerConnection = 75 // INTERNET_OPTION_PER_CONNECTION_OPTION
	proxyFlags         = 1  // INTERNET_PER_CONN_FLAGS
	proxyServer        = 2
	proxyBypass        = 3
	proxyAutoURL       = 4
	proxyFlagsUI       = 10

	inetDirect     = 0x01 // PROXY_TYPE_DIRECT
	inetManual     = 0x02 // PROXY_TYPE_PROXY
	inetPAC        = 0x04 // PROXY_TYPE_AUTO_PROXY_URL
	inetAutoDetect = 0x08 // PROXY_TYPE_AUTO_DETECT
)

type inetSetting struct {
	Flags               uint32
	Server, Bypass, PAC string
}

// Legacy loopback journal recovery must not leave another field pointing
// at the old local gateway. The check does not apply to LAN proxy ports.
func windowsProxyEndpoint(raw string, port uint16) bool {
	if port == 0 {
		return false
	}
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "//") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || uint16(p) != port {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	ip, _ := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || ip.Unmap().IsLoopback()
}

func (v inetSetting) usesGateway(port uint16) bool {
	if v.Flags&inetPAC != 0 && windowsProxyEndpoint(v.PAC, port) {
		return true
	}
	if v.Flags&inetManual == 0 {
		return false
	}
	// WinINet accepts both a single server and "http=...;https=...".
	for _, part := range strings.FieldsFunc(v.Server, func(r rune) bool {
		return r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		if proto, server, ok := strings.Cut(part, "="); ok && !strings.ContainsAny(proto, ":/@?#") {
			part = server
		}
		if windowsProxyEndpoint(part, port) {
			return true
		}
	}
	return false
}

// Keep proxy URLs and environment values in the local snapshot. Only enabled
// settings matter because WinINet retains disabled server and PAC strings.
func (*nativeProxy) conflicts(entries []proxyEntry, _ string) ([]string, error) {
	var flags uint32
	var environment bool
	for _, e := range entries {
		if e.Before == e.After {
			continue
		}
		switch {
		case e.Key == "wininet":
			var v inetSetting
			if json.Unmarshal([]byte(e.Before), &v) != nil {
				return nil, errProxySnapshot
			}
			flags |= v.Flags
		case proxyEnvKey(e.Key) && e.Before != "":
			var v proxyEnvValue
			if json.Unmarshal([]byte(e.Before), &v) != nil {
				return nil, errProxySnapshot
			}
			environment = environment || strings.TrimSpace(v.Value) != ""
		}
	}
	var labels []string
	if flags&inetManual != 0 {
		labels = append(labels, "手动代理")
	}
	if flags&inetPAC != 0 {
		labels = append(labels, "自动配置脚本（PAC）")
	}
	if flags&inetAutoDetect != 0 {
		labels = append(labels, "自动检测代理")
	}
	if environment {
		labels = append(labels, "代理环境变量")
	}
	return labels, nil
}

// INTERNET_PER_CONN_OPTIONW contains a union large enough for FILETIME on
// both supported Windows architectures, aligned to a native pointer.
type inetOption struct {
	ID    uint32
	Value [8 / unsafe.Sizeof(uintptr(0))]uintptr
}
type inetList struct {
	Size          uint32
	Name          *uint16
	Count, Failed uint32
	Options       *inetOption
}

func queryInetSetting(flag uint32) (inetSetting, error) {
	options := [...]inetOption{{ID: flag}, {ID: proxyServer}, {ID: proxyBypass}, {ID: proxyAutoURL}}
	list := inetList{Count: uint32(len(options)), Options: &options[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	n := list.Size
	ok, _, _ := queryInternetOption.Call(0, proxyPerConnection, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&n)))
	var result inetSetting
	result.Flags = uint32(options[0].Value[0])
	for i, dest := range []*string{&result.Server, &result.Bypass, &result.PAC} {
		value := &options[i+1].Value[0]
		if *value != 0 {
			if ok != 0 {
				*dest = windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(value)))
			}
			freeInternetOption.Call(*value)
		}
	}
	if ok == 0 {
		return inetSetting{}, errProxyINet
	}
	return result, nil
}

func readInetSetting() (inetSetting, error) {
	setting, err := queryInetSetting(proxyFlagsUI)
	if err != nil {
		return queryInetSetting(proxyFlags)
	}
	return setting, nil
}

func writeInetSetting(expected string, value inetSetting) error {
	if err := checkProxyPolicy(); err != nil {
		return err
	}
	options := [...]inetOption{{ID: proxyFlags}, {ID: proxyServer}, {ID: proxyBypass}, {ID: proxyAutoURL}}
	options[0].Value[0] = uintptr(value.Flags)
	var stringsAlive [3]*uint16
	for i, s := range []string{value.Server, value.Bypass, value.PAC} {
		ptr, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return errProxyINet
		}
		stringsAlive[i] = ptr
		options[i+1].Value[0] = uintptr(unsafe.Pointer(ptr))
	}
	list := inetList{Count: uint32(len(options)), Options: &options[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	current, err := readInetSetting()
	if err != nil {
		return err
	}
	if proxyJSON(current) != expected {
		return errProxyChanged
	}
	ok, _, _ := setInternetOption.Call(0, proxyPerConnection, uintptr(unsafe.Pointer(&list)), uintptr(list.Size))
	runtime.KeepAlive(stringsAlive)
	if ok == 0 {
		return errProxyINet
	}
	// INTERNET_OPTION_SETTINGS_CHANGED and INTERNET_OPTION_REFRESH
	setInternetOption.Call(0, 39, 0, 0)
	setInternetOption.Call(0, 37, 0, 0)
	return nil
}

// Never let a user-scoped operation change a machine policy.
func checkProxyPolicy() error {
	for _, policy := range []struct {
		root       registry.Key
		path, name string
		blocked    uint64
	}{
		{registry.LOCAL_MACHINE, `Software\Policies\Microsoft\Windows\CurrentVersion\Internet Settings`, "ProxySettingsPerUser", 0},
		{registry.CURRENT_USER, `Software\Policies\Microsoft\Internet Explorer\Control Panel`, "Proxy", 1},
		{registry.LOCAL_MACHINE, `Software\Policies\Microsoft\Internet Explorer\Control Panel`, "Proxy", 1},
	} {
		k, err := registry.OpenKey(policy.root, policy.path, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return errProxyINet
		}
		n, _, err := k.GetIntegerValue(policy.name)
		k.Close()
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil || n == policy.blocked {
			return errProxyINet
		}
	}
	return nil
}

// The per-user advanced WinHTTP proxy can be backed by the same Internet
// Settings as WinINet. Check the actual WinHTTP view and refuse machine
// mode rather than changing a service-wide setting or issuing a reset.
func userWinHTTP(address string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return errProxyWinHTTP
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "netsh.exe"), "winhttp", "show", "advproxy")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return errProxyWinHTTP
	}
	return verifyUserWinHTTP(out, address)
}

func verifyUserWinHTTP(out []byte, address string) error {
	// Redirected console output can be UTF-16LE on Windows.
	if bytes.Contains(out, []byte{'{', 0}) {
		if len(out)%2 != 0 {
			return errProxyWinHTTP
		}
		words := make([]uint16, len(out)/2)
		for i := range words {
			words[i] = binary.LittleEndian.Uint16(out[2*i:])
		}
		out = []byte(string(utf16.Decode(words)))
	}
	start, end := bytes.IndexByte(out, '{'), bytes.LastIndexByte(out, '}')
	var settings struct {
		PerUserProxySettings, ProxyIsEnabled, AutoDetect, AutoConfigIsEnabled bool
		Proxy                                                                 string
	}
	if start < 0 || end < start || json.Unmarshal(out[start:end+1], &settings) != nil || !settings.PerUserProxySettings {
		return errProxyWinHTTP
	}
	if address != "" && (!settings.ProxyIsEnabled || configuredLANProxy(inetSetting{Flags: inetDirect | inetManual, Server: settings.Proxy}).String() != address || settings.AutoDetect || settings.AutoConfigIsEnabled) {
		return errProxyWinHTTP
	}
	return nil
}

type proxyEnvValue struct {
	Kind  uint32
	Value string
}

// Keep the exact original text and registry type, including unexpanded
// %VARS%. Some clients interpret a lone "*" differently from "*,...".
func windowsNoProxyPlan(before string) (proxyEntry, error) {
	var value proxyEnvValue
	if before == "" {
		value.Kind = registry.SZ
	} else if json.Unmarshal([]byte(before), &value) != nil || (value.Kind != registry.SZ && value.Kind != registry.EXPAND_SZ) {
		return proxyEntry{}, errProxySnapshot
	}
	seen := make(map[string]bool)
	for _, item := range strings.Split(value.Value, ",") {
		seen[strings.ToLower(strings.TrimSpace(item))] = true
	}
	if !seen["*"] {
		for _, item := range strings.Split(proxyNoProxy, ",") {
			if seen[item] {
				continue
			}
			if value.Value != "" && !strings.HasSuffix(value.Value, ",") {
				value.Value += ","
			}
			value.Value += item
		}
	}
	return proxyEntry{Key: "NO_PROXY", Before: before, After: proxyJSON(value)}, nil
}

func proxyEnvKey(key string) bool {
	switch key {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	return false
}
func readProxyEnv(key string) (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if err != nil {
		return "", errProxyEnv
	}
	defer k.Close()
	value, kind, err := k.GetStringValue(key)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil || (kind != registry.SZ && kind != registry.EXPAND_SZ) {
		return "", errProxyEnv
	}
	return proxyJSON(proxyEnvValue{kind, value}), nil
}

func writeProxyEnv(key, expected, raw string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
	if err != nil {
		return errProxyEnv
	}
	defer k.Close()
	current, err := readProxyEnv(key)
	if err != nil {
		return err
	}
	if current != expected {
		return errProxyChanged
	}
	if raw == "" {
		err = k.DeleteValue(key)
		if errors.Is(err, registry.ErrNotExist) {
			err = nil
		}
	} else {
		var entry proxyEnvValue
		if json.Unmarshal([]byte(raw), &entry) != nil {
			return errProxySnapshot
		}
		switch entry.Kind {
		case registry.SZ:
			err = k.SetStringValue(key, entry.Value)
		case registry.EXPAND_SZ:
			err = k.SetExpandStringValue(key, entry.Value)
		default:
			return errProxySnapshot
		}
	}
	if err != nil {
		return errProxyEnv
	}
	return nil
}

func (*nativeProxy) notify(entries []proxyEntry) {
	for _, e := range entries {
		if proxyEnvKey(e.Key) {
			label, _ := windows.UTF16PtrFromString("Environment")
			// A hung window must not indefinitely block proxy restoration.
			proxySendMessage.Call(0xffff, 0x1a, 0, uintptr(unsafe.Pointer(label)), 2, 150, 0)
			return
		}
	}
}

func (*nativeProxy) plan(r proxyRequest) ([]proxyEntry, error) {
	var entries []proxyEntry
	if r.WinHTTP {
		if !r.System {
			return nil, errors.New("WinHTTP 用户代理同步需要同时启用系统代理")
		}
		if err := userWinHTTP(""); err != nil {
			return nil, err
		}
	}
	if r.System {
		if err := checkProxyPolicy(); err != nil {
			return nil, err
		}
		current, err := readInetSetting()
		if err != nil {
			return nil, err
		}
		entries = append(entries, windowsProxyPlan(current, r.Address))
	}
	if r.Environment {
		before, err := readProxyEnv("NO_PROXY")
		if err != nil {
			return nil, err
		}
		bypass, err := windowsNoProxyPlan(before)
		if err != nil {
			return nil, err
		}
		value := proxyJSON(proxyEnvValue{registry.SZ, "http://" + r.Address})
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
			entries = append(entries, proxyEntry{Key: name, After: value})
		}
		entries = append(entries, bypass)
	}
	return entries, nil
}

func windowsProxyPlan(current inetSetting, address string) proxyEntry {
	// The same endpoint needs no write. An explicitly confirmed takeover
	// can still choose a different restoration baseline.
	target := inetSetting{Flags: inetDirect | inetManual, Server: address, Bypass: proxyBypassWindows()}
	if ep := configuredLANProxy(current); ep.IsValid() && ep.String() == address {
		target = current
	}
	return proxyEntry{Key: "wininet", Before: proxyJSON(current), After: proxyJSON(target)}
}
func (*nativeProxy) read(key string) (string, error) {
	if key == "wininet" {
		value, err := readInetSetting()
		return proxyJSON(value), err
	}
	if proxyEnvKey(key) {
		return readProxyEnv(key)
	}
	return "", errProxySnapshot
}
func (*nativeProxy) write(key, expected, raw string) error {
	if key == "wininet" {
		var v inetSetting
		if json.Unmarshal([]byte(raw), &v) != nil {
			return errProxySnapshot
		}
		return writeInetSetting(expected, v)
	}
	if proxyEnvKey(key) {
		return writeProxyEnv(key, expected, raw)
	}
	return errProxySnapshot
}
func (*nativeProxy) confirm(r proxyRequest, entries []proxyEntry) error {
	if r.WinHTTP {
		return userWinHTTP(r.Address)
	}
	return nil
}
func (*nativeProxy) mergeRestore(e proxyEntry, current string) (string, error) {
	if e.Key != "wininet" {
		if proxyEnvKey(e.Key) && e.Key != "NO_PROXY" && current != "" {
			var after, now proxyEnvValue
			if json.Unmarshal([]byte(e.After), &after) != nil || json.Unmarshal([]byte(current), &now) != nil {
				return "", errProxySnapshot
			}
			ep, err := netip.ParseAddrPort(strings.TrimPrefix(after.Value, "http://"))
			if err != nil {
				return "", errProxySnapshot
			}
			if ep.Addr().IsLoopback() && windowsProxyEndpoint(now.Value, ep.Port()) {
				return "", errProxyRestore
			}
		}
		return current, nil
	}
	var before, after, now inetSetting
	if json.Unmarshal([]byte(e.Before), &before) != nil || json.Unmarshal([]byte(e.After), &after) != nil || json.Unmarshal([]byte(current), &now) != nil {
		return "", errProxySnapshot
	}
	ep, err := netip.ParseAddrPort(after.Server)
	if err != nil {
		// A matching manual proxy can retain its original http=...;https=...
		// spelling when the user takes it over.
		ep = configuredLANProxy(after)
		if !ep.IsValid() {
			return "", errProxySnapshot
		}
	}
	if now.Server != after.Server {
		if ep.Addr().IsLoopback() && now.usesGateway(ep.Port()) {
			return "", errProxyRestore
		}
		return current, nil
	}
	now.Server = before.Server
	if now.Flags == after.Flags {
		now.Flags = before.Flags
	}
	if now.Bypass == after.Bypass {
		now.Bypass = before.Bypass
	}
	if now.PAC == after.PAC {
		now.PAC = before.PAC
	}
	if ep.Addr().IsLoopback() && now.usesGateway(ep.Port()) {
		return "", errProxyRestore
	}
	return proxyJSON(now), nil
}
