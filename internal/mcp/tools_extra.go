package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	maxCaptureAfterMs  = 5000
	defaultWaitMs      = 5000
	maxWaitMs          = 30000
	defaultWaitPollMs  = 200
	defaultWaitThresh  = 0.015
	defaultListFilesN  = 100
	maxListFilesN      = 200
)

func boolPtr(v bool) *bool { return &v }

func toolAnnotations(title string, readOnly, destructive, idempotent bool) *ToolAnnotations {
	return &ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    boolPtr(readOnly),
		DestructiveHint: boolPtr(destructive),
		IdempotentHint:  boolPtr(idempotent),
		OpenWorldHint:   boolPtr(false),
	}
}

func regionInputSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Optional sub-rectangle of the screen to crop at full native sharpness before scaling to max_width.",
		"properties": map[string]any{
			"x": map[string]any{
				"type":        "number",
				"description": "Left edge of crop region (normalized 0..1 or pixel X).",
			},
			"y": map[string]any{
				"type":        "number",
				"description": "Top edge of crop region (normalized 0..1 or pixel Y).",
			},
			"width": map[string]any{
				"type":        "number",
				"description": "Width of crop region (normalized 0..1 or pixels).",
			},
			"height": map[string]any{
				"type":        "number",
				"description": "Height of crop region (normalized 0..1 or pixels).",
			},
			"coordinate_space": map[string]any{
				"type":        "string",
				"enum":        []string{"auto", "normalized", "pixels"},
				"description": "How to interpret region coordinates (default auto: all <=1 treated as normalized, otherwise pixels).",
			},
		},
		"required":             []string{"x", "y", "width", "height"},
		"additionalProperties": false,
	}
}

// checkDirectForegroundGuard enforces sensitive-app auto-pause protection for
// direct WebRTC MCP sessions (Hub mode enforces this server-side on Host).
func (s *Server) checkDirectForegroundGuard(ctx context.Context, sess SessionBackend) *ToolResult {
	if _, isHub := sess.(*HubSession); isHub {
		return nil
	}
	fgBackend, ok := sess.(ForegroundGuardBackend)
	if !ok || !sess.Capabilities().ForegroundGuard {
		return nil
	}
	fg, err := fgBackend.CheckForeground(ctx)
	if err != nil || !fg.Supported || !fg.Sensitive {
		return nil
	}
	app := strings.TrimSpace(fg.App)
	if app == "" {
		app = "Sensitive App"
	}
	reason := fmt.Sprintf("检测到敏感应用（%s），已自动暂停 AI 保护账号安全，请在本地监控页确认后恢复", app)
	s.supervisor.Pause(ctx, reason)
	res := ToolErrorResult(reason)
	return &res
}

// maybeAttachPostCapture optionally waits captureAfterMs after a mutating
// action, grabs a fresh screen frame, updates cached dimensions, and appends
// the JPEG ImageBlock alongside the action JSON so the LLM saves a round-trip.
func (s *Server) maybeAttachPostCapture(ctx context.Context, sess SessionBackend, captureAfterMs int, resultMap map[string]any) ToolResult {
	s.annotateRouteMeta(resultMap, sess)
	if captureAfterMs <= 0 {
		return ToolJSONResult(resultMap)
	}
	if captureAfterMs > maxCaptureAfterMs {
		captureAfterMs = maxCaptureAfterMs
	}
	if err := sleepContext(ctx, time.Duration(captureAfterMs)*time.Millisecond); err != nil {
		return ToolJSONResult(resultMap)
	}
	frame, err := sess.CaptureFrame(ctx, defaultCaptureMaxWidth, "jpeg")
	if err != nil {
		resultMap["post_capture_error"] = s.redactor.Redact(err.Error())
		return ToolJSONResult(resultMap)
	}
	if frame.Captured.IsZero() {
		frame.Captured = time.Now()
	}
	s.updateSessionFrameSize(ctx, sess, frame)
	s.supervisor.SetLatestFrame(frame)
	resultMap["post_capture"] = map[string]any{
		"width":       frame.Width,
		"height":      frame.Height,
		"mime_type":   frame.MimeType,
		"bytes":       len(frame.Data),
		"captured_at": frame.Captured.UTC().Format(time.RFC3339),
	}
	metaBytes, _ := json.MarshalIndent(resultMap, "", "  ")
	return ToolResult{
		Content: []ContentBlock{
			TextBlock(string(metaBytes)),
			ImageBlock(base64.StdEncoding.EncodeToString(frame.Data), frame.MimeType),
		},
	}
}

