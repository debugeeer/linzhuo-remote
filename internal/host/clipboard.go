package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/diag"
	"lanremote/internal/input"
	"lanremote/internal/update"
)

const (
	clipboardMessageLimit = 60 << 10
	maxClipboardChunks    = 256
	maxClipboardSnapshots = 16
)

type clipboardChunkAssembly struct {
	id        string
	anchor    string
	writeOnly bool
	total     int
	next      int
	buf       strings.Builder
}

type writeOnlyClipboardDevice interface {
	ClipboardWrite(ctx context.Context, text string) error
}

type clipboardDevice interface {
	ClipboardAvailable() bool
	ClipboardPaste(ctx context.Context, text string) error
	ClipboardCopy(ctx context.Context) (string, error)
	ClipboardRead(ctx context.Context) (string, error)
}

type fileClipboardDevice interface {
	ClipboardPasteFiles(ctx context.Context, paths []string) error
	ClipboardCopyAny(ctx context.Context) (string, []string, error)
	ClipboardReadFiles(ctx context.Context) ([]string, error)
}

type imageClipboardDevice interface {
	ClipboardReadImage(ctx context.Context) ([]byte, error)
	ClipboardWriteImage(ctx context.Context, pngBytes []byte) error
	ClipboardPasteImage(ctx context.Context, pngBytes []byte) error
}

type seqClipboardDevice interface {
	ClipboardSeq() uint64
	ClipboardSendPaste(ctx context.Context) error
}

type guardedClipboardDevice interface {
	ClipboardPasteIfUnchanged(ctx context.Context, text string, expected uint64) (bool, error)
}

type asyncCopyDevice interface {
	ClipboardBeginCopy(ctx context.Context) (uint64, error)
	ClipboardWaitCopy(ctx context.Context, before uint64) (string, []string, error)
}

type asyncImageCopyDevice interface {
	ClipboardBeginCopy(ctx context.Context) (uint64, error)
	ClipboardWaitCopyWithImage(ctx context.Context, before uint64) (string, []string, []byte, error)
}

type probeClipboardDevice interface {
	ClipboardProbe(ctx context.Context, knownSeq uint64) (seq uint64, text string, files []string, changed bool, err error)
}

type probeImageClipboardDevice interface {
	ClipboardProbeWithImage(ctx context.Context, knownSeq uint64) (seq uint64, text string, files []string, imagePNG []byte, changed bool, err error)
}

type formatSummaryClipboardDevice interface {
	ClipboardFormatSummary(ctx context.Context) string
}

type clipboardResult struct {
	Type          string              `json:"type"`
	ID            string              `json:"id"`
	Seq           *uint64             `json:"seq,omitempty"`
	Text          *string             `json:"text,omitempty"`
	Files         []clipboardFileMeta `json:"files,omitempty"`
	FileBatch     string              `json:"fileBatch,omitempty"`
	FileCount     int                 `json:"fileCount,omitempty"`
	Folders       int                 `json:"folders,omitempty"`
	FileError     bool                `json:"fileError,omitempty"`
	Name          string              `json:"name,omitempty"`
	ImageID       string              `json:"imageId,omitempty"`
	ImageBytes    int                 `json:"imageBytes,omitempty"`
	ClipboardOnly bool                `json:"clipboardOnly,omitempty"`
	Error         string              `json:"error,omitempty"`
	UsedRemote    bool                `json:"usedRemote,omitempty"`
	AnchorValid   bool                `json:"anchorValid,omitempty"`
	Unchanged     bool                `json:"unchanged,omitempty"`
}

func (s *session) recordClipboardSnapshot(id string, seq uint64) {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	if s.clipSnapshots == nil {
		s.clipSnapshots = make(map[string]uint64, maxClipboardSnapshots)
	}
	if _, exists := s.clipSnapshots[id]; !exists {
		s.clipSnapOrder = append(s.clipSnapOrder, id)
		for len(s.clipSnapOrder) > maxClipboardSnapshots {
			oldest := s.clipSnapOrder[0]
			s.clipSnapOrder = s.clipSnapOrder[1:]
			delete(s.clipSnapshots, oldest)
		}
	}
	s.clipSnapshots[id] = seq
}

