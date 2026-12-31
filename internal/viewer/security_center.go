package viewer

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/signaling"
)

const securityOverviewAuditLimit = 25

// SecurityOverviewResponse combines host security visibility with viewer-side
// active tunnel / terminal / KVM / AI Hub counters and merged sanitized audits.
type SecurityOverviewResponse struct {
	host.SecurityOverview
	ActiveAIHub          int `json:"activeAIHub"`
	ViewerActiveTunnels  int `json:"viewerActiveTunnels"`
	ViewerActiveTerminal int `json:"viewerActiveTerminal"`
	ViewerActiveKVM      int `json:"viewerActiveKVM"`
}

// SecurityLockdownResponse summarizes the combined host + viewer emergency
// lockdown outcome along with a refreshed overview snapshot.
type SecurityLockdownResponse struct {
	Disconnected int                      `json:"disconnected"`
	ScreenLocked bool                     `json:"screenLocked"`
	LockError    string                   `json:"lockError,omitempty"`
	Overview     SecurityOverviewResponse `json:"overview"`
}

func (d *desktopEndpoints) buildSecurityOverview(ctx context.Context) SecurityOverviewResponse {
	var hostOv host.SecurityOverview
	if d.host != nil {
		hostOv = d.host.SecurityOverview(ctx)
	}
	if hostOv.TrustedPeers == nil {
		hostOv.TrustedPeers = []host.TrustedPeerSummary{}
	}
	if hostOv.Audit == nil {
		hostOv.Audit = []host.SecurityAuditEntry{}
	}

	viewerTunnels := d.tunnels.activeCount()
	viewerTerminal := d.terminal.activeCount()
	viewerKVM := d.kvm.activeCount()
	activeAIHub := d.hub.activeDelegationCount()

	hostOv.ActiveTunnels += viewerTunnels
	hostOv.ActiveTerminal += viewerTerminal
	hostOv.ActiveKVM += viewerKVM
	hostOv.ActiveTotal = hostOv.ActiveScreen +
		hostOv.ActiveTerminal +
		hostOv.ActiveTunnels +
		hostOv.ActiveWebShare +
		hostOv.ActiveKVM +
		activeAIHub

	var hubAudits []host.SecurityAuditEntry
	if d.hub != nil {
		for _, entry := range d.hub.recentAudit(securityOverviewAuditLimit) {
			hubAudits = append(hubAudits, convertHubAuditEntry(entry))
		}
	}
	hostOv.Audit = mergeViewerSecurityAudits(hostOv.Audit, hubAudits, securityOverviewAuditLimit)

	return SecurityOverviewResponse{
		SecurityOverview:     hostOv,
		ActiveAIHub:          activeAIHub,
		ViewerActiveTunnels:  viewerTunnels,
		ViewerActiveTerminal: viewerTerminal,
		ViewerActiveKVM:      viewerKVM,
	}
}

func convertHubAuditEntry(entry HubAuditEntry) host.SecurityAuditEntry {
	peer := strings.TrimSpace(entry.Caller)
	if peer == "" {
		peer = strings.TrimSpace(entry.DeviceName)
	}
	detailParts := make([]string, 0, 3)
	if name := strings.TrimSpace(entry.DeviceName); name != "" && name != peer {
		detailParts = append(detailParts, name)
	}
	if summary := strings.TrimSpace(entry.Summary); summary != "" {
		detailParts = append(detailParts, summary)
	}
	if det := strings.TrimSpace(entry.Detail); det != "" {
		detailParts = append(detailParts, det)
	}
	outcome := strings.TrimSpace(entry.Outcome)
	if outcome == "" {
		outcome = "ok"
	}
	return sanitizeSecurityAuditEntry(host.SecurityAuditEntry{
		Time:    entry.Timestamp,
		Kind:    "mcp",
		Peer:    peer,
		Action:  entry.Action,
		Outcome: outcome,
		Detail:  strings.Join(detailParts, " · "),
	})
}

func sanitizeSecurityAuditEntry(e host.SecurityAuditEntry) host.SecurityAuditEntry {
	return host.SecurityAuditEntry{
		Time:    strings.TrimSpace(e.Time),
		Kind:    host.SanitizeAuditText(e.Kind, 24),
		Peer:    host.SanitizeAuditText(e.Peer, 64),
		Action:  host.SanitizeAuditText(e.Action, 48),
		Outcome: host.SanitizeAuditText(e.Outcome, 24),
		Detail:  host.SanitizeAuditText(e.Detail, 160),
	}
}

func mergeViewerSecurityAudits(hostAudits, hubAudits []host.SecurityAuditEntry, limit int) []host.SecurityAuditEntry {
	if limit <= 0 {
		limit = securityOverviewAuditLimit
	}
	combined := make([]host.SecurityAuditEntry, 0, len(hostAudits)+len(hubAudits))
	for _, e := range hostAudits {
		combined = append(combined, sanitizeSecurityAuditEntry(e))
	}
	for _, e := range hubAudits {
		combined = append(combined, sanitizeSecurityAuditEntry(e))
	}
	if len(combined) == 0 {
		return []host.SecurityAuditEntry{}
	}
	sort.SliceStable(combined, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339Nano, combined[i].Time)
		tj, ej := time.Parse(time.RFC3339Nano, combined[j].Time)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return combined[i].Time > combined[j].Time
	})
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined
}

func (d *desktopEndpoints) handleSecurityOverview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	signaling.JSON(w, http.StatusOK, d.buildSecurityOverview(ctx))
}

func (d *desktopEndpoints) handleSecurityRevokePeer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var req struct {
		ID string `json:"id"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		signaling.Error(w, http.StatusBadRequest, "请指定要撤销的设备标识")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	if d.host == nil {
		signaling.Error(w, http.StatusConflict, "本机被控模块未就绪")
		return
	}
	if err := d.host.RevokeTrustedPeer(ctx, req.ID); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "无效") {
			status = http.StatusBadRequest
		}
		signaling.Error(w, status, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, d.buildSecurityOverview(ctx))
}

func (d *desktopEndpoints) handleSecurityEmergencyLockdown(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var req struct {
		LockScreen *bool `json:"lockScreen"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "紧急断开参数无效")
		return
	}
	wantLock := true
	if req.LockScreen != nil {
		wantLock = *req.LockScreen
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	viewerDisconnected := 0
	viewerDisconnected += d.tunnels.stopAllForLockdown()
	viewerDisconnected += d.terminal.closeAllSessions()
	viewerDisconnected += d.kvm.emergencyStop()
	viewerDisconnected += d.hub.emergencyStopAll()

	var hostRes host.EmergencyLockdownResult
	if d.host != nil {
		hostRes = d.host.EmergencyLockdownWithOptions(ctx, host.EmergencyLockdownOptions{
			LockScreen: wantLock,
		})
	}

	signaling.JSON(w, http.StatusOK, SecurityLockdownResponse{
		Disconnected: viewerDisconnected + hostRes.Disconnected,
		ScreenLocked: hostRes.ScreenLocked,
		LockError:    hostRes.LockError,
		Overview:     d.buildSecurityOverview(ctx),
	})
}
