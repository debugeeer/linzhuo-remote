package host

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/netinfo"
	"lanremote/internal/signaling"
	"lanremote/internal/update"
)

func (h *host) logsRequest(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	policy := h.options.policy.read()
	if policy.DenyLogs {
		signaling.Error(w, http.StatusForbidden, "机主已关闭此项管理权限")
		return netip.Addr{}, false
	}
	source, ok := localRequester(w, r)
	if !ok {
		return netip.Addr{}, false
	}
	if tokenEqual(bearer(r), h.invite.Token) {
		return source, true
	}
	if policy.Mode != "strict" && h.options.remembered != "" && h.options.remembered.contains(requestDeviceFingerprint(r)) {
		return source, true
	}
	if policy.Mode == "lan" && h.options.approvals && (!h.options.requireInvite || h.options.serviceMode) && !h.options.confirmRequests && !h.options.restrictedHost {
		local := requestLocalAddress(r)
		if !local.IsValid() {
			local = h.invite.Address
		}
		directLANCheck := h.options.isDirectLAN
		if directLANCheck == nil {
			directLANCheck = netinfo.IsDirectLANPeer
		}
		if directLANCheck(local.Addr(), source) {
			return source, true
		}
	}
	signaling.Error(w, http.StatusUnauthorized, "此设备的诊断日志需要机主配对链接或先通过「允许并记住」授权")
	return netip.Addr{}, false
}

func (h *host) logs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.logsRequest(w, r); !ok {
		return
	}
	mode := diag.NormalizeMode(r.URL.Query().Get("mode"))
	linesLimit := diag.DefaultLines
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			linesLimit = diag.NormalizeLimit(n)
		}
	}
	report := h.nodeReport(mode, linesLimit)
	signaling.JSON(w, http.StatusOK, report)
}

func (h *host) nodeReport(mode string, linesLimit int) diag.NodeReport {
	mode = diag.NormalizeMode(mode)
	linesLimit = diag.NormalizeLimit(linesLimit)

	h.mu.Lock()
	state := "waiting"
	activePeer := ""
	active := h.active
	if active != nil {
		state = "connected"
		if active.source.IsValid() {
			activePeer = active.source.String()
		}
	}
	h.mu.Unlock()

	name := h.currentDeviceName()
	micDevice, micProblem := capture.MicStatus()
	displayInfo := capture.DesktopDiagnostics().Format()
	_, vddDetail := capture.VDDStatus()
	var peers []diag.PeerInfo
	if h.options.peers != nil {
		peers = h.options.peers()
	}
	lines, total := diag.ReadLines(mode, linesLimit)
	report := diag.NodeReport{
		Device:      name,
		Version:     update.BuildVersion,
		BuildID:     update.BuildID,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		PID:         os.Getpid(),
		Address:     h.invite.Address.String(),
		Link:        string(h.link),
		Network:     netinfo.ProbeNetworkDiagnostics(context.Background()),
		State:       state,
		ActivePeer:  activePeer,
		Display:     displayInfo,
		VDD:         vddDetail,
		ServiceMode: capture.IsRunningAsSystem(),
		MicDevice:   micDevice,
		MicProblem:  micProblem,
		UptimeSec:   diag.UptimeSeconds(),
		Now:         time.Now().Format(time.RFC3339),
		LogPath:     diag.LogFile(),
		Mode:        mode,
		TotalLines:  total,
		Peers:       peers,
		Lines:       lines,
	}
	if strings.HasPrefix(update.BuildID, "trial-") {
		report.Paste = diag.TrialPasteReport()
	}
	if active != nil {
		active.micSinkMu.RLock()
		if sink, ok := active.micSink.(interface{ RenderStats() (uint64, time.Time) }); ok {
			frames, last := sink.RenderStats()
			if frames > 0 && !last.IsZero() {
				report.MicRenderFrames = frames
				report.MicRenderAgeMS = max(0, time.Since(last).Milliseconds())
			}
		}
		active.micSinkMu.RUnlock()
	}
	// Passive capability checks only. A receipt must never create a cover,
	// request permissions, start capture or claim that a session is protected.
	report.CurtainCheck = "unavailable"
	if !canLockOnDisconnect() {
		report.CurtainCheck = "lock-unavailable"
	} else if curtainSupported() && h.curtainIdentityAllowed() {
		report.CurtainCheck = "supported"
	}
	report.CurtainOptIn = h.options.policy.read().CurtainFor != ""
	if h.options.serviceMode && report.ServiceMode {
		report.Console, _ = diag.ReadConsole(update.BuildVersion, update.BuildID)
	}
	if runtime.GOOS == "darwin" && h.options.relayReadback != nil {
		report.Relay = h.options.relayReadback()
	}
	return report
}

