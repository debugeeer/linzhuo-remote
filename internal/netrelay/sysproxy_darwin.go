package netrelay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type nativeProxy struct{}

func desktopSupport() (string, string) {
	const scope = "macOS 主网络服务的 HTTP 和 HTTPS 代理，切换和恢复时可能需要系统授权"
	id, err := activeProxyService()
	if err == nil {
		_, err = (&nativeProxy{}).read(id)
	}
	if err != nil {
		return scope, err.Error()
	}
	return scope, ""
}

var (
	macServiceID     = regexp.MustCompile("(?i)^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$")
	errMacService    = errors.New("无法确认当前网络服务，请连接网络后重试")
	errMacPermission = errors.New("macOS 未允许修改该网络服务的代理设置")
)

// Use the service UUID and a single SCPreferences commit. networksetup alone
// cannot faithfully restore an absent server, and display names can change.
func activeProxyService() (string, error) {
	for _, family := range []string{"IPv4", "IPv6"} {
		state, err := proxyCommand([]byte("show State:/Network/Global/"+family+"\n"), "/usr/sbin/scutil")
		if err != nil {
			continue
		}
		for _, line := range strings.Split(state, "\n") {
			key, id, ok := strings.Cut(line, ":")
			id = strings.TrimSpace(id)
			if ok && strings.TrimSpace(key) == "PrimaryService" && macServiceID.MatchString(id) {
				return id, nil
			}
		}
	}
	return "", errMacService
}

type macProxyAPI struct {
	cfString         func(uintptr, string, uint32) uintptr
	cfRelease        func(uintptr)
	cfData           func(uintptr, []byte, int) uintptr
	cfBytes          func(uintptr) *byte
	cfLength         func(uintptr) int
	toPlist          func(uintptr, uintptr, int, uintptr, uintptr) uintptr
	fromPlist        func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr
	authorize        func(uintptr, uintptr, uint32, *uintptr) int32
	releaseAuth      func(uintptr, uint32) int32
	create           func(uintptr, uintptr, uintptr) uintptr
	createAuthorized func(uintptr, uintptr, uintptr, uintptr) uintptr
	lock             func(uintptr, bool) bool
	unlock           func(uintptr) bool
	service          func(uintptr, uintptr) uintptr
	protocol         func(uintptr, uintptr) uintptr
	enabled          func(uintptr) bool
	get              func(uintptr) uintptr
	set              func(uintptr, uintptr) bool
	commit           func(uintptr) bool
	apply            func(uintptr) bool
}

var macAPI = sync.OnceValues(func() (*macProxyAPI, error) {
	var api macProxyAPI
	for framework, funcs := range map[string]map[string]any{
		"CoreFoundation": {
			"CFStringCreateWithCString": &api.cfString, "CFRelease": &api.cfRelease,
			"CFDataCreate": &api.cfData, "CFDataGetBytePtr": &api.cfBytes, "CFDataGetLength": &api.cfLength,
			"CFPropertyListCreateData": &api.toPlist, "CFPropertyListCreateWithData": &api.fromPlist,
		},
		"Security": {"AuthorizationCreate": &api.authorize, "AuthorizationFree": &api.releaseAuth},
		"SystemConfiguration": {
			"SCPreferencesCreate": &api.create, "SCPreferencesCreateWithAuthorization": &api.createAuthorized,
			"SCPreferencesLock": &api.lock, "SCPreferencesUnlock": &api.unlock,
			"SCNetworkServiceCopy": &api.service, "SCNetworkServiceCopyProtocol": &api.protocol,
			"SCNetworkProtocolGetEnabled": &api.enabled, "SCNetworkProtocolGetConfiguration": &api.get,
			"SCNetworkProtocolSetConfiguration": &api.set, "SCPreferencesCommitChanges": &api.commit,
			"SCPreferencesApplyChanges": &api.apply,
		},
	} {
		lib, err := purego.Dlopen("/System/Library/Frameworks/"+framework+".framework/"+framework, purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return nil, errProxyUnsupported
		}
		for name, fn := range funcs {
			sym, err := purego.Dlsym(lib, name)
			if err != nil {
				return nil, errProxyUnsupported
			}
			purego.RegisterFunc(fn, sym)
		}
	}
	return &api, nil
})