func (s *session) clipboardChangedSince(id string, current uint64, zeroValid bool) bool {
	if id == "" {
		return false
	}
	s.clipMu.Lock()
	snapSeq, ok := s.clipSnapshots[id]
	s.clipMu.Unlock()
	// An expired focus snapshot is not proof that this desktop still holds
	// the old content. Prefer a native paste to replacing an unknown value.
	// On Windows 0 is a real sequence: nothing was copied since boot.
	if !ok || (!zeroValid && (current == 0 || snapSeq == 0)) {
		return true
	}
	return current != snapSeq
}

// Windows reports clipboard sequence 0 until the first change after boot.
// Other platforms use 0 for "not tracked".
type zeroSeqClipboardDevice interface {
	ClipboardZeroSeqValid() bool
}

func clipboardZeroSeqValid(device any) bool {
	z, ok := device.(zeroSeqClipboardDevice)
	return ok && z.ClipboardZeroSeqValid()
}

// Omit an untracked sequence so viewers keep treating it as unknown.
func clipboardSeqValue(device any, seq uint64) *uint64 {
	if seq == 0 && !clipboardZeroSeqValid(device) {
		return nil
	}
	return &seq
}

func (s *session) cancelClipboardCopy() {
	s.clipMu.Lock()
	stop := s.clipCopyStop
	s.clipCopyStop = nil
	s.clipCopyGeneration++
	s.clipMu.Unlock()
	if stop != nil {
		stop()
	}
}

type clipboardResultChunk struct {
	Type         string `json:"type"`
	ID           string `json:"id"`
	Seq          int    `json:"seq"`
	Total        int    `json:"total"`
	Data         string `json:"data"`
	ClipboardSeq *uint64 `json:"clipboardSeq,omitempty"`
}

func (s *session) sendClipboardResult(channel *webrtc.DataChannel, result clipboardResult) {
	if s.ctx.Err() != nil {
		return
	}
	if result.Text != nil && !utf8.ValidString(*result.Text) {
		result.Text, result.Error = nil, "剪贴板文本含有不完整的 Unicode 字符。"
	}
	// Avoid allocating a multi-MiB escaped copy just to discover it won't fit.
	if result.Text == nil || len(*result.Text) <= clipboardMessageLimit {
		if payload := encodeClipboardResult(result); len(payload) <= clipboardMessageLimit {
			_ = channel.SendText(payload)
			return
		}
	}
	if result.Text != nil && len(result.Files) == 0 && len(*result.Text) <= input.MaxClipboardBytes {
		sendClipboardTextChunks(channel.SendText, result)
		return
	}
	if len(result.Files) > 0 {
		result.Files, result.Error = nil, "文件清单太长，请更新主控端后重试。"
	} else {
		result.Text, result.Error = nil, "文本过长，单次剪贴板传输最多支持 4 MiB。"
	}
	_ = channel.SendText(encodeClipboardResult(result))
}

func sendClipboardTextChunks(send func(string) error, result clipboardResult) {
	frame := clipboardResultChunk{
		Type: "clipboard-result-chunk", ID: result.ID, ClipboardSeq: result.Seq,
		Seq: maxClipboardChunks - 1, Total: maxClipboardChunks,
	}
	// Budget the widest envelope, including the JSON encoder's newline.
	budget := clipboardMessageLimit - len(encodeClipboardResult(frame))
	chunks := splitUTF8Chunks(*result.Text, budget)
	if len(chunks) > maxClipboardChunks {
		result.Text, result.Error = nil, "文本转义后超过 256 片，请分次复制。"
		_ = send(encodeClipboardResult(result))
		return
	}
	frame.Total = len(chunks)
	for i, chunk := range chunks {
		frame.Seq, frame.Data = i, chunk
		if err := send(encodeClipboardResult(frame)); err != nil {
			return
		}
	}
}

