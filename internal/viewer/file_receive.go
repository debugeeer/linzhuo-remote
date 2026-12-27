package viewer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

// A receive is initiated by one explicit click in the authenticated desktop.
// Never resume after a session change, or persist the invite or partial file.
type receiveRequest struct {
	Invite  string `json:"invite"`
	Session string `json:"session"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
}

type downloadProgress struct {
	Bytes       int64  `json:"bytes"`
	Size        int64  `json:"size"`
	Retries     int    `json:"retries,omitempty"`
	Saved       string `json:"saved,omitempty"`
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
	Error       string `json:"error,omitempty"`
}

func (req receiveRequest) valid() bool {
	return req.ID != "" && len(req.ID) <= 128 && req.Session != "" && len(req.Session) <= 128 && req.Size >= 0 && req.Size <= transfer.MaxStreamBytes
}

func (req receiveRequest) open(ctx context.Context) (*sharedReader, error) {
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		return nil, errors.New("远控会话无效")
	}
	client := peerClient(invite, 0)
	client.Transport.(*http.Transport).ResponseHeaderTimeout = 10 * time.Second
	src := &sharedReader{
		ctx: ctx, client: client, address: "https://" + invite.Authority() + host.FileDownloadPath + "?id=" + url.QueryEscape(req.ID),
		token: invite.Token, selection: req, progress: func(bool) error { return nil },
	}
	if err := src.open(); err != nil {
		return nil, err
	}
	return src, nil
}

func receiveSharedFile(w http.ResponseWriter, r *http.Request) {
	var req receiveRequest
	if signaling.ReadJSON(w, r, &req) != nil || !req.valid() {
		signaling.Error(w, http.StatusBadRequest, "文件信息无效")
		return
	}
	dir, err := transfer.Downloads()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法打开下载文件夹")
		return
	}
	ctx, track, stop, err := transfer.HTTPStream(r.Context(), w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件接收")
		return
	}
	defer stop()
	src, err := req.open(ctx)
	if err != nil {
		signaling.Error(w, http.StatusBadGateway, err.Error())
		return
	}
	defer src.closeBody()
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(p downloadProgress) error {
		if err := encoder.Encode(p); err != nil {
			return err
		}
		return controller.Flush()
	}
	last := time.Now()
	src.progress = func(retry bool) error {
		if !retry && time.Since(last) < 300*time.Millisecond {
			return nil
		}
		last = time.Now()
		return send(downloadProgress{Bytes: src.offset, Size: req.Size, Retries: src.retries})
	}
	if src.progress(true) != nil {
		return
	}
	result, err := transfer.Receive(ctx, dir, req.Name, track(src), req.Size)
	p := downloadProgress{Bytes: src.offset, Size: req.Size, Retries: src.retries}
	if err != nil {
		switch {
		case errors.Is(err, transfer.ErrInsufficientSpace):
			p.Error = err.Error()
		case src.problem != nil:
			p.Error = src.problem.Error()
		default:
			p.Error = "文件未保存，请检查下载目录权限和剩余空间"
		}
	} else {
		src.closeBody()
		p.Saved = result.Name
		p.Unconfirmed = !src.confirm()
	}
	_ = send(p)
}

// Only an interrupted remote read is retried. A local write error immediately
// exits Receive, which removes its unpublished temporary file.
type sharedReader struct {
	ctx            context.Context
	client         *http.Client
	address, token string
	selection      receiveRequest
	body           io.ReadCloser
	offset         int64
	retries        int
	problem        error
	progress       func(bool) error
}

func (s *sharedReader) closeBody() {
	if s.body != nil {
		_ = s.body.Close()
		s.body = nil
	}
}

func (s *sharedReader) request(ctx context.Context, method string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set(transfer.SessionHeader, s.selection.Session)
	req.Header.Set(transfer.StreamHeader, "1")
	req.Header.Set("Accept-Encoding", "identity")
	if method == http.MethodGet && s.offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", s.offset))
	}
	return s.client.Do(req)
}

var errDownloadInterrupted = errors.New("网络传输中断，文件未保存，请在当前会话重试")

func (s *sharedReader) open() error {
	resp, err := s.request(s.ctx, http.MethodGet)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return pairing.ErrFingerprint
		}
		return errDownloadInterrupted
	}
	name, err := transfer.ParseName(resp.Header.Get(transfer.NameHeader))
	size := s.selection.Size
	validStatus := resp.StatusCode == http.StatusOK && s.offset == 0
	if s.offset > 0 {
		validStatus = resp.StatusCode == http.StatusPartialContent && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", s.offset, size-1, size)
	}
	if !validStatus || err != nil || name != s.selection.Name || resp.ContentLength != size-s.offset || resp.Header.Get("Content-Type") != fileContentType || resp.Header.Get("ETag") != strconv.Quote(s.selection.ID) {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusConflict {
			return errDownloadInterrupted
		}
		return errors.New("对端文件或会话已变化，请重新选择")
	}
	s.body = resp.Body
	return nil
}

func (s *sharedReader) Read(buf []byte) (int, error) {
	for {
		if s.offset == s.selection.Size {
			return 0, io.EOF
		}
		if s.ctx.Err() != nil {
			return 0, s.ctx.Err()
		}
		if s.body == nil {
			if s.retries >= 3 {
				s.problem = errDownloadInterrupted
				return 0, s.problem
			}
			s.retries++
			if err := s.progress(true); err != nil {
				return 0, err
			}
			select {
			case <-s.ctx.Done():
				return 0, s.ctx.Err()
			case <-time.After(time.Duration(s.retries) * 300 * time.Millisecond):
			}
			if err := s.open(); err != nil {
				if errors.Is(err, errDownloadInterrupted) {
					continue
				}
				s.problem = err
				return 0, err
			}
		}
		n, err := s.body.Read(buf)
		s.offset += int64(n)
		if err != nil {
			s.closeBody()
		}
		if n > 0 {
			return n, s.progress(false)
		}
		if err == nil {
			return 0, nil
		}
	}
}

func (s *sharedReader) confirm() bool {
	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := s.request(ctx, http.MethodPost)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				return true
			}
			if resp.StatusCode != http.StatusConflict {
				return false
			}
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return false
}