func (api *macProxyAPI) open(id string, edit func(uintptr, uintptr) error, write bool) error {
	if !macServiceID.MatchString(id) {
		return errProxySnapshot
	}
	app := api.cfString(0, "Linzhuo", 0x08000100)
	if app == 0 {
		return errMacPermission
	}
	defer api.cfRelease(app)
	var prefs uintptr
	if write {
		var auth uintptr
		if api.authorize(0, 0, 0, &auth) != 0 || auth == 0 {
			return errMacPermission
		}
		defer api.releaseAuth(auth, 0)
		prefs = api.createAuthorized(0, app, 0, auth)
	} else {
		prefs = api.create(0, app, 0)
	}
	if prefs == 0 {
		return errMacPermission
	}
	defer api.cfRelease(prefs)
	if write {
		if !api.lock(prefs, false) {
			return errMacPermission
		}
		defer api.unlock(prefs)
	}
	serviceID := api.cfString(0, id, 0x08000100)
	if serviceID == 0 {
		return errMacService
	}
	defer api.cfRelease(serviceID)
	service := api.service(prefs, serviceID)
	if service == 0 {
		return errMacService
	}
	defer api.cfRelease(service)
	kind := api.cfString(0, "Proxies", 0x08000100)
	if kind == 0 {
		return errMacService
	}
	defer api.cfRelease(kind)
	proto := api.protocol(service, kind)
	if proto == 0 {
		return errMacService
	}
	defer api.cfRelease(proto)
	if !api.enabled(proto) {
		return errProxyUnsupported
	}
	return edit(prefs, proto)
}