// Count JSON string bytes (HTML escaping disabled), never splitting a rune.
func splitUTF8Chunks(text string, maxBytes int) []string {
	var out []string
	start, used := 0, 0
	for i, r := range text {
		n := utf8.RuneLen(r)
		switch {
		case r == '"' || r == '\\' || r == '\b' || r == '\t' || r == '\n' || r == '\f' || r == '\r':
			n = 2
		case r < 0x20 || r == '\u2028' || r == '\u2029':
			n = 6
		}
		if used > 0 && used+n > maxBytes {
			out = append(out, text[start:i])
			start, used = i, 0
		}
		used += n
	}
	return append(out, text[start:])
}

// Pion runs the reliable control channel's callbacks in message order. Keep
// clipboard paste and copy-trigger operations synchronous so subsequent clicks
// and typing cannot pass them, while polling for copy completion asynchronously
// so non-clipboard Ctrl+C (e.g. terminal SIGINT) never stalls remote input.
func (s *session) handleClipboard(channel *webrtc.DataChannel, device clipboardDevice, header controlMessage, raw []byte) bool {
	switch header.Type {
	case "clipboard-snapshot":
		if validClipboardID(header.ID) && s.ctx.Err() == nil && device != nil && device.ClipboardAvailable() {
			if seqDev, ok := device.(seqClipboardDevice); ok {
				s.recordClipboardSnapshot(header.ID, seqDev.ClipboardSeq())
			}
		}
		return true
	case "clipboard-paste-chunk":
		if !validClipboardID(header.ID) || s.ctx.Err() != nil {
			return true
		}
		s.handleClipboardPasteChunk(channel, device, header.ID, raw)
		return true
	case "clipboard-paste", "clipboard-paste-files", "clipboard-paste-image", "clipboard-check-anchor", "clipboard-copy", "clipboard-read", "clipboard-probe":
	default:
		return false
	}
	if !validClipboardID(header.ID) || s.ctx.Err() != nil {
		return true
	}
	if header.Type == "clipboard-copy" && len(raw) <= clipboardMessageLimit && device != nil && device.ClipboardAvailable() {
		if asyncDev, ok := device.(asyncCopyDevice); ok {
			_, hasFiles := device.(fileClipboardDevice)
			_, hasImages := device.(imageClipboardDevice)
			allowFiles := hasFiles && s.host != nil && s.host.options.approvals && s.host.allowFiles()
			allowImages := hasImages && s.host != nil && s.host.options.approvals && s.host.allowFiles()
			s.startAsyncClipboardCopy(channel, asyncDev, allowFiles, allowImages, clipboardOptions(raw), header.ID)
			return true
		}
	}
	result := clipboardResult{Type: "clipboard-result", ID: header.ID}
	if len(raw) > clipboardMessageLimit {
		result.Error = "文本过长，剪贴板消息最多支持 60 KiB。"
	} else if device == nil || !device.ClipboardAvailable() {
		result.Error = "被控设备不支持剪贴板。"
	} else {
		s.runClipboard(device, header.Type, raw, &result)
	}
	s.sendClipboardResult(channel, result)
	return true
}

