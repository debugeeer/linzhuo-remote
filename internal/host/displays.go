package host

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
)

type displayBoundsSetter interface {
	SetDisplayBounds(input.DisplayBounds)
}

type displayOps struct {
	list          func() []capture.DisplayInfo
	boundsByID    func(string) (capture.DisplayBounds, bool)
	setMode       func(string, capture.DisplayModeSpec) (capture.DisplayModeSpec, error)
	canSwitchRes  func() bool
}

func defaultDisplayOps() displayOps {
	return displayOps{
		list:         capture.ListDisplays,
		boundsByID:   capture.DisplayBoundsByID,
		setMode:      capture.SetDisplayMode,
		canSwitchRes: capture.SupportsResolutionSwitch,
	}
}

func (s *session) displayAPI() displayOps {
	if s != nil && s.displayOps != nil {
		return *s.displayOps
	}
	return defaultDisplayOps()
}

func (s *session) multiDisplaySupported() bool {
	if s == nil || s.host == nil || s.host.options.restrictedHost {
		return false
	}
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin"
}

func (s *session) resolutionSwitchSupported() bool {
	if !s.multiDisplaySupported() {
		return false
	}
	return s.displayAPI().canSwitchRes()
}

func (s *session) currentDisplayID() string {
	s.qualityMu.Lock()
	id := s.displayID
	s.qualityMu.Unlock()
	if id == "" {
		return "0"
	}
	return id
}

func (s *session) applyInputDisplayBounds(displayID string) {
	if s == nil || s.host == nil || s.host.input == nil {
		return
	}
	setter, ok := s.host.input.(displayBoundsSetter)
	if !ok {
		return
	}
	if displayID == "" || displayID == "0" {
		// When only one display or default primary display is active, reset to
		// default bounds unless multiple displays require virtual-desk targeting.
		if b, found := s.displayAPI().boundsByID("0"); found && (b.VirtualWidth > b.Width || b.VirtualHeight > b.Height || b.DisplayID != 0) {
			setter.SetDisplayBounds(input.DisplayBounds{
				Left: b.Left, Top: b.Top, Width: b.Width, Height: b.Height,
				VirtualLeft: b.VirtualLeft, VirtualTop: b.VirtualTop,
				VirtualWidth: b.VirtualWidth, VirtualHeight: b.VirtualHeight,
				DisplayID: b.DisplayID,
			})
			return
		}
		setter.SetDisplayBounds(input.DisplayBounds{})
		return
	}
	if b, found := s.displayAPI().boundsByID(displayID); found {
		setter.SetDisplayBounds(input.DisplayBounds{
			Left: b.Left, Top: b.Top, Width: b.Width, Height: b.Height,
			VirtualLeft: b.VirtualLeft, VirtualTop: b.VirtualTop,
			VirtualWidth: b.VirtualWidth, VirtualHeight: b.VirtualHeight,
			DisplayID: b.DisplayID,
		})
	}
}

func (s *session) resetInputDisplayBounds() {
	if s == nil || s.host == nil || s.host.input == nil {
		return
	}
	if setter, ok := s.host.input.(displayBoundsSetter); ok {
		setter.SetDisplayBounds(input.DisplayBounds{})
	}
}

type displaysMessage struct {
	Type                string                `json:"type"`
	Active              string                `json:"active"`
	CanSwitchDisplay    bool                  `json:"canSwitchDisplay"`
	CanSwitchResolution bool                  `json:"canSwitchResolution"`
	ResolutionModified  bool                  `json:"resolutionModified"`
	Original            *capture.DisplayModeSpec `json:"original,omitempty"`
	Displays            []capture.DisplayInfo `json:"displays"`
}

type displayResultMessage struct {
	Type    string `json:"type"`
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Display string `json:"display,omitempty"`
	Message string `json:"message,omitempty"`
}

func (s *session) sendDisplays(channel *webrtc.DataChannel) {
	if channel == nil {
		channel = s.controlDC.Load()
	}
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	api := s.displayAPI()
	list := api.list()
	active := s.currentDisplayID()
	found := false
	for _, d := range list {
		if d.ID == active {
			found = true
			break
		}
	}
	if !found && len(list) > 0 {
		active = list[0].ID
	}
	var orig *capture.DisplayModeSpec
	modified := false
	if s.displayGuard != nil {
		modified = s.displayGuard.HasModified(active)
		if entry, ok := s.displayGuard.OriginalMode(active); ok {
			copyMode := entry.Original
			orig = &copyMode
		}
	}
	msg := displaysMessage{
		Type:                "displays",
		Active:              active,
		CanSwitchDisplay:    s.multiDisplaySupported() && len(list) > 1,
		CanSwitchResolution: s.resolutionSwitchSupported(),
		ResolutionModified:  modified,
		Original:            orig,
		Displays:            list,
	}
	payload, err := json.Marshal(msg)
	if err == nil {
		_ = channel.SendText(string(payload))
	}
}

