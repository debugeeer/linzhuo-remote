package host

import (
	"context"
	"net/http"
	"strings"
	"time"

	"lanremote/internal/signaling"
	"lanremote/internal/terminal"
)

const maxConcurrentTerminals = 8

const errRemoteTerminalDisabled = "被控端未开启「允许远程终端」，请先在对方设置 → 被控中开启"

func (h *host) handleTerminal(w http.ResponseWriter, r *http.Request) {
	if h.options.restrictedHost {
		signaling.Error(w, http.StatusForbidden, "当前设备模式不支持远程终端")
		return
	}
	source, ok := h.trustedToolRequest(w, r)
	if !ok {
		return
	}
	if !h.options.toolsPolicy.allowTerminal() {
		signaling.Error(w, http.StatusForbidden, errRemoteTerminalDisabled)
		return
	}
	if !headerHasToken(r.Header.Get("Connection"), "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), terminal.UpgradeHeaderValue) {
		w.Header().Set("Upgrade", terminal.UpgradeHeaderValue)
		signaling.Error(w, http.StatusUpgradeRequired, "需要升级到远程终端协议")
		return
	}

	h.mu.Lock()
	if h.activeTerminals >= maxConcurrentTerminals {
		h.mu.Unlock()
		signaling.Error(w, http.StatusTooManyRequests, "被控端远程终端会话数已达上限，请先关闭其他终端")
		return
	}
	h.activeTerminals++
	h.mu.Unlock()

	released := false
	releaseSlot := func() {
		if released {
			return
		}
		released = true
		h.mu.Lock()
		if h.activeTerminals > 0 {
			h.activeTerminals--
		}
		h.mu.Unlock()
	}
	defer releaseSlot()

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		signaling.Error(w, http.StatusInternalServerError, "当前连接不支持远程终端升级")
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "远程终端协议升级失败")
		return
	}

	// Clear HTTP server deadlines before entering the long-lived NDJSON PTY stream.
	_ = conn.SetDeadline(time.Time{})
	enableTCPNoDelay(conn)

	_, _ = rw.WriteString(
		"HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: " + terminal.UpgradeHeaderValue + "\r\n" +
			"Connection: Upgrade\r\n" +
			"Content-Type: " + terminal.ContentTypeNDJSON + "\r\n\r\n",
	)
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	if h.logger != nil {
		h.logger.Printf("[terminal] 已接受来自 %s 的远程终端连接", source)
	}
	termCtx, termCancel := context.WithCancel(h.ctx)
	h.mu.Lock()
	h.terminalSeq++
	termID := h.terminalSeq
	if h.terminalCancels == nil {
		h.terminalCancels = make(map[uint64]func())
	}
	h.terminalCancels[termID] = func() {
		termCancel()
		_ = conn.Close()
	}
	h.mu.Unlock()
	defer func() {
		termCancel()
		h.mu.Lock()
		delete(h.terminalCancels, termID)
		h.mu.Unlock()
		h.recordSecurityAudit(SecurityAuditEntry{
			Kind:    "terminal",
			Peer:    source.String(),
			Action:  "terminal_end",
			Outcome: "ok",
		})
	}()
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "terminal",
		Peer:    source.String(),
		Action:  "terminal_start",
		Outcome: "ok",
	})
	if err := terminal.ServeStream(termCtx, conn, rw, terminal.ServeOptions{
		StartPTY: h.options.terminalStart,
		Logger:   h.logger,
	}); err != nil && h.logger != nil {
		h.logger.Printf("[terminal] 来自 %s 的远程终端会话结束: %v", source, err)
	}
}