func (s *session) handleClipboardPasteChunk(channel *webrtc.DataChannel, device clipboardDevice, id string, raw []byte) {
	if len(raw) > clipboardMessageLimit {
		s.sendClipboardResult(channel, clipboardResult{Type: "clipboard-result", ID: id, Error: "剪贴板分片超出单包上限。"})
		return
	}
	var chunk struct {
		Seq       int    `json:"seq"`
		Total     int    `json:"total"`
		Data      string `json:"data"`
		Anchor    string `json:"anchor"`
		WriteOnly bool   `json:"writeOnly,omitempty"`
	}
	if json.Unmarshal(raw, &chunk) != nil || chunk.Total <= 0 || chunk.Total > maxClipboardChunks || chunk.Seq < 0 || chunk.Seq >= chunk.Total {
		s.sendClipboardResult(channel, clipboardResult{Type: "clipboard-result", ID: id, Error: "剪贴板分片参数无效。"})
		return
	}
	s.clipMu.Lock()
	if chunk.Seq == 0 {
		s.clipIncoming = &clipboardChunkAssembly{id: id, anchor: chunk.Anchor, writeOnly: chunk.WriteOnly, total: chunk.Total}
	}
	asm := s.clipIncoming
	if asm == nil || asm.id != id || asm.total != chunk.Total || asm.next != chunk.Seq {
		s.clipIncoming = nil
		s.clipMu.Unlock()
		s.sendClipboardResult(channel, clipboardResult{Type: "clipboard-result", ID: id, Error: "剪贴板分片顺序异常，请重试。"})
		return
	}
	if asm.buf.Len()+len(chunk.Data) > input.MaxClipboardBytes {
		s.clipIncoming = nil
		s.clipMu.Unlock()
		s.sendClipboardResult(channel, clipboardResult{Type: "clipboard-result", ID: id, Error: "文本过长，单次剪贴板传输最多支持 4 MiB。"})
		return
	}
	asm.buf.WriteString(chunk.Data)
	asm.next++
	done := asm.next == asm.total
	var fullText, anchor string
	var writeOnly bool
	if done {
		fullText = asm.buf.String()
		anchor = asm.anchor
		writeOnly = asm.writeOnly
		s.clipIncoming = nil
	}
	s.clipMu.Unlock()
	if !done {
		return
	}
	result := clipboardResult{Type: "clipboard-result", ID: id}
	if device == nil || !device.ClipboardAvailable() {
		result.Error = "被控设备不支持剪贴板。"
	} else {
		assembled, _ := json.Marshal(struct {
			Text      string `json:"text"`
			Anchor    string `json:"anchor,omitempty"`
			WriteOnly bool   `json:"writeOnly,omitempty"`
		}{Text: fullText, Anchor: anchor, WriteOnly: writeOnly})
		s.runClipboard(device, "clipboard-paste", assembled, &result)
	}
	s.sendClipboardResult(channel, result)
}

type clipboardCopyOptions struct {
	FileBatches bool `json:"fileBatches"`
	Folders     bool `json:"folders"`
	Images      bool `json:"images"`
}

func clipboardOptions(raw []byte) clipboardCopyOptions {
	var opts clipboardCopyOptions
	if json.Unmarshal(raw, &opts) != nil {
		return clipboardCopyOptions{}
	}
	return opts
}

func (s *session) setCopiedFiles(ctx context.Context, result *clipboardResult, files []string, opts clipboardCopyOptions, generation uint64) bool {
	batch, err := prepareClipboardCopy(ctx, files, opts.FileBatches && opts.Folders)
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	if ctx.Err() != nil || (generation != 0 && s.clipCopyGeneration != generation) {
		return false
	}
	if err != nil {
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[clipboard] 远端文件剪贴板校验失败 (count=%d): %v", len(files), err)
		}
		result.Error, result.FileError = err.Error(), true
		return true
	}
	s.clipFiles.setCopied(batch)
	if s.host != nil && s.host.logger != nil {
		s.host.logger.Printf("[clipboard] 远端文件剪贴板已准备批次 count=%d folders=%d", len(batch.manifest), batch.folders)
	}
	if opts.FileBatches {
		result.FileBatch, result.FileCount = batch.id, len(batch.manifest)
		result.Folders = batch.folders
		result.Name = batch.manifest[0].Name
	} else {
		result.Files = batch.manifest
	}
	return true
}

func (s *session) setCopiedImage(ctx context.Context, result *clipboardResult, imagePNG []byte, generation uint64) bool {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	if ctx.Err() != nil || (generation != 0 && s.clipCopyGeneration != generation) {
		return false
	}
	id, n := s.clipImages.setCopied(imagePNG)
	if id == "" {
		return false
	}
	if s.host != nil && s.host.logger != nil {
		s.host.logger.Printf("[clipboard] 远端截图剪贴板已准备 bytes=%d", n)
	}
	result.ImageID = id
	result.ImageBytes = n
	return true
}