func (api *macProxyAPI) config(proto uintptr) (map[string]any, error) {
	config := api.get(proto)
	if config == 0 {
		return map[string]any{}, nil
	}
	data := api.toPlist(0, config, 100, 0, 0) // kCFPropertyListXMLFormat_v1_0
	if data == 0 {
		return nil, errProxyUnsupported
	}
	defer api.cfRelease(data)
	size := api.cfLength(data)
	if size <= 0 || size > maxProxySnapshot {
		return nil, errProxyUnsupported
	}
	value, err := proxyCommand(bytes.Clone(unsafe.Slice(api.cfBytes(data), size)), "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	var out map[string]any
	if err != nil || json.Unmarshal([]byte(value), &out) != nil || out == nil {
		return nil, errProxyUnsupported
	}
	return out, nil
}

func (api *macProxyAPI) save(prefs, proto uintptr, value map[string]any) error {
	xml, err := proxyCommand([]byte(proxyJSON(value)), "/usr/bin/plutil", "-convert", "xml1", "-o", "-", "-")
	if err != nil {
		return err
	}
	data := api.cfData(0, []byte(xml), len(xml))
	if data == 0 {
		return errProxyUnsupported
	}
	defer api.cfRelease(data)
	config := api.fromPlist(0, data, 0, 0, 0)
	if config == 0 {
		return errProxyUnsupported
	}
	defer api.cfRelease(config)
	if !api.set(proto, config) || !api.commit(prefs) || !api.apply(prefs) {
		return errMacPermission
	}
	return nil
}

func macProxyValues(address string) map[string]any {
	a := netip.MustParseAddrPort(address)
	values := map[string]any{
		"ExceptionsList":         strings.Split(strings.Replace(proxyNoProxy, ",.local", ",*.local", 1), ","),
		"ExcludeSimpleHostnames": 1,
		"ProxyAutoConfigEnable":  0, "ProxyAutoDiscoveryEnable": 0,
		"SOCKSEnable": 0,
	}
	for _, k := range []string{"HTTP", "HTTPS"} {
		values[k+"Enable"] = 1
		values[k+"Proxy"] = a.Addr().String()
		values[k+"Port"] = int(a.Port())
	}
	return values
}

func (p *nativeProxy) plan(r proxyRequest) ([]proxyEntry, error) {
	if r.Environment || r.WinHTTP || !r.System {
		return nil, errProxyUnsupported
	}
	id, err := activeProxyService()
	if err != nil {
		return nil, err
	}
	before, err := p.read(id)
	if err != nil {
		return nil, err
	}
	return macProxyPlan(id, before, r.Address)
}

func macProxyPlan(id, before, address string) ([]proxyEntry, error) {
	var current map[string]any
	if json.Unmarshal([]byte(before), &current) != nil || current == nil {
		return nil, errProxySnapshot
	}
	values := macProxyValues(address)
	for _, k := range []string{"SOCKSProxy", "SOCKSPort", macPACGuard} {
		if v, ok := current[k]; ok {
			values[k] = v
		}
	}
	return []proxyEntry{{Key: id, Before: before, After: proxyJSON(values)}}, nil
}

// Match only keys managed by Linzhuo. Keep SOCKS host/port for recovery
// of older loopback leases. Never compare unrelated network preferences.
var macProxyGroups = []struct {
	code, label string
	keys        []string
}{
	{"http", " HTTP 代理", []string{"HTTPEnable", "HTTPProxy", "HTTPPort"}},
	{"https", " HTTPS 代理", []string{"HTTPSEnable", "HTTPSProxy", "HTTPSPort"}},
	{"socks", " SOCKS 代理", []string{"SOCKSEnable", "SOCKSProxy", "SOCKSPort"}},
	{"pac", "代理自动配置（PAC）设置", []string{"ProxyAutoConfigEnable"}},
	{"auto-detect", "自动检测代理开关", []string{"ProxyAutoDiscoveryEnable"}},
	{"bypass", "代理绕过规则", []string{"ExceptionsList", "ExcludeSimpleHostnames"}},
}

// Compare the effective settings, never writing normalized data back.
// SCPreferences snapshots are decoded from plutil JSON, so numbers here
// are float64. Unknown types and malformed values must not become defaults.
func macField(config map[string]any, key string) string {
	value, present := config[key]
	if strings.HasSuffix(key, "Enable") || key == "ExcludeSimpleHostnames" {
		switch {
		case !present || value == false || value == "0":
			return "0"
		case value == true || value == "1":
			return "1"
		}
	}
	if !present {
		return ""
	}
	if strings.HasSuffix(key, "Port") {
		if s, ok := value.(string); ok {
			if n, err := strconv.ParseUint(s, 10, 16); err == nil && n > 0 && strconv.FormatUint(n, 10) == s {
				return s
			}
		}
	}
	if key == "ExceptionsList" {
		if items, ok := value.([]any); ok {
			sorted := make([]string, len(items))
			for i, item := range items {
				s, ok := item.(string)
				if !ok {
					return proxyJSON(value)
				}
				sorted[i] = s
			}
			slices.Sort(sorted)
			return proxyJSON(sorted)
		}
	}
	return proxyJSON(value)
}

func (*nativeProxy) compare(want, current string) error {
	return compareMacProxy(want, current, false)
}

func (*nativeProxy) compareActive(want, current string) error {
	return compareMacProxy(want, current, true)
}

func compareMacProxy(want, current string, active bool) error {
	var desired, actual map[string]any
	if json.Unmarshal([]byte(want), &desired) != nil || json.Unmarshal([]byte(current), &actual) != nil || desired == nil || actual == nil {
		return errProxySnapshot
	}
	if active && macField(desired, "SOCKSEnable") == "0" && macField(actual, "SOCKSEnable") == "0" {
		for _, key := range []string{"SOCKSProxy", "SOCKSPort"} {
			delete(desired, key)
			delete(actual, key)
		}
	}
	if macField(desired, macPACGuard) != macField(actual, macPACGuard) {
		return &proxyChangeError{"pac", "代理自动配置（PAC）内容"}
	}
	delete(desired, macPACGuard)
	delete(actual, macPACGuard)
	for _, group := range macProxyGroups {
		for _, k := range group.keys {
			if macField(desired, k) != macField(actual, k) {
				return &proxyChangeError{group.code, group.label}
			}
			delete(desired, k)
			delete(actual, k)
		}
	}
	if len(desired) != 0 || len(actual) != 0 {
		return errProxySnapshot
	}
	return nil
}

// Local comparison metadata only. It must never be added to macProxyGroups
// (the list of native keys we write), diagnostics, or status responses.
const macPACGuard = "$linzhuoPACDigest"

func macProxySubset(config map[string]any) (string, error) {
	pac := map[string]any{}
	for k, v := range config {
		if (strings.Contains(k, "User") || strings.Contains(k, "Password")) && v != "" {
			return "", &proxyChangeError{"auth", "代理认证设置"}
		}
		if strings.HasPrefix(k, "ProxyAutoConfig") && k != "ProxyAutoConfigEnable" {
			pac[k] = v
		}
	}
	fields := map[string]any{}
	if len(pac) != 0 {
		// PAC URLs can carry access tokens, and scripts can contain private
		// hostnames. Retain only a change detector, never their contents.
		sum := sha256.Sum256([]byte(proxyJSON(pac)))
		fields[macPACGuard] = hex.EncodeToString(sum[:])
	}
	for _, group := range macProxyGroups {
		for _, k := range group.keys {
			if v, exists := config[k]; exists {
				fields[k] = v
			}
		}
	}
	return proxyJSON(fields), nil
}

func (*nativeProxy) conflicts(entries []proxyEntry, _ string) ([]string, error) {
	if len(entries) != 1 {
		return nil, errProxySnapshot
	}
	var settings map[string]any
	if json.Unmarshal([]byte(entries[0].Before), &settings) != nil || settings == nil {
		return nil, errProxySnapshot
	}
	if entries[0].Before == entries[0].After {
		return nil, nil
	}
	enabled := func(key string) bool {
		v := settings[key+"Enable"]
		return v == float64(1) || v == true || v == "1"
	}
	var labels []string
	if enabled("HTTP") || enabled("HTTPS") || enabled("SOCKS") {
		labels = append(labels, "手动代理")
	}
	if enabled("ProxyAutoConfig") {
		labels = append(labels, "自动配置脚本（PAC）")
	}
	if enabled("ProxyAutoDiscovery") {
		labels = append(labels, "自动检测代理")
	}
	return labels, nil
}

func (*nativeProxy) read(key string) (string, error) {
	api, err := macAPI()
	if err != nil {
		return "", err
	}
	var result string
	err = api.open(key, func(_, proto uintptr) error {
		config, err := api.config(proto)
		if err != nil {
			return err
		}
		result, err = macProxySubset(config)
		return err
	}, false)
	return result, err
}

func (p *nativeProxy) write(key, expected, raw string) error {
	api, err := macAPI()
	if err != nil {
		return err
	}
	var target map[string]any
	if json.Unmarshal([]byte(raw), &target) != nil || target == nil {
		return errProxySnapshot
	}
	return api.open(key, func(prefs, proto uintptr) error {
		config, err := api.config(proto)
		if err != nil {
			return err
		}
		// Authorization may take time. Recheck under the OS preference lock
		// before touching settings that the user could have edited meanwhile.
		current, err := macProxySubset(config)
		if err != nil {
			return err
		}
		if err := p.compare(expected, current); err != nil {
			return err
		}
		for _, group := range macProxyGroups {
			for _, k := range group.keys {
				if value, exists := target[k]; exists {
					config[k] = value
				} else {
					delete(config, k)
				}
			}
		}
		return api.save(prefs, proto, config)
	}, true)
}

func (*nativeProxy) mergeRestore(e proxyEntry, current string) (string, error) {
	var old, after, now map[string]any
	if json.Unmarshal([]byte(e.Before), &old) != nil || json.Unmarshal([]byte(e.After), &after) != nil || json.Unmarshal([]byte(current), &now) != nil || now == nil || old == nil || after == nil {
		return "", errProxySnapshot
	}
	// Decide ownership from the original snapshot. Looking up a port
	// after restoring its host made the outcome depend on Go map order.
	// The PAC target itself belongs to the user. If it changed (including
	// a newly present target in a legacy lease), keep the current switch.
	preserve := map[string]bool{
		macPACGuard:             true,
		"ProxyAutoConfigEnable": macField(old, macPACGuard) != macField(now, macPACGuard),
	}
	for _, prefix := range []string{"HTTP", "HTTPS", "SOCKS"} {
		keys := []string{prefix + "Enable", prefix + "Proxy", prefix + "Port"}
		for _, k := range keys {
			if macField(now, k) != macField(after, k) {
				for _, key := range keys {
					preserve[key] = true
				}
				break
			}
		}
	}
	for k := range after {
		if preserve[k] {
			continue
		}
		if macField(now, k) != macField(after, k) {
			continue
		}
		if original, exists := old[k]; exists {
			now[k] = original
		} else {
			delete(now, k)
		}
	}
	return proxyJSON(now), nil
}

func (*nativeProxy) confirm(_ proxyRequest, entries []proxyEntry) error {
	id, err := activeProxyService()
	if err != nil {
		return err
	}
	if len(entries) != 1 || !strings.EqualFold(id, entries[0].Key) {
		return &proxyChangeError{"service", "当前网络服务"}
	}
	return nil
}
