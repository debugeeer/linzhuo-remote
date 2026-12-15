package viewer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type directCopyRequest struct {
	Invite        string `json:"invite"`
	Session       string `json:"session"`
	SourceInvite  string `json:"sourceInvite"`
	SourceSession string `json:"sourceSession"`
	FileBatch     string `json:"fileBatch"`
	ExpectedCount int    `json:"expectedCount"`
	FullSpeed     *bool  `json:"fullSpeed"`
}

// Resolve once, before requesting the IP-bound grant. Both devices also
// check that the other endpoint is directly reachable on their own LAN.
func directPeer(ctx context.Context, raw string) (pairing.Invite, error) {
	inv, err := pairing.Parse(raw)
	if err != nil {
		return pairing.Invite{}, err
	}
	addresses, err := inv.Resolve(ctx)
	if err != nil || len(addresses) != 1 || !addresses[0].Addr().IsPrivate() {
		return pairing.Invite{}, errors.New("直传需要两台设备使用明确的局域网地址，请重新连接")
	}
	return inv.WithEndpoint(addresses[0].String())
}

func (d *desktopEndpoints) clipboardDirectFiles(w http.ResponseWriter, r *http.Request) {
	var req directCopyRequest
	if signaling.ReadJSON(w, r, &req) != nil || req.Session == "" || len(req.Session) > 128 || req.SourceSession == "" || len(req.SourceSession) > 128 ||
		req.FileBatch == "" || len(req.FileBatch) > 128 || req.ExpectedCount < 1 || req.ExpectedCount > transfer.MaxClipboardEntries || req.FullSpeed == nil {
		signaling.Error(w, http.StatusBadRequest, "直传请求无效，请重新复制并选择传输速度")
		return
	}
	lookup, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	source, err := directPeer(lookup, req.SourceInvite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := directPeer(lookup, req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if source.Address.Addr() == target.Address.Addr() || source.Fingerprint == target.Fingerprint {
		signaling.Error(w, http.StatusBadRequest, "请选择另一台被控设备进行直传")
		return
	}
	if http.NewResponseController(w).SetWriteDeadline(time.Time{}) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动设备间直传")
		return
	}
	reply := clipboardBatchReply{w: w, stream: r.Header.Get("Accept") == "application/x-ndjson"}
	if err := coordinateDirectCopy(r.Context(), source, target, req, &reply); err != nil && r.Context().Err() == nil {
		reply.fail(http.StatusBadGateway, err.Error())
	}
}

func clipboardControlPost(ctx context.Context, peer pairing.Invite, session, path string, payload any, problem string) (*http.Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New(problem)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+peer.Authority()+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New(problem)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+peer.Token)
	req.Header.Set(transfer.SessionHeader, session)
	resp, err := peerClient(peer, 0).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return nil, pairing.ErrFingerprint
		}
		return nil, errors.New(problem)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, errors.New(problem)
	}
	return resp, nil
}

func directGrant(ctx context.Context, source, target pairing.Invite, req directCopyRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	resp, err := clipboardControlPost(ctx, source, req.SourceSession, host.ClipboardGrantPath, transfer.DirectClipboardGrantRequest{
		FileBatch: req.FileBatch, ExpectedCount: req.ExpectedCount, TargetIP: target.Address.Addr().String(),
	}, "无法取得直传授权，请确认来源设备已连接并支持直传")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var grant transfer.DirectClipboardGrant
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&grant) != nil || grant.Grant == "" || len(grant.Grant) > 128 {
		return "", errors.New("来源设备的直传授权无效，请重新复制")
	}
	return grant.Grant, nil
}

// The controller only requests a read grant and proxies small progress events.
// It never opens a data stream, stages a file, or writes the OS clipboard.
func coordinateDirectCopy(ctx context.Context, source, target pairing.Invite, req directCopyRequest, reply *clipboardBatchReply) error {
	reply.state.Scanning = true
	if err := reply.progress(0, req.ExpectedCount); err != nil {
		return err
	}
	grant, err := directGrant(ctx, source, target, req)
	if err != nil {
		return err
	}
	stream, track, stop := transfer.WithActivityTimeout(ctx)
	defer stop()
	resp, err := clipboardControlPost(stream, target, req.Session, host.ClipboardDirectPath, transfer.DirectClipboardRequest{
		SourceAddress: source.Address.String(), SourceFingerprint: hex.EncodeToString(source.Fingerprint[:]),
		Grant: grant, ExpectedCount: req.ExpectedCount, FullSpeed: req.FullSpeed,
	}, "无法开始直传，请确认目标设备已连接并支持直传")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	interrupted := errors.New("直传中断，请检查两台设备的局域网连接后重新复制")
	scanner := bufio.NewScanner(track(resp.Body))
	for scanner.Scan() {
		var event struct {
			transfer.ClipboardProgress
			Done  bool   `json:"done"`
			Batch string `json:"batch"`
			Count int    `json:"count"`
			Error string `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			return interrupted
		}
		if event.Error != "" {
			return errors.New(event.Error)
		}
		if event.Done {
			if event.Count != req.ExpectedCount || event.Batch == "" || len(event.Batch) > 128 {
				return interrupted
			}
			if ctx.Err() == nil && reply.finish(clipboardBatchResult{Batch: event.Batch, Count: event.Count, Folders: event.Folders, FilesTotal: event.FilesTotal}) == nil {
				return nil
			}
			discardClipboardBatch(ctx, peerClient(target, 0), target, req.Session, event.Batch)
			return interrupted
		}
		if event.Total != req.ExpectedCount || event.Completed < 0 || event.Completed > event.Total || event.Bytes < 0 || event.TotalBytes < event.Bytes {
			return interrupted
		}
		reply.state = clipboardProgress(event.ClipboardProgress)
		if err := reply.progress(event.Completed, event.Total); err != nil {
			return interrupted
		}
	}
	return interrupted
}
