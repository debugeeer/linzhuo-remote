package host

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/pion/webrtc/v4"
)

const (
	maxForegroundCheckRequestBytes = 8 << 10
	maxForegroundCheckIDLen        = 128
	maxForegroundCustomRules       = 64
	maxForegroundRuleLen           = 64
)

// ForegroundGuardResult holds a strictly sanitized classification of the active
// foreground application. Raw user window titles, paths, and process arguments
// are NEVER returned, stored, or logged.
type ForegroundGuardResult struct {
	Sensitive bool   `json:"sensitive"`
	App       string `json:"app,omitempty"`
	Category  string `json:"category,omitempty"`
}

// foregroundAppRawInfo stays strictly local to the host OS and is NEVER
// serialized, logged, or sent over the network.
type foregroundAppRawInfo struct {
	ExeName     string
	WindowTitle string
	BundleID    string
}

// detectForegroundAppFunc is overridden only in unit tests so control-channel
// foreground-check behavior can be verified deterministically on any OS.
var detectForegroundAppFunc func() ForegroundGuardResult

// detectForegroundAppInfoFunc is overridden only in unit tests to verify custom
// extraKeywords / allowKeywords classification on any OS.
var detectForegroundAppInfoFunc = detectForegroundAppInfo

// NormalizeForegroundKeywords trims, lowercases, deduplicates, and bounds
// user-supplied sensitive-app or allowlist keyword entries.
func NormalizeForegroundKeywords(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "" || len(s) < 2 {
			continue
		}
		if len(s) > maxForegroundRuleLen {
			s = s[:maxForegroundRuleLen]
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
		if len(out) >= maxForegroundCustomRules {
			break
		}
	}
	return out
}

// ClassifyForegroundApp maps an active window's executable name, window title,
// and/or macOS bundle identifier into a strictly sanitized canonical label.
// The raw windowTitle is used solely for local keyword classification and is
// NEVER copied into the returned ForegroundGuardResult.
func ClassifyForegroundApp(exeName, windowTitle, bundleID string) ForegroundGuardResult {
	return ClassifyForegroundAppWithRules(exeName, windowTitle, bundleID, nil, nil)
}

// ClassifyForegroundAppWithRules applies both built-in sensitive-app rules and
// optional user-configured extra sensitive keywords / allowlist keywords.
// OS UAC dialogs cannot be bypassed by allowKeywords. Raw windowTitle is NEVER
// copied into the returned result.
func ClassifyForegroundAppWithRules(exeName, windowTitle, bundleID string, extraKeywords, allowKeywords []string) ForegroundGuardResult {
	exe := extractNormalizedExeName(exeName)
	exeStem := strings.TrimSuffix(exe, ".exe")
	bundle := strings.ToLower(strings.TrimSpace(bundleID))
	title := strings.ToLower(strings.TrimSpace(windowTitle))
	allow := NormalizeForegroundKeywords(allowKeywords)
	extra := NormalizeForegroundKeywords(extraKeywords)

	// Built-in UAC dialog is never allowlisted.
	if exe == "consent.exe" {
		return ForegroundGuardResult{Sensitive: true, App: "UAC", Category: "uac"}
	}

	isAllowed := func(canonicalApp string) bool {
		if len(allow) == 0 {
			return false
		}
		appLower := strings.ToLower(strings.TrimSpace(canonicalApp))
		for _, kw := range allow {
			if (appLower != "" && (appLower == kw || strings.Contains(appLower, kw))) ||
				(exeStem != "" && (exeStem == kw || strings.Contains(exeStem, kw))) ||
				(bundle != "" && strings.Contains(bundle, kw)) {
				return true
			}
		}
		return false
	}

	base := classifyBuiltInForegroundApp(exe, exeStem, bundle, title)
	if base.Sensitive {
		if isAllowed(base.App) {
			return ForegroundGuardResult{}
		}
		return base
	}

	for _, kw := range extra {
		matched := false
		if len(kw) <= 3 && isAllASCIIAlphaNum(kw) {
			matched = hasASCIIToken(exeStem, kw) || hasASCIIToken(bundle, kw) || hasASCIIToken(title, kw)
		} else {
			matched = strings.Contains(exeStem, kw) || strings.Contains(bundle, kw) || strings.Contains(title, kw)
		}
		if matched {
			if isAllowed(kw) {
				return ForegroundGuardResult{}
			}
			return ForegroundGuardResult{Sensitive: true, App: kw, Category: "custom"}
		}
	}
	return ForegroundGuardResult{}
}

