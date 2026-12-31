package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	defaultGroupMaxDevices = 16
	hardCapGroupMaxDevices = 32
	groupMaxConcurrency    = 4
)

type groupTargetDevice struct {
	ID    string
	Name  string
	Group string
}

type groupActionDeviceResult struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Group      string `json:"group,omitempty"`
	OK         bool   `json:"ok"`
	Data       any    `json:"data,omitempty"`
	Error      string `json:"error,omitempty"`
	ImageCount int    `json:"image_count,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

func isGroupActionReadOnly(action string) bool {
	switch action {
	case "capture_screen", "list_windows", "list_files", "list_displays", "clipboard_read", "disconnect":
		return true
	default:
		return false
	}
}

func isGroupActionMutating(action string) bool {
	switch action {
	case "keyboard_action", "mouse_action", "clipboard_write", "focus_window", "send_file":
		return true
	default:
		return false
	}
}

func isSupportedGroupAction(action string) bool {
	return isGroupActionReadOnly(action) || isGroupActionMutating(action)
}

func (s *Server) toolGroupAction(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Group           string         `json:"group"`
		Devices         []string       `json:"devices"`
		Action          string         `json:"action"`
		Params          map[string]any `json:"params"`
		Mode            string         `json:"mode"`
		ContinueOnError *bool          `json:"continue_on_error"`
		OnlineOnly      *bool          `json:"online_only"`
		MaxDevices      int            `json:"max_devices"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}

	groupName := strings.TrimSpace(args.Group)
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if !isSupportedGroupAction(action) {
		return ToolErrorResult(fmt.Sprintf("unsupported group_action action %q", args.Action)), "unsupported action"
	}
	if groupName == "" && len(args.Devices) == 0 {
		return ToolErrorResult("group_action requires either group or a non-empty devices array"), "missing target"
	}
	if groupName != "" && len(args.Devices) > 0 {
		return ToolErrorResult("group_action accepts either group or devices, not both at once"), "ambiguous target"
	}

	// Enforce --read-only and local human pause gates for mutating group actions.
	if isGroupActionMutating(action) {
		if s.supervisor.IsReadOnly() {
			return ToolErrorResult(fmt.Sprintf("blocked: server is running in --read-only mode; group_action %q is disabled (read-only actions only)", action)), "blocked by read-only"
		}
		if paused, reason := s.supervisor.IsPaused(); paused {
			return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s); group_action %q is blocked until resumed (%s)", reason, action, s.supervisor.URL())), "blocked by human pause"
		}
	}

	mode := strings.ToLower(strings.TrimSpace(args.Mode))
	if mode == "" {
		mode = "parallel"
	}
	if mode != "parallel" && mode != "sequential" {
		return ToolErrorResult("group_action mode must be \"parallel\" or \"sequential\""), "invalid mode"
	}
	if s.hub == nil {
		// Direct mode dials one peer at a time.
		mode = "sequential"
	}

	continueOnError := true
	if args.ContinueOnError != nil {
		continueOnError = *args.ContinueOnError
	}
	onlineOnly := true
	if args.OnlineOnly != nil {
		onlineOnly = *args.OnlineOnly
	}
	maxDevices := args.MaxDevices
	if maxDevices <= 0 {
		maxDevices = defaultGroupMaxDevices
	}
	if maxDevices > hardCapGroupMaxDevices {
		maxDevices = hardCapGroupMaxDevices
	}

	targets, skippedOffline, hubReadOnly, usedDirectFallback, resolveErr := s.resolveGroupTargets(ctx, groupName, args.Devices, onlineOnly, maxDevices)
	if resolveErr != nil {
		return ToolErrorResult(s.redactor.Redact(resolveErr.Error())), "resolve group targets failed"
	}
	if usedDirectFallback {
		// Direct fallback dials one trusted peer at a time.
		mode = "sequential"
	}
	if hubReadOnly && isGroupActionMutating(action) {
		return ToolErrorResult(fmt.Sprintf("blocked: Host Hub is running in read-only mode; group_action %q is disabled", action)), "blocked by hub read-only"
	}
	if len(targets) == 0 {
		if groupName != "" {
			return ToolErrorResult(fmt.Sprintf("no eligible online authorized devices found in group %q (skipped_offline=%d)", groupName, skippedOffline)), "empty group"
		}
		return ToolErrorResult("no eligible authorized devices matched the requested list"), "no targets"
	}

	type perDeviceOutcome struct {
		result groupActionDeviceResult
		images []ContentBlock
	}
	outcomes := make([]perDeviceOutcome, len(targets))

	runOne := func(idx int, target groupTargetDevice) perDeviceOutcome {
		started := time.Now()
		res := s.dispatchGroupSubAction(ctx, action, target.ID, args.Params)
		rec := groupActionDeviceResult{
			DeviceID:   target.ID,
			DeviceName: target.Name,
			Group:      target.Group,
			OK:         !res.IsError,
			DurationMs: time.Since(started).Milliseconds(),
		}
		var imgs []ContentBlock
		var texts []string
		for _, block := range res.Content {
			switch block.Type {
			case "image":
				imgs = append(imgs, block)
			case "text":
				if strings.TrimSpace(block.Text) != "" {
					texts = append(texts, block.Text)
				}
			}
		}
		rec.ImageCount = len(imgs)
		joined := strings.TrimSpace(strings.Join(texts, "\n"))
		if res.IsError {
			if joined == "" {
				joined = "action failed"
			}
			rec.Error = s.redactor.Redact(joined)
		} else if joined != "" {
			var parsed any
			if json.Unmarshal([]byte(joined), &parsed) == nil {
				rec.Data = parsed
			} else {
				rec.Data = s.redactor.Redact(joined)
			}
		}
		return perDeviceOutcome{result: rec, images: imgs}
	}

	executed := 0
	if mode == "sequential" {
		for i, target := range targets {
			if ctx.Err() != nil {
				outcomes[i] = perDeviceOutcome{
					result: groupActionDeviceResult{
						DeviceID:   target.ID,
						DeviceName: target.Name,
						Group:      target.Group,
						OK:         false,
						Error:      ctx.Err().Error(),
					},
				}
				executed++
				break
			}
			outcomes[i] = runOne(i, target)
			executed++
			if !outcomes[i].result.OK && !continueOnError {
				break
			}
		}
	} else {
		sem := make(chan struct{}, groupMaxConcurrency)
		var wg sync.WaitGroup
		for i, target := range targets {
			wg.Add(1)
			go func(idx int, t groupTargetDevice) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outcomes[idx] = runOne(idx, t)
			}(i, target)
		}
		wg.Wait()
		executed = len(targets)
	}

	results := make([]groupActionDeviceResult, 0, executed)
	succeeded := 0
	failed := 0
	var extraBlocks []ContentBlock
	for i := 0; i < executed; i++ {
		o := outcomes[i]
		results = append(results, o.result)
		if o.result.OK {
			succeeded++
		} else {
			failed++
		}
		for imgIdx, img := range o.images {
			label := fmt.Sprintf("[%s (%s)] image %d/%d", o.result.DeviceName, o.result.DeviceID, imgIdx+1, len(o.images))
			extraBlocks = append(extraBlocks, TextBlock(label), img)
		}
	}

	summaryMap := map[string]any{
		"action":          action,
		"mode":            mode,
		"total":           len(targets),
		"executed":        executed,
		"succeeded":       succeeded,
		"failed":          failed,
		"skipped_offline": skippedOffline,
		"results":         results,
	}
	if groupName != "" {
		summaryMap["group"] = groupName
	}
	if s.hub != nil {
		if usedDirectFallback {
			summaryMap["route"] = RouteDirectFallback
			summaryMap["hub_status"] = HubStatusOffline
		} else {
			route, hubStatus, _, _ := s.router.StatusSnapshot()
			summaryMap["route"] = route
			summaryMap["hub_status"] = hubStatus
		}
	}

	metaBytes, _ := json.MarshalIndent(summaryMap, "", "  ")
	blocks := make([]ContentBlock, 0, 1+len(extraBlocks))
	blocks = append(blocks, TextBlock(string(metaBytes)))
	blocks = append(blocks, extraBlocks...)

	return ToolResult{
		Content: blocks,
		IsError: succeeded == 0 && failed > 0,
	}, fmt.Sprintf("group=%q action=%s mode=%s ok=%d fail=%d", groupName, action, mode, succeeded, failed)
}

