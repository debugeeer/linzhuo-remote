package host

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
)

const (
	maxMCPWindowReqBytes  = 8 << 10
	maxMCPWindowIDLen     = 128
	maxMCPWindowTitleLen  = 120
	maxMCPListedWindows   = 60
)

// MCPWindowInfo describes one sanitized top-level desktop window.
// Sensitive windows ALWAYS have their title replaced with "[protected]" and
// cannot be focused by AI agents.
type MCPWindowInfo struct {
	ID        string `json:"id"`
	App       string `json:"app"`
	Title     string `json:"title"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Active    bool   `json:"active"`
	Minimized bool   `json:"minimized"`
	Sensitive bool   `json:"sensitive"`
	Category  string `json:"category,omitempty"`
}

// rawDesktopWindow stays strictly local to the host and is sanitized before
// ever leaving internal/host.
type rawDesktopWindow struct {
	ID        string
	ExeName   string
	BundleID  string
	Title     string
	X         int
	Y         int
	Width     int
	Height    int
	Active    bool
	Minimized bool
}

// Test hooks for cross-platform deterministic unit tests.
var (
	enumerateDesktopWindowsFunc = enumerateDesktopWindows
	focusDesktopWindowFunc      = focusDesktopWindow
)

type mcpListWindowsRequest struct {
	Type          string   `json:"type"`
	ID            string   `json:"id"`
	ExtraKeywords []string `json:"extraKeywords,omitempty"`
	AllowKeywords []string `json:"allowKeywords,omitempty"`
}

type mcpListWindowsResponse struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	OK      bool            `json:"ok"`
	Windows []MCPWindowInfo `json:"windows,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type mcpFocusWindowRequest struct {
	Type          string   `json:"type"`
	ID            string   `json:"id"`
	WindowID      string   `json:"windowId,omitempty"`
	App           string   `json:"app,omitempty"`
	TitleContains string   `json:"titleContains,omitempty"`
	ExtraKeywords []string `json:"extraKeywords,omitempty"`
	AllowKeywords []string `json:"allowKeywords,omitempty"`
}