func isAllASCIIAlphaNum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIAlphaNum(s[i]) {
			return false
		}
	}
	return true
}

func classifyBuiltInForegroundApp(exe, exeStem, bundle, title string) ForegroundGuardResult {
	// 1. OS security dialogs, UAC, and self-protected antivirus UIs.
	switch exe {
	case "consent.exe":
		return ForegroundGuardResult{Sensitive: true, App: "UAC", Category: "uac"}
	case "sechealthui.exe", "msascui.exe", "msascuil.exe", "securityhealthsystray.exe":
		return ForegroundGuardResult{Sensitive: true, App: "Windows Security", Category: "security"}
	case "360tray.exe", "360safe.exe", "360sd.exe", "zhudongfangyu.exe":
		return ForegroundGuardResult{Sensitive: true, App: "360 Security", Category: "security"}
	case "usysdiag.exe", "hrtray.exe", "hipsmain.exe", "hipstray.exe":
		return ForegroundGuardResult{Sensitive: true, App: "Huorong Security", Category: "security"}
	}
	if bundle == "com.apple.securityagent" || strings.HasPrefix(bundle, "com.apple.securityagent.") {
		return ForegroundGuardResult{Sensitive: true, App: "macOS Security", Category: "security"}
	}
	if bundle == "com.apple.keychainaccess" || exeStem == "keychain access" {
		return ForegroundGuardResult{Sensitive: true, App: "Keychain Access", Category: "password_manager"}
	}
	if bundle == "com.apple.passwords" {
		return ForegroundGuardResult{Sensitive: true, App: "Apple Passwords", Category: "password_manager"}
	}

	// 2. Anti-automation personal messaging applications.
	switch exe {
	case "wechat.exe", "weixin.exe", "wechat", "weixin", "wechatappex.exe":
		return ForegroundGuardResult{Sensitive: true, App: "WeChat", Category: "messaging"}
	case "qq.exe", "qq", "qqnt.exe", "tim.exe":
		return ForegroundGuardResult{Sensitive: true, App: "QQ", Category: "messaging"}
	}
	if strings.Contains(bundle, "com.tencent.xinwechat") || strings.Contains(bundle, "com.tencent.wechat") {
		return ForegroundGuardResult{Sensitive: true, App: "WeChat", Category: "messaging"}
	}
	if bundle == "com.tencent.qq" || strings.HasPrefix(bundle, "com.tencent.qq.") {
		return ForegroundGuardResult{Sensitive: true, App: "QQ", Category: "messaging"}
	}

	// 3. Password managers & credential vaults.
	if strings.Contains(exeStem, "1password") || strings.Contains(bundle, "1password") || strings.Contains(bundle, "agilebits") {
		return ForegroundGuardResult{Sensitive: true, App: "1Password", Category: "password_manager"}
	}
	if strings.Contains(exeStem, "bitwarden") || strings.Contains(bundle, "bitwarden") {
		return ForegroundGuardResult{Sensitive: true, App: "Bitwarden", Category: "password_manager"}
	}
	if strings.Contains(exeStem, "keepass") || strings.Contains(bundle, "keepass") {
		return ForegroundGuardResult{Sensitive: true, App: "KeePass", Category: "password_manager"}
	}
	if strings.Contains(exeStem, "enpass") || strings.Contains(bundle, "enpass") {
		return ForegroundGuardResult{Sensitive: true, App: "Enpass", Category: "password_manager"}
	}

	// 4. Payment & banking clients or browser pages (process, bundle, or title keywords).
	if strings.Contains(exeStem, "alipay") || strings.Contains(bundle, "alipay") ||
		strings.Contains(title, "alipay") || strings.Contains(title, "支付宝") {
		return ForegroundGuardResult{Sensitive: true, App: "Alipay", Category: "banking"}
	}
	if matchesBankingKeyword(exeStem, bundle, title) {
		return ForegroundGuardResult{Sensitive: true, App: "Banking", Category: "banking"}
	}

	return ForegroundGuardResult{}
}

