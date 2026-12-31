package host

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"lanremote/internal/signaling"
	"lanremote/internal/tunnel"
)

const errRemoteTunnelDisabled = "被控端未开启「允许加密端口转发」，请先在对方设置 → 被控中开启"

func (h *host) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if h.options.restrictedHost {
		signaling.Error(w, http.StatusForbidden, "当前设备模式不支持加密端口转发")
		return
	}
	source, ok := h.trustedToolRequest(w, r)
	if !ok {
		return
	}
	if !h.options.toolsPolicy.allowTunnel() {
		signaling.Error(w, http.StatusForbidden, errRemoteTunnelDisabled)
		return
	}

	port, err := tunnel.ParseTargetPort(r.Header.Get(tunnel.PortHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if tunnel.IsBlockedTargetPort(port, h.options.tunnelBlockedPorts) {
		signaling.Error(w, http.StatusForbidden, "出于安全限制，禁止转发邻桌本机敏感端口")
		return
	}
	if !headerHasToken(r.Header.Get("Connection"), "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), tunnel.UpgradeHeaderValue) {
		w.Header().Set("Upgrade", tunnel.UpgradeHeaderValue)
		signaling.Error(w, http.StatusUpgradeRequired, "需要升级到加密端口转发协议")
		return
	}

	// STRICT SECURITY BOUNDARY: dial ONLY IPv4 loopback 127.0.0.1:<port>.
	// Never accept caller-supplied hostnames or external IPs.
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	targetConn, err := dialer.DialContext(r.Context(), "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		signaling.Error(w, http.StatusBadGateway, fmt.Sprintf("被控端 127.0.0.1:%d 未启动或拒绝连接", port))
		return
	}
	tunnel.EnableTCPNoDelay(targetConn)

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = targetConn.Close()
		signaling.Error(w, http.StatusInternalServerError, "当前连接不支持加密端口转发升级")
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		_ = targetConn.Close()
		signaling.Error(w, http.StatusInternalServerError, "加密端口转发协议升级失败")
		return
	}

	// Clear HTTP server deadlines before entering raw bidirectional TCP proxying.
	_ = conn.SetDeadline(time.Time{})
	_ = targetConn.SetDeadline(time.Time{})
	enableTCPNoDelay(conn)

	_, _ = rw.WriteString(
		"HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: " + tunnel.UpgradeHeaderValue + "\r\n" +
			"Connection: Upgrade\r\n\r\n",
	)
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		_ = targetConn.Close()
		return
	}

	if h.logger != nil {
		h.logger.Printf("[tunnel] 已接受来自 %s 的端口转发 -> 127.0.0.1:%d", source, port)
	}
	tunCtx, tunCancel := context.WithCancel(h.ctx)
	h.mu.Lock()
	h.tunnelSeq++
	tunID := h.tunnelSeq
	if h.tunnelCancels == nil {
		h.tunnelCancels = make(map[uint64]func())
	}
	h.tunnelCancels[tunID] = func() {
		tunCancel()
		_ = conn.Close()
		_ = targetConn.Close()
	}
	h.mu.Unlock()
	defer func() {
		tunCancel()
		h.mu.Lock()
		delete(h.tunnelCancels, tunID)
		h.mu.Unlock()
	}()
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "tunnel",
		Peer:    source.String(),
		Action:  "tunnel_start",
		Outcome: "ok",
		Detail:  fmt.Sprintf("127.0.0.1:%d", port),
	})
	tunnel.ProxyBidirectional(tunCtx, rw.Reader, conn, targetConn, nil, nil)
}