type mcpFocusWindowResponse struct {
	Type      string         `json:"type"`
	ID        string         `json:"id"`
	OK        bool           `json:"ok"`
	Sensitive bool           `json:"sensitive,omitempty"`
	Window    *MCPWindowInfo `json:"window,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// SanitizeMCPWindows classifies each raw window using ForegroundGuard rules,
// strips titles of sensitive windows, truncates overly long titles, and bounds
// the output count.
func SanitizeMCPWindows(raw []rawDesktopWindow, extraKeywords, allowKeywords []string) []MCPWindowInfo {
	if len(raw) == 0 {
		return []MCPWindowInfo{}
	}
	out := make([]MCPWindowInfo, 0, min(len(raw), maxMCPListedWindows))
	for _, w := range raw {
		if len(out) >= maxMCPListedWindows {
			break
		}
		fg := ClassifyForegroundAppWithRules(w.ExeName, w.Title, w.BundleID, extraKeywords, allowKeywords)
		app := strings.TrimSpace(extractNormalizedExeName(w.ExeName))
		if app == "" {
			app = strings.TrimSpace(w.BundleID)
		}
		title := sanitizeWindowTitle(w.Title)
		if fg.Sensitive {
			if fg.App != "" {
				app = fg.App
			}
			title = "[protected]"
		}
		if app == "" && title == "" {
			continue
		}
		out = append(out, MCPWindowInfo{
			ID:        strings.TrimSpace(w.ID),
			App:       app,
			Title:     title,
			X:         w.X,
			Y:         w.Y,
			Width:     w.Width,
			Height:    w.Height,
			Active:    w.Active,
			Minimized: w.Minimized,
			Sensitive: fg.Sensitive,
			Category:  fg.Category,
		})
	}
	return out
}

func sanitizeWindowTitle(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " "))
	if s == "" {
		return ""
	}
	// Strip obvious secret query/token patterns if a browser tab title somehow includes one.
	lower := strings.ToLower(s)
	if strings.Contains(lower, "lanremote://") || strings.Contains(lower, "linzhuo-hub://") || strings.Contains(lower, "bearer ") {
		return "[redacted]"
	}
	if utf8.RuneCountInString(s) > maxMCPWindowTitleLen {
		runes := []rune(s)
		s = string(runes[:maxMCPWindowTitleLen]) + "…"
	}
	return s
}

func matchTargetWindow(windows []MCPWindowInfo, windowID, appQuery, titleContains string) (*MCPWindowInfo, error) {
	idQ := strings.TrimSpace(windowID)
	appQ := strings.ToLower(strings.TrimSpace(appQuery))
	titleQ := strings.ToLower(strings.TrimSpace(titleContains))
	if idQ == "" && appQ == "" && titleQ == "" {
		return nil, errors.New("请提供 window_id、app 或 title_contains 之一以定位目标窗口")
	}

	if idQ != "" {
		for i := range windows {
			if strings.EqualFold(windows[i].ID, idQ) {
				return &windows[i], nil
			}
		}
		return nil, errors.New("未找到指定 ID 的窗口，请先调用 list_windows 刷新")
	}

	var matched *MCPWindowInfo
	for i := range windows {
		w := &windows[i]
		if appQ != "" {
			appLow := strings.ToLower(w.App)
			stemLow := strings.TrimSuffix(appLow, ".exe")
			if appLow != appQ && stemLow != appQ && !strings.Contains(appLow, appQ) {
				continue
			}
		}
		if titleQ != "" {
			if w.Sensitive || !strings.Contains(strings.ToLower(w.Title), titleQ) {
				continue
			}
		}
		if matched == nil || w.Active {
			matched = w
			if w.Active {
				break
			}
		}
	}
	if matched == nil {
		return nil, errors.New("未找到匹配的可见窗口")
	}
	return matched, nil
}

func (s *session) handleMCPWindows(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	switch msgType {
	case "mcp-list-windows":
		return s.handleMCPListWindows(channel, data)
	case "mcp-focus-window":
		return s.handleMCPFocusWindow(channel, data)
	default:
		return false
	}
}

func (s *session) handleMCPListWindows(channel *webrtc.DataChannel, data []byte) bool {
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	sendResp := func(resp mcpListWindowsResponse) {
		resp.Type = "mcp-list-windows-result"
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		if raw, err := json.Marshal(resp); err == nil {
			_ = channel.SendText(string(raw))
		}
	}
	if len(data) > maxMCPWindowReqBytes {
		sendResp(mcpListWindowsResponse{OK: false, Error: "窗口查询请求过大"})
		return true
	}
	var req mcpListWindowsRequest
	if json.Unmarshal(data, &req) != nil {
		sendResp(mcpListWindowsResponse{OK: false, Error: "窗口查询参数无效"})
		return true
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || len(id) > maxMCPWindowIDLen {
		sendResp(mcpListWindowsResponse{OK: false, Error: "窗口查询请求 ID 无效"})
		return true
	}
	if s.host == nil || s.host.options.restrictedHost {
		sendResp(mcpListWindowsResponse{ID: id, OK: false, Error: "当前模式不允许枚举窗口"})
		return true
	}
	if s.curtainPending() {
		sendResp(mcpListWindowsResponse{ID: id, OK: false, Error: "请先完成桌面连接后再查询窗口"})
		return true
	}
	extra := NormalizeForegroundKeywords(req.ExtraKeywords)
	allow := NormalizeForegroundKeywords(req.AllowKeywords)

	go func() {
		raw, err := enumerateDesktopWindowsFunc()
		if err != nil {
			sendResp(mcpListWindowsResponse{ID: id, OK: false, Error: err.Error()})
			return
		}
		sendResp(mcpListWindowsResponse{
			ID:      id,
			OK:      true,
			Windows: SanitizeMCPWindows(raw, extra, allow),
		})
	}()
	return true
}

func (s *session) handleMCPFocusWindow(channel *webrtc.DataChannel, data []byte) bool {
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	sendResp := func(resp mcpFocusWindowResponse) {
		resp.Type = "mcp-focus-window-result"
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		if raw, err := json.Marshal(resp); err == nil {
			_ = channel.SendText(string(raw))
		}
	}
	if len(data) > maxMCPWindowReqBytes {
		sendResp(mcpFocusWindowResponse{OK: false, Error: "切换窗口请求过大"})
		return true
	}
	var req mcpFocusWindowRequest
	if json.Unmarshal(data, &req) != nil {
		sendResp(mcpFocusWindowResponse{OK: false, Error: "切换窗口参数无效"})
		return true
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || len(id) > maxMCPWindowIDLen {
		sendResp(mcpFocusWindowResponse{OK: false, Error: "切换窗口请求 ID 无效"})
		return true
	}
	if s.host == nil || s.host.options.restrictedHost || s.host.input == nil {
		sendResp(mcpFocusWindowResponse{ID: id, OK: false, Error: "被控端当前仅允许观看，无法切换窗口"})
		return true
	}
	if s.curtainPending() {
		sendResp(mcpFocusWindowResponse{ID: id, OK: false, Error: "请先完成桌面连接后再切换窗口"})
		return true
	}
	extra := NormalizeForegroundKeywords(req.ExtraKeywords)
	allow := NormalizeForegroundKeywords(req.AllowKeywords)

	go func() {
		raw, err := enumerateDesktopWindowsFunc()
		if err != nil {
			sendResp(mcpFocusWindowResponse{ID: id, OK: false, Error: err.Error()})
			return
		}
		sanitized := SanitizeMCPWindows(raw, extra, allow)
		target, err := matchTargetWindow(sanitized, req.WindowID, req.App, req.TitleContains)
		if err != nil {
			sendResp(mcpFocusWindowResponse{ID: id, OK: false, Error: err.Error()})
			return
		}
		if target.Sensitive {
			sendResp(mcpFocusWindowResponse{
				ID:        id,
				OK:        false,
				Sensitive: true,
				Window:    target,
				Error:     "目标窗口属于受保护敏感应用（" + target.App + "），已阻止 AI 聚焦",
			})
			return
		}
		if err := focusDesktopWindowFunc(target.ID); err != nil {
			sendResp(mcpFocusWindowResponse{ID: id, OK: false, Error: err.Error()})
			return
		}
		focused := *target
		focused.Active = true
		focused.Minimized = false
		sendResp(mcpFocusWindowResponse{ID: id, OK: true, Window: &focused})
	}()
	return true
}