func (s *Server) resolveGroupTargets(ctx context.Context, groupName string, explicit []string, onlineOnly bool, maxDevices int) ([]groupTargetDevice, int, bool, bool, error) {
	if s.hub != nil {
		tryHub := s.router.ShouldTryHub()
		if tryHub {
			resp, err := s.hub.ListDevices(ctx)
			if err == nil {
				s.router.RecordHubSuccess()
				allowed := make([]HubDevice, 0, len(resp.Devices))
				for _, dev := range resp.Devices {
					if !matchAllowlist(s.allowDevices, dev.ID, dev.Name, dev.Address) {
						continue
					}
					dev.ID = safeHubDeviceID(dev.ID)
					allowed = append(allowed, dev)
				}

				var targets []groupTargetDevice
				seen := make(map[string]struct{})
				skippedOffline := 0

				if groupName != "" {
					for _, dev := range allowed {
						if !strings.EqualFold(strings.TrimSpace(dev.Group), groupName) {
							continue
						}
						if onlineOnly && strings.EqualFold(strings.TrimSpace(dev.State), "offline") {
							skippedOffline++
							continue
						}
						if _, dup := seen[dev.ID]; dup {
							continue
						}
						seen[dev.ID] = struct{}{}
						targets = append(targets, groupTargetDevice{
							ID:    dev.ID,
							Name:  dev.Name,
							Group: dev.Group,
						})
						if len(targets) >= maxDevices {
							break
						}
					}
					return targets, skippedOffline, resp.ReadOnly, false, nil
				}

				for _, rawSel := range explicit {
					sel := strings.TrimSpace(rawSel)
					if sel == "" {
						continue
					}
					lower := strings.ToLower(sel)
					if strings.Contains(lower, "lanremote://") || strings.Contains(lower, "linzhuo-hub://") || strings.Contains(lower, "token=") {
						return nil, 0, resp.ReadOnly, false, fmt.Errorf("raw pairing links and tokens are not accepted in devices: %q", sel)
					}
					matched, ok, ambiguous := findMatchingHubDevice(allowed, lower)
					if len(ambiguous) > 1 {
						return nil, 0, resp.ReadOnly, false, fmt.Errorf("ambiguous device selector %q in devices list", sel)
					}
					if !ok {
						return nil, 0, resp.ReadOnly, false, fmt.Errorf("device %q not found or not permitted on Hub", sel)
					}
					if _, dup := seen[matched.ID]; dup {
						continue
					}
					seen[matched.ID] = struct{}{}
					targets = append(targets, groupTargetDevice{
						ID:    matched.ID,
						Name:  matched.Name,
						Group: matched.Group,
					})
					if len(targets) >= maxDevices {
						break
					}
				}
				return targets, 0, resp.ReadOnly, false, nil
			}
			if !s.router.RecordHubFailure(err, s.redactor) {
				return nil, 0, false, false, err
			}
		}

		// Hub offline -> direct trusted-circle fallback for explicit device lists.
		if groupName != "" {
			return nil, 0, false, true, fmt.Errorf("Host AI Hub is offline; group %q requires Hub mode (device groups are managed by Host Hub); pass an explicit devices array of locally paired trusted-circle devices instead", groupName)
		}
		var targets []groupTargetDevice
		seen := make(map[string]struct{})
		for _, rawSel := range explicit {
			sel := strings.TrimSpace(rawSel)
			if sel == "" {
				continue
			}
			resolved, err := s.resolver.ResolveTrustedForConnect(ctx, sel)
			if err != nil {
				return nil, 0, false, true, err
			}
			id := resolved.Public.ID
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			targets = append(targets, groupTargetDevice{
				ID:   id,
				Name: resolved.Public.Name,
			})
			if len(targets) >= maxDevices {
				break
			}
		}
		return targets, 0, false, true, nil
	}

	// Direct mode (non-Hub): group names live in the desktop Hub device library.
	if groupName != "" {
		return nil, 0, false, false, fmt.Errorf("group %q requires Hub mode (device groups are managed in the Linzhuo desktop device library); in direct mode pass explicit devices array instead", groupName)
	}

	var targets []groupTargetDevice
	seen := make(map[string]struct{})
	for _, rawSel := range explicit {
		sel := strings.TrimSpace(rawSel)
		if sel == "" {
			continue
		}
		resolved, err := s.resolver.ResolveForConnect(ctx, sel)
		if err != nil {
			return nil, 0, false, false, err
		}
		id := resolved.Public.ID
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		targets = append(targets, groupTargetDevice{
			ID:   id,
			Name: resolved.Public.Name,
		})
		if len(targets) >= maxDevices {
			break
		}
	}
	return targets, 0, false, false, nil
}