func discoveryPeers(search *discovery.Service) []diag.PeerInfo {
	if search == nil {
		return nil
	}
	devs := search.Devices()
	if len(devs) == 0 {
		return nil
	}
	out := make([]diag.PeerInfo, 0, len(devs))
	for _, dev := range devs {
		out = append(out, diag.PeerInfo{
			ID:          dev.ID,
			Name:        dev.Name,
			Address:     dev.Address,
			Fingerprint: dev.Fingerprint,
			MAC:         dev.MAC,
		})
	}
	return out
}

func (d *Desktop) syncPeersSnapshot(ctx context.Context, run *desktopRun, self diag.PeerInfo) {
	path := diag.PeersSnapshotPath()
	d.mu.Lock()
	svcMode := d.serviceMode
	invite := d.status.Invite
	pairingAddress := d.status.Address
	d.mu.Unlock()
	svcPeersPath := ""
	svcStatusPath := ""
	if svcMode {
		svcPeersPath = diag.ServicePeersSnapshotPath()
		svcStatusPath = diag.ServiceStatusPath()
		if svcPeersPath != "" {
			path = svcPeersPath
		}
	}
	if path == "" {
		return
	}
	var pairingInstance string
	var releasePairing func()
	var retryPairing time.Time
	pid := os.Getpid()
	defer diag.RemovePeersSnapshotIfOwner(path, pid)
	if svcStatusPath != "" {
		defer func() {
			_ = os.Remove(svcStatusPath)
			if releasePairing != nil {
				releasePairing()
			}
		}()
	}

	lastKey := ""
	var lastWrite time.Time
	writeIfNeeded := func(force bool) {
		d.mu.Lock()
		st := d.status
		network := d.network
		var search *discovery.Service
		var listener *host
		if d.run == run {
			search, listener = d.run.search, d.run.host
		}
		d.mu.Unlock()
		var devs []discovery.Device
		if search != nil {
			devs = search.Devices()
		}
		peers := discoveryPeers(search)
		curName := d.DeviceName()
		self.Name = curName
		if svcStatusPath != "" {
			// A transient registry error must not leave a healthy listener
			// without its owner link until the next manual service repair.
			if pairingInstance == "" && !time.Now().Before(retryPairing) {
				instance, release, err := publishServiceInvite(invite)
				if err != nil {
					log.Printf("[service] 无法发布机主配对凭据，将自动重试: %v", err)
					retryPairing = time.Now().Add(15 * time.Second)
				} else {
					pairingInstance, releasePairing = instance, release
				}
			}
			var addresses []string
			var interactive bool
			var activePeer string
			if listener != nil {
				listener.mu.Lock()
				interactive = listener.interactive != nil && listener.interactive.reserved
				if listener.active != nil && listener.active.source.IsValid() {
					activePeer = listener.active.source.String()
				}
				listener.mu.Unlock()
				invites := listener.pairingInvites()
				addresses = pairingAddresses(invites)
				if len(invites) > 0 {
					st.Address = invites[0].Address.String()
				} else {
					st.Address = ""
				}
			}
			writeServiceStatusSnapshot(svcStatusPath, ServiceStatusSnapshot{
				PairingInstance:  pairingInstance,
				PairingAddress:   pairingAddress,
				OwnerPID:         pid,
				Version:          update.BuildVersion,
				UpdatedAt:        time.Now(),
				State:            st.State,
				ActivePeer:       activePeer,
				Interactive:      interactive,
				Address:          st.Address,
				PairingAddresses: addresses,
				Network:          &network,
				Name:             curName,
				Devices:          devs,
			})
		}
		keyBytes, _ := json.Marshal(struct {
			Name  string          `json:"name"`
			Peers []diag.PeerInfo `json:"peers"`
		}{Name: curName, Peers: peers})
		key := string(keyBytes)
		if !force && key == lastKey && time.Since(lastWrite) < 30*time.Second {
			return
		}
		snap := diag.PeersSnapshot{
			OwnerPID:  pid,
			UpdatedAt: time.Now(),
			Version:   update.BuildVersion,
			Self:      self,
			Peers:     peers,
		}
		if err := diag.WritePeersSnapshot(path, snap); err == nil {
			lastKey = key
			lastWrite = time.Now()
		}
	}

	writeIfNeeded(true)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeIfNeeded(false)
		}
	}
}

