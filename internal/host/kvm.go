package host

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"lanremote/internal/kvm"
	"lanremote/internal/signaling"
)

func (h *host) handleKVM(w http.ResponseWriter, r *http.Request) {
	if h.options.restrictedHost {
		signaling.Error(w, http.StatusForbidden, "当前设备模式不支持无界漫游接收")
		return
	}
	source, ok := h.trustedToolRequest(w, r)
	if !ok {
		return
	}
	if h.input == nil {
		signaling.Error(w, http.StatusServiceUnavailable, "被控端输入设备不可用")
		return
	}
	if !headerHasToken(r.Header.Get("Connection"), "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), kvm.UpgradeHeaderValue) {
		w.Header().Set("Upgrade", kvm.UpgradeHeaderValue)
		signaling.Error(w, http.StatusUpgradeRequired, "需要升级到无界漫游协议")
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		signaling.Error(w, http.StatusInternalServerError, "当前连接不支持无界漫游升级")
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无界漫游协议升级失败")
		return
	}

	// Clear HTTP server read/write deadlines before entering the long-lived NDJSON stream.
	_ = conn.SetDeadline(time.Time{})
	enableTCPNoDelay(conn)

	_, _ = rw.WriteString(
		"HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: " + kvm.UpgradeHeaderValue + "\r\n" +
			"Connection: Upgrade\r\n" +
			"Content-Type: " + kvm.ContentTypeNDJSON + "\r\n\r\n",
	)
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	streamCtx, cancel := context.WithCancel(h.ctx)
	h.mu.Lock()
	h.kvmSeq++
	mySeq := h.kvmSeq
	if h.kvmCancel != nil {
		h.kvmCancel()
	}
	h.kvmCancel = cancel
	h.kvmConn = conn
	h.mu.Unlock()

	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "kvm",
		Peer:    source.String(),
		Action:  "kvm_start",
		Outcome: "ok",
	})

	defer func() {
		cancel()
		h.mu.Lock()
		if h.kvmSeq == mySeq {
			h.kvmCancel = nil
			h.kvmConn = nil
		}
		h.mu.Unlock()
		h.recordSecurityAudit(SecurityAuditEntry{
			Kind:    "kvm",
			Peer:    source.String(),
			Action:  "kvm_end",
			Outcome: "ok",
		})
	}()

	if h.logger != nil {
		h.logger.Printf("[kvm] 已接受来自 %s 的无界漫游连接", source)
	}
	if err := kvm.ServeStream(streamCtx, conn, rw, h.input, kvm.ReceiverOptions{Logger: h.logger}); err != nil && h.logger != nil {
		h.logger.Printf("[kvm] 来自 %s 的无界漫游连接结束: %v", source, err)
	}
}

func headerHasToken(raw, want string) bool {
	for _, part := range strings.Split(raw, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}
	return false
}

func enableTCPNoDelay(conn net.Conn) {
	type netConnUnwrapper interface {
		NetConn() net.Conn
	}
	cur := conn
	for range 4 {
		if tc, ok := cur.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			return
		}
		u, ok := cur.(netConnUnwrapper)
		if !ok {
			return
		}
		cur = u.NetConn()
	}
}