func (s *Server) toolWaitForChange(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device         string         `json:"device"`
		TimeoutMs      int            `json:"timeout_ms"`
		PollIntervalMs int            `json:"poll_interval_ms"`
		Threshold      float64        `json:"threshold"`
		Region         *CaptureRegion `json:"region"`
		MaxWidth       int            `json:"max_width"`
		Format         string         `json:"format"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}

	timeoutMs := args.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultWaitMs
	}
	if timeoutMs > maxWaitMs {
		timeoutMs = maxWaitMs
	}
	pollMs := args.PollIntervalMs
	if pollMs <= 0 {
		pollMs = defaultWaitPollMs
	}
	if pollMs < 80 {
		pollMs = 80
	}
	if pollMs > 1000 {
		pollMs = 1000
	}
	thresh := args.Threshold
	if thresh <= 0 {
		thresh = defaultWaitThresh
	}
	if thresh < 0.002 {
		thresh = 0.002
	}
	if thresh > 0.5 {
		thresh = 0.5
	}
	maxWidth := clampCaptureWidth(args.MaxWidth)
	format := normalizeCaptureFormat(args.Format)

	opts := WaitForChangeOptions{
		TimeoutMs:      timeoutMs,
		PollIntervalMs: pollMs,
		Threshold:      thresh,
		Region:         args.Region,
		MaxWidth:       maxWidth,
		Format:         format,
	}

	runWait := func(target SessionBackend) (WaitForChangeResult, error) {
		if waiter, ok := target.(WaitForChangeBackend); ok {
			return waiter.WaitForChange(ctx, opts)
		}
		return s.fallbackWaitForChange(ctx, target, opts)
	}

	out, err := runWait(sess)
	if err != nil {
		if directSess, _, _, ok, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "wait_for_change failover failed"
		} else if ok {
			sess = directSess
			out, err = runWait(sess)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "wait_for_change failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}

	if out.Frame.Captured.IsZero() {
		out.Frame.Captured = time.Now()
	}
	s.updateSessionFrameSize(ctx, sess, out.Frame)
	if out.Frame.Crop == nil {
		s.supervisor.SetLatestFrame(out.Frame)
	}

	dev := sess.Device()
	meta := map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"changed":     out.Changed,
		"elapsed_ms":  out.ElapsedMs,
		"diff_ratio":  out.DiffRatio,
		"width":       out.Frame.Width,
		"height":      out.Frame.Height,
		"mime_type":   out.Frame.MimeType,
		"bytes":       len(out.Frame.Data),
		"captured_at": out.Frame.Captured.UTC().Format(time.RFC3339),
	}
	s.annotateRouteMeta(meta, sess)
	if out.Frame.FrameWidth > 0 && out.Frame.FrameHeight > 0 {
		meta["frame_width"] = out.Frame.FrameWidth
		meta["frame_height"] = out.Frame.FrameHeight
	}
	if out.Frame.Crop != nil {
		meta["crop"] = out.Frame.Crop
	}
	metaBytes, _ := json.MarshalIndent(meta, "", "  ")
	return ToolResult{
		Content: []ContentBlock{
			ImageBlock(base64.StdEncoding.EncodeToString(out.Frame.Data), out.Frame.MimeType),
			TextBlock(string(metaBytes)),
		},
	}, fmt.Sprintf("changed=%v elapsed=%dms diff=%.4f", out.Changed, out.ElapsedMs, out.DiffRatio)
}

func (s *Server) fallbackWaitForChange(ctx context.Context, sess SessionBackend, opts WaitForChangeOptions) (WaitForChangeResult, error) {
	captureOnce := func(maxW int, fmtName string) (CapturedFrame, error) {
		if opts.Region != nil {
			if rc, ok := sess.(RegionCaptureBackend); ok {
				return rc.CaptureRegion(ctx, maxW, fmtName, opts.Region)
			}
			full, err := sess.CaptureFrame(ctx, maxCaptureMaxWidth, fmtName)
			if err != nil {
				return CapturedFrame{}, err
			}
			return CropCapturedFrame(full, opts.Region, maxW, fmtName)
		}
		return sess.CaptureFrame(ctx, maxW, fmtName)
	}

	started := time.Now()
	baseline, err := captureOnce(640, "jpeg")
	if err != nil {
		return WaitForChangeResult{}, err
	}

	deadline := started.Add(time.Duration(opts.TimeoutMs) * time.Millisecond)
	changed := false
	var diffRatio float64
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		step := time.Duration(opts.PollIntervalMs) * time.Millisecond
		if rem < step {
			step = rem
		}
		if err := sleepContext(ctx, step); err != nil {
			return WaitForChangeResult{}, err
		}
		cur, err := captureOnce(640, "jpeg")
		if err != nil {
			return WaitForChangeResult{}, err
		}
		if d, dErr := ComputeImageDiffRatio(baseline.Data, cur.Data); dErr == nil {
			diffRatio = d
			if d >= opts.Threshold {
				changed = true
				break
			}
		}
	}

	finalFrame, err := captureOnce(opts.MaxWidth, opts.Format)
	if err != nil {
		return WaitForChangeResult{}, err
	}
	return WaitForChangeResult{
		Frame:     finalFrame,
		Changed:   changed,
		ElapsedMs: time.Since(started).Milliseconds(),
		DiffRatio: diffRatio,
	}, nil
}

func (s *Server) toolListDisplays(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string `json:"device"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	dc, ok := sess.(DisplayControlBackend)
	if !ok {
		return ToolErrorResult("current session backend does not support display listing"), "unsupported"
	}
	res, err := dc.ListDisplays(ctx)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "list_displays failover failed"
		} else if retried {
			sess = directSess
			dc, ok = sess.(DisplayControlBackend)
			if !ok {
				return ToolErrorResult("direct fallback session backend does not support display listing"), "unsupported"
			}
			res, err = dc.ListDisplays(ctx)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "list_displays failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	dev := sess.Device()
	payload := map[string]any{
		"device_id":          dev.ID,
		"device_name":        dev.Name,
		"active":             res.Active,
		"can_switch_display": res.CanSwitchDisplay,
		"displays":           res.Displays,
		"count":              len(res.Displays),
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("displays=%d active=%s", len(res.Displays), res.Active)
}

func (s *Server) toolSwitchDisplay(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device         string `json:"device"`
		Display        string `json:"display"`
		CaptureAfterMs int    `json:"capture_after_ms"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	displayID := strings.TrimSpace(args.Display)
	if displayID == "" {
		return ToolErrorResult("switch_display requires display id from list_displays"), "missing display"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	dc, ok := sess.(DisplayControlBackend)
	if !ok {
		return ToolErrorResult("current session backend does not support display switching"), "unsupported"
	}
	res, err := dc.SwitchDisplay(ctx, displayID)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "switch_display failover failed"
		} else if retried {
			sess = directSess
			dc, ok = sess.(DisplayControlBackend)
			if !ok {
				return ToolErrorResult("direct fallback session backend does not support display switching"), "unsupported"
			}
			res, err = dc.SwitchDisplay(ctx, displayID)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "switch_display failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	resultMap := map[string]any{
		"status":   "ok",
		"display":  res.Display,
		"active":   res.Active,
		"message":  s.redactor.Redact(res.Message),
		"displays": res.Displays,
	}
	return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, resultMap), fmt.Sprintf("display=%s", res.Active)
}

func (s *Server) toolListWindows(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string `json:"device"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	wc, ok := sess.(WindowControlBackend)
	if !ok {
		return ToolErrorResult("current session backend does not support window listing"), "unsupported"
	}
	windows, err := wc.ListWindows(ctx)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "list_windows failover failed"
		} else if retried {
			sess = directSess
			wc, ok = sess.(WindowControlBackend)
			if !ok {
				return ToolErrorResult("direct fallback session backend does not support window listing"), "unsupported"
			}
			windows, err = wc.ListWindows(ctx)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "list_windows failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	if windows == nil {
		windows = []RemoteWindow{}
	}
	dev := sess.Device()
	payload := map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"windows":     windows,
		"count":       len(windows),
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("windows=%d", len(windows))
}

