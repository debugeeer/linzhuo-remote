package host

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
)

const (
	systemActionMaxBytes    = 512
	defaultPowerActionDelay = 600 * time.Millisecond
)

type systemActionRequest struct {
	Type   string `json:"type"`
	Action string `json:"action"`
}

type systemActionResult struct {
	Type    string `json:"type"`
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type powerOps struct {
	lock     func(serviceMode bool) error
	reboot   func() error
	shutdown func() error
	delay    time.Duration
}

// Package-level hooks allow unit tests to verify platform dispatch without
// invoking real OS lock, reboot, or shutdown primitives.
var (
	defaultLockFunc     = platformLockWorkstation
	defaultRebootFunc   = platformReboot
	defaultShutdownFunc = platformShutdown
)

type inputAvailabilityChecker interface {
	Available() bool
}

func (s *session) inputAvailable() bool {
	if s == nil || s.host == nil || s.host.input == nil {
		return false
	}
	if checker, ok := s.host.input.(inputAvailabilityChecker); ok {
		return checker.Available()
	}
	return true
}

func (s *session) systemActionsSupported() bool {
	if s == nil || s.host == nil || s.host.options.restrictedHost || !s.inputAvailable() {
		return false
	}
	return systemActionsPlatformSupported()
}

func (s *session) sasSupported() bool {
	if s == nil || s.host == nil || s.host.options.restrictedHost || !s.inputAvailable() {
		return false
	}
	return runtime.GOOS == "windows" && capture.IsRunningAsSystem()
}

func (s *session) powerAPI() powerOps {
	ops := powerOps{
		lock:     defaultLockFunc,
		reboot:   defaultRebootFunc,
		shutdown: defaultShutdownFunc,
		delay:    defaultPowerActionDelay,
	}
	if s != nil && s.powerOps != nil {
		if s.powerOps.lock != nil {
			ops.lock = s.powerOps.lock
		}
		if s.powerOps.reboot != nil {
			ops.reboot = s.powerOps.reboot
		}
		if s.powerOps.shutdown != nil {
			ops.shutdown = s.powerOps.shutdown
		}
		if s.powerOps.delay > 0 {
			ops.delay = s.powerOps.delay
		}
	}
	return ops
}

func sendSystemActionResult(channel *webrtc.DataChannel, action string, ok bool, message string) {
	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, err := json.Marshal(systemActionResult{
		Type:    "system-action-result",
		Action:  action,
		OK:      ok,
		Message: message,
	})
	if err == nil {
		_ = channel.SendText(string(payload))
	}
}

func (s *session) handleSystemAction(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	if msgType != "system-action" {
		return false
	}
	if len(data) > systemActionMaxBytes {
		sendSystemActionResult(channel, "", false, "系统操作请求无效")
		return true
	}
	var req systemActionRequest
	if err := json.Unmarshal(data, &req); err != nil {
		sendSystemActionResult(channel, "", false, "系统操作请求格式无效")
		return true
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	result, asyncRun := s.executeSystemAction(action)
	sendSystemActionResult(channel, result.Action, result.OK, result.Message)
	if asyncRun != nil {
		go asyncRun(channel)
	}
	return true
}

func (s *session) executeSystemAction(action string) (systemActionResult, func(*webrtc.DataChannel)) {
	result := systemActionResult{
		Type:   "system-action-result",
		Action: action,
	}
	if s == nil {
		result.Message = "连接已结束，请重新连接后再试"
		return result, nil
	}
	if s.curtain.Load() != nil {
		result.Message = "使用保密屏时不能执行系统电源操作，请先结束保密屏"
		return result, nil
	}
	if s.host == nil || s.host.options.restrictedHost {
		result.Message = "当前被控端未开启远程系统与电源操作"
		return result, nil
	}
	if !s.inputAvailable() {
		result.Message = "当前连接为仅观看模式，无法执行系统电源操作"
		return result, nil
	}
	if s.powerOps == nil && !systemActionsPlatformSupported() {
		result.Message = "当前系统不支持远程系统与电源操作"
		return result, nil
	}

	s.eventMu.Lock()
	if s.recoveryTimer != nil {
		s.eventMu.Unlock()
		result.Message = "连接中断，正在等待恢复"
		return result, nil
	}
	if s.ctx == nil || s.ctx.Err() != nil {
		s.eventMu.Unlock()
		result.Message = "连接已结束，请重新连接后再试"
		return result, nil
	}
	s.eventMu.Unlock()

	ops := s.powerAPI()
	switch action {
	case "lock":
		s.host.input.ReleaseAll()
		if s.host.logger != nil {
			s.host.logger.Printf("[power] 收到远程锁屏请求 (%s)", s.source)
		}
		serviceMode := s.host.options.serviceMode || capture.IsRunningAsSystem()
		if err := ops.lock(serviceMode); err != nil {
			if s.host.logger != nil {
				s.host.logger.Printf("[power] 远程锁屏失败: %v", err)
			}
			result.Message = fmt.Sprintf("锁屏失败：%v", err)
			return result, nil
		}
		result.OK = true
		result.Message = "已锁定远程电脑屏幕"
		return result, nil

	case "reboot":
		if !s.powerActionPending.CompareAndSwap(false, true) {
			result.Message = "正在执行电源操作，请勿重复提交"
			return result, nil
		}
		s.host.input.ReleaseAll()
		if s.host.logger != nil {
			s.host.logger.Printf("[power] 收到远程重启请求 (%s)，将在 %v 后执行重启", s.source, ops.delay)
		}
		result.OK = true
		result.Message = "已收到重启指令，电脑即将重启…"
		return result, func(ch *webrtc.DataChannel) {
			if ops.delay > 0 {
				timer := time.NewTimer(ops.delay)
				defer timer.Stop()
				<-timer.C
			}
			if err := ops.reboot(); err != nil {
				s.powerActionPending.Store(false)
				if s.host != nil && s.host.logger != nil {
					s.host.logger.Printf("[power] 执行远程重启失败: %v", err)
				}
				sendSystemActionResult(ch, "reboot", false, fmt.Sprintf("重启失败：%v", err))
			}
		}

	case "shutdown":
		if !s.powerActionPending.CompareAndSwap(false, true) {
			result.Message = "正在执行电源操作，请勿重复提交"
			return result, nil
		}
		s.host.input.ReleaseAll()
		if s.host.logger != nil {
			s.host.logger.Printf("[power] 收到远程关机请求 (%s)，将在 %v 后执行关机", s.source, ops.delay)
		}
		result.OK = true
		result.Message = "已收到关机指令，电脑即将关机…"
		return result, func(ch *webrtc.DataChannel) {
			if ops.delay > 0 {
				timer := time.NewTimer(ops.delay)
				defer timer.Stop()
				<-timer.C
			}
			if err := ops.shutdown(); err != nil {
				s.powerActionPending.Store(false)
				if s.host != nil && s.host.logger != nil {
					s.host.logger.Printf("[power] 执行远程关机失败: %v", err)
				}
				sendSystemActionResult(ch, "shutdown", false, fmt.Sprintf("关机失败：%v", err))
			}
		}

	case "":
		result.Message = "未指定系统操作"
		return result, nil

	default:
		result.Message = fmt.Sprintf("不支持的系统操作：%s", action)
		return result, nil
	}
}