// CollectLogs collects diagnostic logs from this device and/or owner-paired LAN
// peers over fingerprint-pinned TLS. target may be "all" (default), "local",
// or a specific peer ID / name / IP.
func (d *Desktop) CollectLogs(ctx context.Context, target, mode string, linesLimit int) []diag.NodeReport {
	mode = diag.NormalizeMode(mode)
	linesLimit = diag.NormalizeLimit(linesLimit)
	target = strings.TrimSpace(target)
	if target == "" {
		target = "all"
	}

	d.mu.Lock()
	var listener *host
	status := d.status
	svcMode := d.serviceMode
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
	}
	d.mu.Unlock()

	var localReport diag.NodeReport
	if listener != nil {
		localReport = listener.nodeReport(mode, linesLimit)
	} else {
		address, state, activePeer := status.Address, status.State, ""
		svcManaged := false
		if !svcMode {
			if _, running := d.serviceState(); running {
				svcManaged = true
				if snap, ok := readServiceStatusSnapshot(); ok {
					address = snap.Address
					activePeer = snap.ActivePeer
					if snap.State != "" {
						state = snap.State
					} else {
						state = "waiting"
					}
				} else {
					state = "starting"
				}
			}
		}
		var peers []diag.PeerInfo
		for _, dev := range d.discoveredDevices() {
			peers = append(peers, diag.PeerInfo{
				ID:          dev.ID,
				Name:        dev.Name,
				Address:     dev.Address,
				Fingerprint: dev.Fingerprint,
				MAC:         dev.MAC,
			})
		}
		lines, total := diag.ReadLines(mode, linesLimit)
		micDevice, micProblem := capture.MicStatus()
		_, vddDetail := capture.VDDStatus()
		localReport = diag.NodeReport{
			Device:      d.DeviceName(),
			Version:     update.BuildVersion,
			OS:          runtime.GOOS,
			Arch:        runtime.GOARCH,
			PID:         os.Getpid(),
			Address:     address,
			Network:     netinfo.ProbeNetworkDiagnostics(ctx),
			State:       state,
			ActivePeer:  activePeer,
			ServiceMode: svcManaged,
			Display:     capture.DesktopDiagnostics().Format(),
			VDD:         vddDetail,
			MicDevice:   micDevice,
			MicProblem:  micProblem,
			UptimeSec:   diag.UptimeSeconds(),
			Now:         time.Now().Format(time.RFC3339),
			LogPath:     diag.LogFile(),
			Mode:        mode,
			TotalLines:  total,
			Peers:       peers,
			Lines:       lines,
		}
	}
	localReport.Local = true
	if runtime.GOOS == "windows" && listener == nil && diag.ServiceDataDir() != "" {
		if installed, _ := d.serviceState(); installed {
			// The GUI and the service write different logs. Include only
			// recent confirmation failures in the local GUI report.
			path := filepath.Join(diag.ServiceDataDir(), "logs", "linzhuo.log")
			if events := serviceConfirmationEvents(path); len(events) > 0 {
				localReport.Lines = append(localReport.Lines, events...)
				localReport.TotalLines += len(events)
			}
			if events := serviceAccessEvents(path); len(events) > 0 {
				localReport.Lines = append(localReport.Lines, events...)
				localReport.TotalLines += len(events)
			}
		}
	}

	if strings.EqualFold(target, "local") || strings.EqualFold(target, "self") {
		return []diag.NodeReport{localReport}
	}

	var selected []managementPeer
	needle := strings.ToLower(target)
	for _, peer := range d.syncUpdatePeers() {
		if strings.EqualFold(target, "all") || strings.EqualFold(peer.ID, target) ||
			(!validDeviceFingerprint(needle) && (strings.Contains(strings.ToLower(peer.Name), needle) || strings.Contains(strings.ToLower(peer.Address), needle))) {
			selected = append(selected, peer)
		}
	}
	remoteReports := make([]diag.NodeReport, len(selected))
	var wg sync.WaitGroup
	for i, peer := range selected {
		wg.Add(1)
		go func() {
			defer wg.Done()
			report, err := diag.FetchPeerLogs(ctx, peer.invite, mode, linesLimit)
			if err != nil {
				report = diag.NodeReport{Device: peer.Name, Address: peer.Address, Mode: mode,
					Now: time.Now().Format(time.RFC3339), Error: err.Error()}
			}
			remoteReports[i] = report
		}()
	}
	wg.Wait()

	sort.Slice(remoteReports, func(i, j int) bool {
		if remoteReports[i].Device == remoteReports[j].Device {
			return remoteReports[i].Address < remoteReports[j].Address
		}
		return remoteReports[i].Device < remoteReports[j].Device
	})

	if strings.EqualFold(target, "all") {
		if len(remoteReports) == 0 && len(localReport.Peers) > 0 {
			localReport.Lines = append(localReport.Lines, "[诊断] 仅含本机日志。发现的设备尚无可用的机主配对记录，未读取其日志。")
			localReport.TotalLines++
		}
		return append([]diag.NodeReport{localReport}, remoteReports...)
	}
	if len(remoteReports) == 0 && (strings.Contains(strings.ToLower(localReport.Device), strings.ToLower(target)) ||
		strings.Contains(strings.ToLower(localReport.Address), strings.ToLower(target))) {
		return []diag.NodeReport{localReport}
	}
	return remoteReports
}

func serviceConfirmationEvents(path string) []string {
	lines, ok := diag.ServiceLogTail(path)
	if !ok {
		return nil
	}
	var events []string
	for _, line := range lines {
		if strings.Contains(line, "[host] 暂无法在机主桌面确认连接:") ||
			strings.Contains(line, "[host] 在机主桌面确认连接失败:") ||
			strings.Contains(line, "[host] 本次普通桌面共享失败:") {
			events = append(events, "[无人值守服务] "+diag.Sanitize(line))
		}
	}
	return events[max(0, len(events)-5):]
}

func serviceAccessEvents(path string) []string {
	lines, ok := diag.ServiceLogTail(path)
	if !ok {
		return nil
	}
	var events []string
	for _, line := range lines {
		if strings.Contains(line, "[access] ") {
			events = append(events, "[无人值守服务] "+diag.Sanitize(line))
		}
	}
	return events[max(0, len(events)-8):]
}

func selfPeerInfo(name string, inviteAddress string, fingerprint [32]byte) diag.PeerInfo {
	fp := hex.EncodeToString(fingerprint[:])
	return diag.PeerInfo{
		ID:          fp,
		Name:        name,
		Address:     inviteAddress,
		Fingerprint: fp,
	}
}