func (s *session) startAsyncClipboardCopy(channel *webrtc.DataChannel, device asyncCopyDevice, allowFiles, allowImages bool, opts clipboardCopyOptions, id string) {
	s.eventMu.Lock()
	if s.ctx.Err() != nil {
		s.eventMu.Unlock()
		return
	}
	s.cancelClipboardCopy()
	beginCtx, beginCancel := context.WithTimeout(s.ctx, 1500*time.Millisecond)
	before, err := device.ClipboardBeginCopy(beginCtx)
	beginCancel()
	if err != nil {
		s.eventMu.Unlock()
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[clipboard] 远端 clipboard-copy 失败: %v", err)
		}
		result := clipboardResult{Type: "clipboard-result", ID: id}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Error = "等待剪贴板操作超时，请重试。"
		} else if errors.Is(err, context.Canceled) {
			result.Error = "剪贴板操作已取消。"
		} else {
			result.Error = err.Error()
		}
		s.sendClipboardResult(channel, result)
		return
	}
	copyCtx, copyCancel := context.WithCancel(s.ctx)
	waitFor := 1500 * time.Millisecond
	if allowFiles && opts.FileBatches {
		waitFor = 8 * time.Second
	}
	waitCtx, waitCancel := context.WithTimeout(copyCtx, waitFor)
	s.clipMu.Lock()
	s.clipCopyStop = copyCancel
	generation := s.clipCopyGeneration
	s.clipMu.Unlock()
	s.eventMu.Unlock()

	go func() {
		defer copyCancel()
		var (
			text     string
			files    []string
			imagePNG []byte
			waitErr  error
		)
		if allowImages && opts.Images {
			if imgAsync, ok := device.(asyncImageCopyDevice); ok {
				text, files, imagePNG, waitErr = imgAsync.ClipboardWaitCopyWithImage(waitCtx, before)
			} else {
				text, files, waitErr = device.ClipboardWaitCopy(waitCtx, before)
			}
		} else {
			text, files, waitErr = device.ClipboardWaitCopy(waitCtx, before)
		}
		waitCancel()
		if !allowFiles {
			files = nil
		}
		if !allowImages || !opts.Images {
			imagePNG = nil
		}
		if copyCtx.Err() != nil {
			return
		}
		result := clipboardResult{Type: "clipboard-result", ID: id}
		if waitErr != nil {
			if errors.Is(waitErr, context.Canceled) {
				return
			}
			if errors.Is(waitErr, input.ErrClipboardUnchanged) || errors.Is(waitErr, context.DeadlineExceeded) {
				var after uint64
				if seqDev, ok := device.(seqClipboardDevice); ok {
					after = seqDev.ClipboardSeq()
				}
				if s.host != nil && s.host.logger != nil {
					s.host.logger.Printf("[clipboard] 远端 clipboard-copy 未检测到剪贴板变化 (before=%d after=%d)", before, after)
				}
				result.Seq = clipboardSeqValue(device, after)
				result.Unchanged = true
				s.sendClipboardResult(channel, result)
				return
			}
			if s.host != nil && s.host.logger != nil {
				s.host.logger.Printf("[clipboard] 远端 clipboard-copy 等待结果失败: %v", waitErr)
			}
			result.Error = waitErr.Error()
			s.sendClipboardResult(channel, result)
			return
		}
		var copiedSeq uint64
		if seqDev, ok := device.(seqClipboardDevice); ok {
			copiedSeq = seqDev.ClipboardSeq()
			result.Seq = clipboardSeqValue(device, copiedSeq)
		}
		if len(files) > 0 {
			if s.setCopiedFiles(copyCtx, &result, files, opts, generation) {
				s.sendClipboardResult(channel, result)
			}
			return
		}
		if len(imagePNG) > 0 {
			if s.setCopiedImage(copyCtx, &result, imagePNG, generation) {
				s.sendClipboardResult(channel, result)
			}
			return
		}
		if text == "" && s.host != nil && s.host.logger != nil {
			formats := "unknown"
			if fmtDev, ok := device.(formatSummaryClipboardDevice); ok {
				fmtCtx, fmtCancel := context.WithTimeout(copyCtx, 500*time.Millisecond)
				formats = fmtDev.ClipboardFormatSummary(fmtCtx)
				fmtCancel()
			}
			s.host.logger.Printf("[clipboard] 远端 clipboard-copy 剪贴板已变化但无文件、图片或文本 (before=%d after=%d allowFiles=%v formats=%s)", before, copiedSeq, allowFiles, formats)
		}
		result.Text = &text
		s.sendClipboardResult(channel, result)
	}()
}