func extractNormalizedExeName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Handle Windows paths even when ClassifyForegroundApp runs on Linux/macOS tests.
	s = strings.ReplaceAll(s, "\\", "/")
	return strings.ToLower(strings.TrimSpace(filepath.Base(s)))
}

func matchesBankingKeyword(exeStem, bundle, title string) bool {
	// High-specificity substrings safe across process names, bundles, and titles.
	directKeywords := []string{
		"icbc",
		"cmbchina",
		"abchina",
		"bankcomm",
		"网银",
		"网上银行",
		"手机银行",
		"安全控件",
		"支付密码",
		"工商银行",
		"招商银行",
		"建设银行",
		"中国银行",
	}
	for _, kw := range directKeywords {
		if strings.Contains(exeStem, kw) || strings.Contains(bundle, kw) || strings.Contains(title, kw) {
			return true
		}
	}

	// Short bank acronyms require token boundaries so normal apps/words (e.g. "ccbuild", "block") never false-positive.
	tokenKeywords := []string{"ccb", "boc"}
	for _, tok := range tokenKeywords {
		if hasASCIIToken(exeStem, tok) || hasASCIIToken(bundle, tok) || hasASCIIToken(title, tok) {
			return true
		}
	}
	return false
}

func hasASCIIToken(s, token string) bool {
	if s == "" || token == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(s[start:], token)
		if idx < 0 {
			return false
		}
		abs := start + idx
		leftOK := abs == 0 || !isASCIIAlphaNum(s[abs-1])
		end := abs + len(token)
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
	}
}

func isASCIIAlphaNum(b byte) bool {
	r := rune(b)
	return unicode.IsDigit(r) || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

type foregroundCheckRequest struct {
	Type          string   `json:"type"`
	ID            string   `json:"id"`
	ExtraKeywords []string `json:"extraKeywords,omitempty"`
	AllowKeywords []string `json:"allowKeywords,omitempty"`
}

type foregroundCheckResponse struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Sensitive bool   `json:"sensitive"`
	App       string `json:"app,omitempty"`
	Category  string `json:"category,omitempty"`
}

func detectForegroundWithRules(extraKeywords, allowKeywords []string) ForegroundGuardResult {
	if detectForegroundAppFunc != nil {
		return detectForegroundAppFunc()
	}
	info := detectForegroundAppInfoFunc()
	return ClassifyForegroundAppWithRules(info.ExeName, info.WindowTitle, info.BundleID, extraKeywords, allowKeywords)
}

func (s *session) handleForegroundCheck(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	if msgType != "foreground-check" {
		return false
	}
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	if len(data) > maxForegroundCheckRequestBytes {
		return true
	}
	var req foregroundCheckRequest
	if json.Unmarshal(data, &req) != nil {
		return true
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || len(id) > maxForegroundCheckIDLen {
		return true
	}

	sendResp := func(res ForegroundGuardResult) {
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		payload, err := json.Marshal(foregroundCheckResponse{
			Type:      "foreground-check-result",
			ID:        id,
			Sensitive: res.Sensitive,
			App:       res.App,
			Category:  res.Category,
		})
		if err == nil {
			_ = channel.SendText(string(payload))
		}
	}

	if s.host == nil || s.host.options.restrictedHost {
		sendResp(ForegroundGuardResult{})
		return true
	}

	extra := NormalizeForegroundKeywords(req.ExtraKeywords)
	allow := NormalizeForegroundKeywords(req.AllowKeywords)

	// Run asynchronously so OS window inspection never stalls Pion's control callback.
	go func() {
		res := detectForegroundWithRules(extra, allow)
		sendResp(res)
	}()
	return true
}
