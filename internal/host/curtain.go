package host

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
)

func validCurtainTarget(id string) bool {
	return id == "" || id == "owner" || validDeviceFingerprint(id)
}

// Only pass fixed, user-facing reasons to the remote controller. Backend
// errors may contain local paths, display IDs or private account details.
type curtainUnavailable string

func (e curtainUnavailable) Error() string { return string(e) }

func (h *host) curtainIdentityAllowed() bool {
	// A restricted host cannot use the ordinary service or file endpoints.
	// Only a Linux desktop with a locally managed policy can also offer
	// isolated sharing. Actual display isolation is checked at activation.
	return !h.options.restrictedHost || (runtime.GOOS == "linux" && h.options.confirmRequests &&
		!h.options.serviceMode && !h.options.requireInvite && h.options.policy != nil)
}

func (s *session) curtainAllowed() bool {
	id := s.curtainPrincipal
	if id == "" || !validCurtainTarget(id) || !s.host.curtainIdentityAllowed() {
		return false
	}
	policy := s.host.options.policy.read()
	return !policy.Invalid && policy.CurtainFor == id &&
		(id == "owner" || (policy.Mode != "strict" && s.host.options.remembered.contains(id)))
}

// A cover is never reused, even when the same device reconnects.
type curtainSession struct {
	done     chan struct{}
	confirm  chan struct{}
	awaiting atomic.Bool
	active   atomic.Bool
}

type curtainPlatform struct {
	valid func() bool
	lock  func() error
	run   func(context.Context, string, func(int), func(string)) error
}

func (s *session) curtainPending() bool {
	c := s.curtain.Load()
	return c != nil && !c.active.Load()
}

func (s *session) observeSurface(composited bool) {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	s.composited.Store(composited)
	if s.curtain.Load() != nil {
		// A different encoder attempt can have different display affinity
		// semantics. Never continue under a stale confirmation.
		s.cancel()
	}
}

func (s *session) sendCurtain(state, msg string, monitors int) {
	ch := s.controlDC.Load()
	if ch == nil || ch.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, _ := json.Marshal(struct {
		Type     string `json:"type"`
		State    string `json:"state"`
		Message  string `json:"message"`
		Monitors int    `json:"monitors,omitempty"`
	}{"curtain-state", state, msg, monitors})
	_ = ch.SendText(string(payload))
}

func (s *session) handleCurtain(channel *webrtc.DataChannel, command string, size int) bool {
	if !strings.HasPrefix(command, "curtain-") {
		return false
	}
	if channel == nil || channel != s.controlDC.Load() || size > 128 || s.ctx.Err() != nil {
		return true
	}
	cover := s.curtain.Load()
	switch command {
	case "curtain-start":
		if cover != nil {
			return true
		}
		if !curtainSupported() || !s.curtainAllowed() {
			s.sendCurtain("off", "本次连接没有机主的保密屏授权。", 0)
			return true
		}
		guard, err := prepareCurtain(s.host.options.serviceMode, s.host.input)
		if err != nil || !guard.valid() {
			reason := "需要机主登录并解锁对应的本机桌面，且当前屏幕和采集方式支持保密屏。"
			if safe, ok := err.(curtainUnavailable); ok {
				reason = safe.Error()
			}
			s.sendCurtain("off", reason, 0)
			return true
		}
		s.eventMu.Lock()
		if s.ctx.Err() != nil || s.recoveryTimer != nil || s.pc == nil ||
			s.pc.ConnectionState() != webrtc.PeerConnectionStateConnected ||
			!s.composited.Load() || !s.curtainAllowed() {
			s.eventMu.Unlock()
			s.sendCurtain("off", "当前连接或采集方式无法安全开启遮挡，请检查连接和画面。", 0)
			return true
		}
		cover = &curtainSession{done: make(chan struct{}), confirm: make(chan struct{}, 1)}
		if !s.curtain.CompareAndSwap(nil, cover) {
			s.eventMu.Unlock()
			return true
		}
		s.pendingMove = nil
		s.host.input.ReleaseAll()
		s.eventMu.Unlock()
		go s.guardCurtain(cover, guard, s.sendCurtain)
	case "curtain-confirm":
		if cover != nil && cover.awaiting.CompareAndSwap(true, false) {
			cover.confirm <- struct{}{}
		}
	case "curtain-end":
		if cover != nil {
			s.cancel()
		}
	}
	return true
}

func (s *session) guardCurtain(c *curtainSession, platform curtainPlatform, send func(string, string, int)) {
	defer close(c.done)
	// Keep the window alive independently through the final system lock
	// request, even if capture, the controller or the network disappears.
	ctx, hide := context.WithCancel(context.Background())
	defer hide()
	ready := make(chan int, 1)
	stopped := make(chan struct{})
	send("starting", "正在核对显示环境和现场退出方式。", 0)
	if runtime.GOOS == "linux" {
		// The normal sound server may also mix audio from the physical
		// desktop. It cannot be treated as part of an isolated display.
		s.stopAudio()
	}
	go func() {
		defer close(stopped)
		if err := platform.run(ctx, s.source.String(), func(n int) {
			ready <- n
		}, func(reason string) {
			s.cancel()
			if s.host.logger != nil {
				s.host.logger.Printf("[curtain] %s", reason)
			}
		}); err != nil && s.host.logger != nil {
			s.host.logger.Printf("[curtain] 无法建立现场遮挡：%v", err)
		}
	}()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	n := 0
loop:
	for {
		select {
		case <-s.ctx.Done():
			break loop
		case <-stopped:
			break loop
		case <-timer.C:
			break loop
		case <-ticker.C:
			if !platform.valid() || !s.curtainAllowed() || !s.composited.Load() {
				break loop
			}
		case count := <-ready:
			if count < 1 || n != 0 || s.ctx.Err() != nil || !platform.valid() {
				break loop
			}
			n = count
			c.awaiting.Store(true)
			timer.Reset(20 * time.Second)
			send("verify", "请在 20 秒内确认仍能看到正常远程画面。", n)
		case <-c.confirm:
			if n == 0 || c.active.Load() || s.ctx.Err() != nil || !platform.valid() || !s.curtainAllowed() {
				break loop
			}
			timer.Stop()
			c.active.Store(true)
			if s.host.logger != nil {
				s.host.logger.Printf("[curtain] 现场遮挡已获主控确认，显示器 %d", n)
			}
			if runtime.GOOS == "linux" {
				send("active", "已确认实体桌面锁定和虚拟桌面隔离，系统声音已停用。", n)
			} else {
				send("active", "已确认现场遮挡。系统未隔离键鼠，现场操作会中断会话。", n)
			}
		}
	}
	s.cancel()
	c.active.Store(false)
	c.awaiting.Store(false)
	// A failed start still closes the remote connection. The owner consent
	// includes requesting a lock even when the view cannot be confirmed.
	send("ending", "保密会话结束，正在断开并请求系统锁定。", n)
	err := platform.lock()
	hide()
	if s.host.logger != nil {
		if err != nil {
			s.host.logger.Printf("[curtain] 未确认系统锁屏：%v", err)
		} else {
			s.host.logger.Print("[curtain] 会话结束，系统已确认锁定")
		}
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		if s.host.logger != nil {
			s.host.logger.Print("[curtain] 等待现场遮挡退出超时")
		}
	}
}