func (s *Server) dispatchGroupSubAction(ctx context.Context, action, deviceID string, baseParams map[string]any) ToolResult {
	merged := make(map[string]any, len(baseParams)+1)
	for k, v := range baseParams {
		if k == "device" {
			continue
		}
		merged[k] = v
	}
	merged["device"] = deviceID
	raw, err := json.Marshal(merged)
	if err != nil {
		return ToolErrorResult("failed to encode action params")
	}

	var res ToolResult
	switch action {
	case "capture_screen":
		res, _ = s.toolCaptureScreen(ctx, raw)
	case "list_windows":
		res, _ = s.toolListWindows(ctx, raw)
	case "list_files":
		res, _ = s.toolListFiles(ctx, raw)
	case "list_displays":
		res, _ = s.toolListDisplays(ctx, raw)
	case "clipboard_read":
		res, _ = s.toolClipboardRead(ctx, raw)
	case "keyboard_action":
		res, _ = s.toolKeyboardAction(ctx, raw)
	case "mouse_action":
		res, _ = s.toolMouseAction(ctx, raw)
	case "clipboard_write":
		res, _ = s.toolClipboardWrite(ctx, raw)
	case "focus_window":
		res, _ = s.toolFocusWindow(ctx, raw)
	case "send_file":
		res, _ = s.toolSendFile(ctx, raw)
	case "disconnect":
		res, _ = s.toolDisconnectDevice(ctx, raw)
	default:
		res = ToolErrorResult("unsupported group action " + action)
	}
	return res
}
