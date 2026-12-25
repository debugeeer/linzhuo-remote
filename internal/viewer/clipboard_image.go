package viewer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

func (d *desktopEndpoints) clipboardPullImage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite      string `json:"invite"`
		Session     string `json:"session"`
		ImageID     string `json:"imageId"`
		ExpectedSeq uint64 `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 || req.ImageID == "" || len(req.ImageID) > 128 {
		signaling.Error(w, http.StatusBadRequest, "剪贴板截图请求无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	device, err := input.New()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法访问本机剪贴板")
		return
	}
	defer device.Close()
	if req.ExpectedSeq != 0 && device.ClipboardSeq() != req.ExpectedSeq {
		signaling.JSON(w, http.StatusOK, struct {
			Skipped bool   `json:"skipped"`
			Seq     uint64 `json:"seq"`
		}{Skipped: true, Seq: device.ClipboardSeq()})
		return
	}
	pngBytes, err := downloadRemoteClipboardImage(r.Context(), invite, req.Session, req.ImageID)
	if err != nil {
		signaling.Error(w, http.StatusBadGateway, err.Error())
		return
	}
	if req.ExpectedSeq != 0 && device.ClipboardSeq() != req.ExpectedSeq {
		signaling.JSON(w, http.StatusOK, struct {
			Skipped bool   `json:"skipped"`
			Seq     uint64 `json:"seq"`
		}{Skipped: true, Seq: device.ClipboardSeq()})
		return
	}
	if err := device.ClipboardWriteImage(r.Context(), pngBytes); err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法将截图写入本机剪贴板")
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		Bytes int    `json:"bytes"`
		Seq   uint64 `json:"seq"`
	}{Bytes: len(pngBytes), Seq: device.ClipboardSeq()})
}

func (d *desktopEndpoints) clipboardPasteImage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite        string `json:"invite"`
		Session       string `json:"session"`
		SourceInvite  string `json:"sourceInvite,omitempty"`
		SourceSession string `json:"sourceSession,omitempty"`
		SourceImageID string `json:"sourceImageId,omitempty"`
		ExpectedSeq   uint64 `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 {
		signaling.Error(w, http.StatusBadRequest, "远控会话信息无效")
		return
	}
	targetInvite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}

	var (
		pngBytes []byte
		seq      uint64
	)
	if req.SourceImageID != "" {
		if req.SourceInvite == "" || req.SourceSession == "" || len(req.SourceSession) > 128 || len(req.SourceImageID) > 128 {
			signaling.Error(w, http.StatusBadRequest, "来源截图参数无效")
			return
		}
		sourceInvite, err := pairing.Parse(req.SourceInvite)
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		pngBytes, err = downloadRemoteClipboardImage(r.Context(), sourceInvite, req.SourceSession, req.SourceImageID)
		if err != nil {
			signaling.Error(w, http.StatusBadGateway, err.Error())
			return
		}
	} else {
		device, err := input.New()
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法读取本机剪贴板")
			return
		}
		defer device.Close()
		seq = device.ClipboardSeq()
		if req.ExpectedSeq != 0 && seq != req.ExpectedSeq {
			signaling.Error(w, http.StatusConflict, "本机剪贴板已变化，请重新截图后再粘贴")
			return
		}
		pngBytes, err = device.ClipboardReadImage(r.Context())
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		if seq != device.ClipboardSeq() {
			signaling.Error(w, http.StatusConflict, "本机剪贴板已变化，请重新截图后再粘贴")
			return
		}
		if len(pngBytes) == 0 {
			signaling.JSON(w, http.StatusOK, struct {
				Empty bool   `json:"empty"`
				Seq   uint64 `json:"seq"`
			}{Empty: true, Seq: seq})
			return
		}
	}

	imageID, uploadedBytes, err := uploadRemoteClipboardImage(r.Context(), targetInvite, req.Session, pngBytes)
	if err != nil {
		signaling.Error(w, http.StatusBadGateway, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		ImageID string `json:"imageId"`
		Bytes   int    `json:"bytes"`
		Seq     uint64 `json:"seq,omitempty"`
	}{ImageID: imageID, Bytes: uploadedBytes, Seq: seq})
}

func downloadRemoteClipboardImage(ctx context.Context, invite pairing.Invite, sessionID, imageID string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoint := "https://" + invite.Authority() + host.ClipboardImagePath + "?id=" + url.QueryEscape(imageID)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("来源设备地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(transfer.SessionHeader, sessionID)
	resp, err := peerClient(invite, 20*time.Second).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return nil, pairing.ErrFingerprint
		}
		return nil, errors.New("读取远端剪贴板截图失败，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, errors.New("远端剪贴板截图已失效，请重新截图")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, input.MaxClipboardImageBytes+1))
	if err != nil {
		return nil, errors.New("下载远端剪贴板截图中断，请重试")
	}
	if err := input.ValidateClipboardPNG(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func uploadRemoteClipboardImage(ctx context.Context, invite pairing.Invite, sessionID string, pngBytes []byte) (string, int, error) {
	if err := input.ValidateClipboardPNG(pngBytes); err != nil {
		return "", 0, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoint := "https://" + invite.Authority() + host.ClipboardImagePath
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(pngBytes))
	if err != nil {
		return "", 0, errors.New("目标设备地址无效")
	}
	req.ContentLength = int64(len(pngBytes))
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set(transfer.SessionHeader, sessionID)
	resp, err := peerClient(invite, 20*time.Second).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return "", 0, pairing.ErrFingerprint
		}
		return "", 0, errors.New("发送剪贴板截图失败，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error != "" {
			return "", 0, errors.New(failure.Error)
		}
		return "", 0, errors.New("目标设备未能接收剪贴板截图")
	}
	var res struct {
		ImageID string `json:"imageId"`
		Bytes   int    `json:"bytes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res); err != nil || res.ImageID == "" {
		return "", 0, errors.New("目标设备返回的截图响应无效")
	}
	return res.ImageID, res.Bytes, nil
}