func (s *Server) toolFocusWindow(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device         string `json:"device"`
		WindowID       string `json:"window_id"`
		App            string `json:"app"`
		TitleContains  string `json:"title_contains"`
		CaptureAfterMs int    `json:"capture_after_ms"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	if strings.TrimSpace(args.WindowID) == "" && strings.TrimSpace(args.App) == "" && strings.TrimSpace(args.TitleContains) == "" {
		return ToolErrorResult("focus_window requires at least one of window_id, app, or title_contains"), "missing selector"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
		return *blocked, "blocked by sensitive foreground guard"
	}
	wc, ok := sess.(WindowControlBackend)
	if !ok {
		return ToolErrorResult("current session backend does not support window focusing"), "unsupported"
	}
	req := FocusWindowRequest{
		WindowID:      strings.TrimSpace(args.WindowID),
		App:           strings.TrimSpace(args.App),
		TitleContains: strings.TrimSpace(args.TitleContains),
	}
	win, err := wc.FocusWindow(ctx, req)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "focus_window failover failed"
		} else if retried {
			sess = directSess
			if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
				return *blocked, "blocked by sensitive foreground guard"
			}
			wc, ok = sess.(WindowControlBackend)
			if !ok {
				return ToolErrorResult("direct fallback session backend does not support window focusing"), "unsupported"
			}
			win, err = wc.FocusWindow(ctx, req)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "focus_window failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	resultMap := map[string]any{
		"status": "ok",
		"window": win,
	}
	appSummary := "window"
	if win != nil && win.App != "" {
		appSummary = win.App
	}
	return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, resultMap), "focused " + appSummary
}

func (s *Server) toolListFiles(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string `json:"device"`
		Dir    string `json:"dir"`
		Limit  int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	fl, ok := sess.(FileListBackend)
	if !ok {
		return ToolErrorResult("current session backend does not support remote directory listing"), "unsupported"
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultListFilesN
	}
	if limit > maxListFilesN {
		limit = maxListFilesN
	}
	res, err := fl.ListFiles(ctx, strings.TrimSpace(args.Dir), limit)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "list_files failover failed"
		} else if retried {
			sess = directSess
			fl, ok = sess.(FileListBackend)
			if !ok {
				return ToolErrorResult("direct fallback session backend does not support remote directory listing"), "unsupported"
			}
			res, err = fl.ListFiles(ctx, strings.TrimSpace(args.Dir), limit)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "list_files failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	if res.Entries == nil {
		res.Entries = []RemoteFileEntry{}
	}
	dev := sess.Device()
	payload := map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"dir":         s.redactor.Redact(res.Dir),
		"entries":     res.Entries,
		"count":       len(res.Entries),
		"truncated":   res.Truncated,
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("entries=%d truncated=%v", len(res.Entries), res.Truncated)
}