func encodeClipboardResult(result any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(result)
	return buffer.String()
}

func (s *session) runClipboard(device clipboardDevice, action string, raw []byte, result *clipboardResult) {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	timeout := 2 * time.Second
	if action == "clipboard-paste-files" {
		timeout = 25 * time.Second
	} else if action == "clipboard-paste-image" {
		timeout = 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	var err error
	var text string
	var files []string
	fileDev, hasFiles := device.(fileClipboardDevice)
	imgDev, hasImages := device.(imageClipboardDevice)
	seqDev, hasSeq := device.(seqClipboardDevice)
	allowFiles := hasFiles && s.host != nil && s.host.options.approvals && s.host.allowFiles()
	allowImages := hasImages && s.host != nil && s.host.options.approvals && s.host.allowFiles()
	zeroValid := clipboardZeroSeqValid(device)

	switch action {
	case "clipboard-check-anchor":
		s.cancelClipboardCopy()
		var request struct {
			Anchor string `json:"anchor"`
		}
		_ = json.Unmarshal(raw, &request)
		if hasSeq && request.Anchor != "" && s.clipboardChangedSince(request.Anchor, seqDev.ClipboardSeq(), zeroValid) {
			err = seqDev.ClipboardSendPaste(ctx)
			if err == nil {
				result.UsedRemote = true
			}
		} else {
			result.AnchorValid = true
		}
	case "clipboard-paste":
		if strings.HasPrefix(update.BuildID, "trial-") {
			defer func() { diag.CountTextPaste(result.UsedRemote, err != nil || result.Error != "") }()
		}
		s.cancelClipboardCopy()
		var request struct {
			Text      *string `json:"text"`
			Anchor    string  `json:"anchor"`
			WriteOnly bool    `json:"writeOnly"`
		}
		if json.Unmarshal(raw, &request) != nil || request.Text == nil {
			result.Error = "请选择要粘贴的文本。"
			return
		}
		if request.WriteOnly {
			if writer, ok := device.(writeOnlyClipboardDevice); ok {
				err = writer.ClipboardWrite(ctx, *request.Text)
				if err == nil && hasSeq {
					result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
				}
				break
			}
			result.Error = "被控设备不支持仅写入剪贴板。"
			return
		}
		if request.Anchor != "" {
			if !hasSeq {
				result.Error = "无法确认本机剪贴板状态，已取消跨设备写入"
				return
			}
			current := seqDev.ClipboardSeq()
			if s.clipboardChangedSince(request.Anchor, current, zeroValid) {
				err = seqDev.ClipboardSendPaste(ctx)
				result.UsedRemote = err == nil
				break
			}
			if guarded, ok := device.(guardedClipboardDevice); ok {
				// An IME can still finish dictation between the check above
				// and acquiring the system clipboard for writing.
				result.UsedRemote, err = guarded.ClipboardPasteIfUnchanged(ctx, *request.Text, current)
				if err == nil && !result.UsedRemote {
					result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
				}
				break
			}
		}
		err = device.ClipboardPaste(ctx, *request.Text)
		if err == nil && hasSeq {
			result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
		}
	case "clipboard-paste-files":
		s.cancelClipboardCopy()
		if !allowFiles {
			result.Error = "被控设备不支持剪贴板粘贴文件。"
			return
		}
		var request struct {
			Files         []string `json:"files"`
			FileBatch     string   `json:"fileBatch"`
			FileCount     int      `json:"fileCount"`
			ClipboardOnly bool     `json:"clipboardOnly"`
			Anchor        string   `json:"anchor"`
		}
		if json.Unmarshal(raw, &request) != nil || request.FileCount < 0 {
			result.Error = "没有可粘贴的文件。"
			return
		}
		if request.FileBatch == "" && len(request.Files) == 0 ||
			request.FileBatch != "" && (!validClipboardID(request.FileBatch) || len(request.Files) > 0) {
			result.Error = "剪贴板文件批次无效。"
			return
		}
		if hasSeq && request.Anchor != "" && s.clipboardChangedSince(request.Anchor, seqDev.ClipboardSeq(), zeroValid) {
			if request.FileBatch != "" {
				s.clipFiles.discardPastedBatch(request.FileBatch)
			}
			if request.FileBatch != "" || request.ClipboardOnly {
				result.Error = "对方剪贴板已变化，本次传输未粘贴，请重新复制"
				return
			}
			err = seqDev.ClipboardSendPaste(ctx)
			if err == nil {
				result.UsedRemote = true
			}
			break
		}
		var paths []string
		var resolveErr error
		if request.FileBatch != "" {
			paths, resolveErr = s.clipFiles.takePastedBatch(request.FileBatch, request.FileCount)
		} else {
			paths, resolveErr = s.clipFiles.resolvePasted(request.Files)
		}
		if resolveErr != nil {
			result.Error = resolveErr.Error()
			return
		}
		// If input moved focus during a background upload, never inject
		// a paste into the newly focused window.
		if request.ClipboardOnly {
			writer, ok := device.(interface {
				ClipboardWriteFiles(context.Context, []string) error
			})
			if !ok {
				result.Error = "对方设备不支持写入文件剪贴板，请更新邻桌"
				return
			}
			err = writer.ClipboardWriteFiles(ctx, paths)
			result.ClipboardOnly = err == nil
		} else {
			err = fileDev.ClipboardPasteFiles(ctx, paths)
		}
		if err == nil && hasSeq {
			result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
		}
	case "clipboard-paste-image":
		s.cancelClipboardCopy()
		if !allowImages {
			result.Error = "被控设备不支持粘贴截图图片。"
			return
		}
		var request struct {
			ImageID       string `json:"imageId"`
			ClipboardOnly bool   `json:"clipboardOnly"`
			Anchor        string `json:"anchor"`
		}
		if json.Unmarshal(raw, &request) != nil || !validClipboardID(request.ImageID) {
			result.Error = "没有可粘贴的截图。"
			return
		}
		if hasSeq && request.Anchor != "" && s.clipboardChangedSince(request.Anchor, seqDev.ClipboardSeq(), zeroValid) {
			s.clipImages.takePasted(request.ImageID)
			if request.ClipboardOnly {
				result.Error = "对方剪贴板已变化，本次截图未粘贴，请重新截图"
				return
			}
			err = seqDev.ClipboardSendPaste(ctx)
			if err == nil {
				result.UsedRemote = true
			}
			break
		}
		pngBytes, ok := s.clipImages.takePasted(request.ImageID)
		if !ok || len(pngBytes) == 0 {
			result.Error = "待粘贴的截图已失效，请重新粘贴。"
			return
		}
		if request.ClipboardOnly {
			err = imgDev.ClipboardWriteImage(ctx, pngBytes)
			result.ClipboardOnly = err == nil
		} else {
			err = imgDev.ClipboardPasteImage(ctx, pngBytes)
		}
		if err == nil && hasSeq {
			result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
		}
	case "clipboard-copy":
		s.cancelClipboardCopy()
		if allowFiles {
			text, files, err = fileDev.ClipboardCopyAny(ctx)
		} else {
			text, err = device.ClipboardCopy(ctx)
		}
	case "clipboard-probe":
		var request struct {
			KnownSeq    uint64 `json:"knownSeq,omitempty"`
			SeqOnly     bool   `json:"seqOnly,omitempty"`
			FileBatches bool   `json:"fileBatches,omitempty"`
			Folders     bool   `json:"folders,omitempty"`
			Images      bool   `json:"images,omitempty"`
		}
		_ = json.Unmarshal(raw, &request)
		if request.SeqOnly {
			if hasSeq {
				result.Seq = clipboardSeqValue(device, seqDev.ClipboardSeq())
			}
			result.Unchanged = true
			return
		}
		var (
			seq     uint64
			pText   string
			pFiles  []string
			pImage  []byte
			changed bool
			pErr    error
		)
		if allowImages && request.Images {
			if imgProbe, ok := device.(probeImageClipboardDevice); ok {
				seq, pText, pFiles, pImage, changed, pErr = imgProbe.ClipboardProbeWithImage(ctx, request.KnownSeq)
			} else if probeDev, ok := device.(probeClipboardDevice); ok {
				seq, pText, pFiles, changed, pErr = probeDev.ClipboardProbe(ctx, request.KnownSeq)
			} else {
				result.Unchanged = true
				return
			}
		} else {
			probeDev, ok := device.(probeClipboardDevice)
			if !ok {
				result.Unchanged = true
				return
			}
			seq, pText, pFiles, changed, pErr = probeDev.ClipboardProbe(ctx, request.KnownSeq)
		}
		result.Seq = clipboardSeqValue(device, seq)
		if pErr != nil {
			if s.host != nil && s.host.logger != nil {
				s.host.logger.Printf("[clipboard] 远端 clipboard-probe 读取失败 (known=%d cur=%d): %v", request.KnownSeq, seq, pErr)
			}
			result.Unchanged = true
			return
		}
		if !changed {
			if seq != 0 && request.KnownSeq != 0 && seq != request.KnownSeq && s.host != nil && s.host.logger != nil {
				formats := "unknown"
				if fmtDev, ok := device.(formatSummaryClipboardDevice); ok {
					formats = fmtDev.ClipboardFormatSummary(ctx)
				}
				s.host.logger.Printf("[clipboard] 远端 clipboard-probe 剪贴板已变化但无文件、图片或文本 (known=%d cur=%d formats=%s)", request.KnownSeq, seq, formats)
			}
			result.Unchanged = true
			return
		}
		if allowFiles && len(pFiles) > 0 {
			s.setCopiedFiles(ctx, result, pFiles, clipboardCopyOptions{
				FileBatches: request.FileBatches,
				Folders:     request.Folders,
			}, 0)
			return
		}
		if allowImages && request.Images && len(pImage) > 0 {
			s.setCopiedImage(ctx, result, pImage, 0)
			return
		}
		if pText != "" {
			result.Text = &pText
			return
		}
		result.Unchanged = true
		return
	case "clipboard-read":
		if allowFiles {
			files, err = fileDev.ClipboardReadFiles(ctx)
			if err == nil && len(files) == 0 {
				text, err = device.ClipboardRead(ctx)
			}
		} else {
			text, err = device.ClipboardRead(ctx)
		}
	}
	if err != nil {
		if errors.Is(err, input.ErrClipboardUnchanged) {
			result.Unchanged = true
			return
		}
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[clipboard] 远端 %s 失败: %v", action, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Error = "等待剪贴板操作超时，请重试。"
		} else if errors.Is(err, context.Canceled) {
			result.Error = "剪贴板操作已取消。"
		} else {
			result.Error = err.Error()
		}
		return
	}
	if len(files) > 0 {
		s.setCopiedFiles(s.ctx, result, files, clipboardOptions(raw), 0)
		return
	}
	if action != "clipboard-paste" && action != "clipboard-paste-files" && action != "clipboard-paste-image" && action != "clipboard-check-anchor" {
		result.Text = &text
	}
}

func validClipboardID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, character := range id {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '-' || character == '_' || character == '.') {
			return false
		}
	}
	return true
}