func sendDisplayResult(channel *webrtc.DataChannel, action, display string, ok bool, message string) {
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, err := json.Marshal(displayResultMessage{
		Type:    "display-result",
		Action:  action,
		OK:      ok,
		Display: display,
		Message: message,
	})
	if err == nil {
		_ = channel.SendText(string(payload))
	}
}

func (s *session) handleDisplays(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	switch msgType {
	case "display-list":
		if len(data) <= 256 {
			s.sendDisplays(channel)
		}
		return true

	case "display-set":
		if len(data) > 512 {
			return true
		}
		if s.restrictedInput {
			sendDisplayResult(channel, "display-set", "", false, "当前会话为仅显示模式，不能切换显示器")
			return true
		}
		if s.extendedActive.Load() {
			sendDisplayResult(channel, "display-set", s.currentDisplayID(), false, "无线扩展副屏已锁定到虚拟副屏")
			return true
		}
		if !s.multiDisplaySupported() {
			sendDisplayResult(channel, "display-set", "", false, "当前被控端不支持多显示器切换")
			return true
		}
		if s.curtain.Load() != nil {
			sendDisplayResult(channel, "display-set", "", false, "保密屏启用期间不能切换显示器")
			return true
		}
		var req struct {
			Display string `json:"display"`
		}
		if json.Unmarshal(data, &req) != nil {
			sendDisplayResult(channel, "display-set", "", false, "切换显示器请求格式无效")
			return true
		}
		targetID := strings.TrimSpace(req.Display)
		list := s.displayAPI().list()
		var target *capture.DisplayInfo
		for i := range list {
			if list[i].ID == targetID {
				target = &list[i]
				break
			}
		}
		if target == nil {
			sendDisplayResult(channel, "display-set", targetID, false, "未找到目标显示器，已刷新显示器列表")
			s.sendDisplays(channel)
			return true
		}

		s.qualityMu.Lock()
		changed := s.displayID != target.ID
		s.displayID = target.ID
		s.displayReq = target.ID
		cancel := s.captureCancel
		s.qualityMu.Unlock()

		s.applyInputDisplayBounds(target.ID)
		if changed && cancel != nil {
			cancel()
		}
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[display] 切换采集目标至 %s (%s, %d×%d)", target.ID, target.Name, target.Width, target.Height)
		}
		sendDisplayResult(channel, "display-set", target.ID, true, fmt.Sprintf("已切换到 %s（%d×%d）", target.Name, target.Width, target.Height))
		s.sendDisplays(channel)
		return true

	case "resolution-set":
		if len(data) > 512 {
			return true
		}
		if s.restrictedInput {
			sendDisplayResult(channel, "resolution-set", "", false, "当前会话为仅显示模式，不能修改分辨率")
			return true
		}
		if !s.resolutionSwitchSupported() {
			sendDisplayResult(channel, "resolution-set", "", false, "当前被控端不支持远程切换物理分辨率")
			return true
		}
		if s.curtain.Load() != nil {
			sendDisplayResult(channel, "resolution-set", "", false, "保密屏启用期间不能修改显示器分辨率")
			return true
		}
		var req struct {
			Display string `json:"display"`
			Width   int    `json:"width"`
			Height  int    `json:"height"`
			Hz      int    `json:"hz"`
		}
		if json.Unmarshal(data, &req) != nil || req.Width < 800 || req.Height < 600 || req.Width%2 != 0 || req.Height%2 != 0 {
			sendDisplayResult(channel, "resolution-set", req.Display, false, "请求的分辨率参数无效")
			return true
		}
		targetID := strings.TrimSpace(req.Display)
		if targetID == "" {
			targetID = s.currentDisplayID()
		}
		api := s.displayAPI()
		list := api.list()
		var target *capture.DisplayInfo
		for i := range list {
			if list[i].ID == targetID {
				target = &list[i]
				break
			}
		}
		if target == nil {
			sendDisplayResult(channel, "resolution-set", targetID, false, "未找到目标显示器")
			s.sendDisplays(channel)
			return true
		}
		if s.displayGuard == nil {
			s.displayGuard = capture.NewDisplayModeGuard("")
		}
		want := capture.DisplayModeSpec{Width: req.Width, Height: req.Height, Hz: req.Hz}
		origCandidate := capture.DisplayModeSpec{Width: target.Width, Height: target.Height, Hz: target.Hz}
		alreadyRecorded := s.displayGuard.HasModified(target.ID)
		if !alreadyRecorded {
			_ = s.displayGuard.RecordOriginal(target.ID, target.DeviceName, origCandidate)
		}
		prev, err := api.setMode(target.ID, want)
		if err != nil {
			if !alreadyRecorded {
				s.displayGuard.ClearEntry(target.ID)
			}
			sendDisplayResult(channel, "resolution-set", target.ID, false, err.Error())
			s.sendDisplays(channel)
			return true
		}
		if !alreadyRecorded && prev.Width > 0 && prev.Height > 0 && prev != origCandidate {
			s.displayGuard.ClearEntry(target.ID)
			_ = s.displayGuard.RecordOriginal(target.ID, target.DeviceName, prev)
		}
		s.applyInputDisplayBounds(s.currentDisplayID())
		s.qualityMu.Lock()
		s.displayReq = s.displayID
		if s.displayReq == "" {
			s.displayReq = "0"
		}
		cancel := s.captureCancel
		s.qualityMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[display] 已临时切换显示器 %s 分辨率至 %d×%d（断开后自动恢复原分辨率）", target.ID, want.Width, want.Height)
		}
		sendDisplayResult(channel, "resolution-set", target.ID, true, fmt.Sprintf("已切换至 %d×%d（断开后自动恢复原分辨率）", want.Width, want.Height))
		s.sendDisplays(channel)
		return true

	case "resolution-reset":
		if len(data) > 512 {
			return true
		}
		if s.restrictedInput {
			sendDisplayResult(channel, "resolution-reset", "", false, "当前会话为仅显示模式，不能修改分辨率")
			return true
		}
		var req struct {
			Display string `json:"display"`
		}
		_ = json.Unmarshal(data, &req)
		targetID := strings.TrimSpace(req.Display)
		if targetID == "" {
			targetID = s.currentDisplayID()
		}
		if s.displayGuard == nil {
			sendDisplayResult(channel, "resolution-reset", targetID, true, "当前已是原始分辨率")
			s.sendDisplays(channel)
			return true
		}
		entry, ok := s.displayGuard.OriginalMode(targetID)
		if !ok {
			sendDisplayResult(channel, "resolution-reset", targetID, true, "当前已是原始分辨率")
			s.sendDisplays(channel)
			return true
		}
		if _, err := s.displayAPI().setMode(entry.ID, entry.Original); err != nil {
			sendDisplayResult(channel, "resolution-reset", targetID, false, err.Error())
			s.sendDisplays(channel)
			return true
		}
		s.displayGuard.ClearEntry(entry.ID)
		s.applyInputDisplayBounds(s.currentDisplayID())
		s.qualityMu.Lock()
		s.displayReq = s.displayID
		if s.displayReq == "" {
			s.displayReq = "0"
		}
		cancel := s.captureCancel
		s.qualityMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[display] 已手动恢复显示器 %s 原始分辨率 %d×%d", entry.ID, entry.Original.Width, entry.Original.Height)
		}
		sendDisplayResult(channel, "resolution-reset", targetID, true, fmt.Sprintf("已恢复原分辨率 %d×%d", entry.Original.Width, entry.Original.Height))
		s.sendDisplays(channel)
		return true

	default:
		return false
	}
}

func (s *session) restoreDisplays() {
	s.resetInputDisplayBounds()
	if s.displayGuard == nil || !s.displayGuard.HasModified("") {
		return
	}
	api := s.displayAPI()
	err := s.displayGuard.RestoreAll(func(entry capture.DisplayRestoreEntry) error {
		_, err := api.setMode(entry.ID, entry.Original)
		if err == nil && s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[display] 会话结束，已自动恢复显示器 %s 原分辨率 %d×%d@%dHz",
				entry.ID, entry.Original.Width, entry.Original.Height, entry.Original.Hz)
		}
		return err
	})
	if err != nil && s.host != nil && s.host.logger != nil {
		s.host.logger.Printf("[display] 断开恢复原分辨率失败: %v", err)
	}
}
