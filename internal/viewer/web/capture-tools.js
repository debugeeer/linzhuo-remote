// Remote HUD one-click high-DPI screenshot, local MediaRecorder screen recording,
// and temporary ephemeral annotation overlay — zero backend overhead.

export const RECORDER_MIME_CANDIDATES = Object.freeze([
  "video/mp4;codecs=avc1",
  "video/webm;codecs=vp9,opus",
  "video/webm;codecs=vp8,opus",
  "video/webm",
]);

export const ANNOTATION_TOOLS = Object.freeze(["pen", "arrow", "rect"]);
export const ANNOTATION_COLORS = Object.freeze(["#ff3b30", "#ffcc00", "#38bdf8"]);
export const STROKE_HOLD_MS = 4000;
export const STROKE_FADE_MS = 1200;

const SAFE_NAME_RE = /[^A-Za-z0-9\u4e00-\u9fff\u3400-\u4dbf_-]+/g;

export function sanitizeCaptureName(rawName) {
  const cleaned = String(rawName ?? "")
    .trim()
    .replace(SAFE_NAME_RE, "-")
    .replace(/-+/g, "-")
    .replace(/^[-_]+|[-_]+$/g, "");
  if (!cleaned) {
    return "remote";
  }
  const clipped = cleaned.slice(0, 48).replace(/[-_]+$/g, "");
  return clipped || "remote";
}

export function extensionForMimeType(mimeType) {
  const lower = String(mimeType ?? "").trim().toLowerCase();
  if (lower.includes("mp4")) {
    return "mp4";
  }
  if (lower.includes("png")) {
    return "png";
  }
  return "webm";
}

export function buildCaptureFilename(deviceName, ext = "png", date = new Date()) {
  const safeName = sanitizeCaptureName(deviceName);
  const safeExt = String(ext ?? "")
    .trim()
    .replace(/^\.+/, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "") || "png";
  let when = date instanceof Date ? date : new Date(date);
  if (Number.isNaN(when.getTime())) {
    when = new Date();
  }
  const pad2 = (n) => String(n).padStart(2, "0");
  const stamp = [
    String(when.getFullYear()).padStart(4, "0"),
    pad2(when.getMonth() + 1),
    pad2(when.getDate()),
    "-",
    pad2(when.getHours()),
    pad2(when.getMinutes()),
    pad2(when.getSeconds()),
  ].join("");
  return `linzhuo-${safeName}-${stamp}.${safeExt}`;
}

export function pickBestRecorderMimeType(mediaRecorderOrCheck = globalThis.MediaRecorder) {
  let check = null;
  if (typeof mediaRecorderOrCheck?.isTypeSupported === "function") {
    check = (mime) => mediaRecorderOrCheck.isTypeSupported(mime);
  } else if (typeof mediaRecorderOrCheck === "function") {
    check = mediaRecorderOrCheck;
  }
  if (!check) {
    return "";
  }
  for (const candidate of RECORDER_MIME_CANDIDATES) {
    try {
      if (check(candidate)) {
        return candidate;
      }
    } catch {
      // Try next candidate if a WebView rejects probing a specific MIME string.
    }
  }
  return "";
}

export function formatRecordingDuration(elapsedMs) {
  const raw = Number(elapsedMs);
  const totalSec = Number.isFinite(raw) && raw > 0 ? Math.floor(raw / 1000) : 0;
  const hours = Math.floor(totalSec / 3600);
  const minutes = Math.floor((totalSec % 3600) / 60);
  const seconds = totalSec % 60;
  const mm = String(minutes).padStart(2, "0");
  const ss = String(seconds).padStart(2, "0");
  if (hours > 0) {
    return `${hours}:${mm}:${ss}`;
  }
  return `${mm}:${ss}`;
}

export function computeStrokeOpacity(stroke, nowMs, options = {}) {
  if (!stroke) {
    return 0;
  }
  if (stroke.finishedAt == null || !Number.isFinite(stroke.finishedAt)) {
    return 1;
  }
  if (stroke.autoFade === false) {
    return 1;
  }
  const defaultHold = Number.isFinite(options.holdMs) ? options.holdMs : STROKE_HOLD_MS;
  const defaultFade = Number.isFinite(options.fadeMs) ? options.fadeMs : STROKE_FADE_MS;
  const holdMs = Math.max(0, Number.isFinite(stroke.holdMs) ? stroke.holdMs : defaultHold);
  const fadeMs = Math.max(0, Number.isFinite(stroke.fadeMs) ? stroke.fadeMs : defaultFade);
  const age = Math.max(0, nowMs - stroke.finishedAt);
  if (age <= holdMs) {
    return 1;
  }
  if (fadeMs <= 0 || age >= holdMs + fadeMs) {
    return 0;
  }
  return Math.max(0, Math.min(1, 1 - (age - holdMs) / fadeMs));
}

export function renderStrokeOnContext(ctx, stroke, width, height, opacity = 1) {
  if (!ctx || !stroke || !Array.isArray(stroke.points) || stroke.points.length === 0) {
    return;
  }
  if (opacity <= 0 || width <= 0 || height <= 0) {
    return;
  }
  const lineWidth = Math.max(2.5, Math.min(width, height) * 0.0042);
  ctx.save();
  ctx.globalAlpha = opacity;
  ctx.strokeStyle = stroke.color || ANNOTATION_COLORS[0];
  ctx.fillStyle = stroke.color || ANNOTATION_COLORS[0];
  ctx.lineWidth = lineWidth;
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  ctx.shadowColor = "rgba(0, 0, 0, 0.55)";
  ctx.shadowBlur = lineWidth * 1.5;

  const pts = stroke.points;
  if (stroke.tool === "arrow" && pts.length >= 2) {
    const start = pts[0];
    const end = pts[pts.length - 1];
    const x0 = start.x * width;
    const y0 = start.y * height;
    const x1 = end.x * width;
    const y1 = end.y * height;
    const dx = x1 - x0;
    const dy = y1 - y0;
    const dist = Math.hypot(dx, dy);
    if (dist < 1) {
      ctx.beginPath();
      ctx.arc(x0, y0, lineWidth * 0.7, 0, Math.PI * 2);
      ctx.fill();
    } else {
      const angle = Math.atan2(dy, dx);
      const headLen = Math.min(dist * 0.45, Math.max(lineWidth * 4.2, 12));
      const headSpread = Math.PI / 6.5;
      const shaftEndX = x1 - Math.cos(angle) * (headLen * 0.62);
      const shaftEndY = y1 - Math.sin(angle) * (headLen * 0.62);

      ctx.beginPath();
      ctx.moveTo(x0, y0);
      ctx.lineTo(shaftEndX, shaftEndY);
      ctx.stroke();

      ctx.beginPath();
      ctx.moveTo(x1, y1);
      ctx.lineTo(x1 - headLen * Math.cos(angle - headSpread), y1 - headLen * Math.sin(angle - headSpread));
      ctx.lineTo(x1 - headLen * Math.cos(angle + headSpread), y1 - headLen * Math.sin(angle + headSpread));
      ctx.closePath();
      ctx.fill();
    }
  } else if (stroke.tool === "rect" && pts.length >= 2) {
    const start = pts[0];
    const end = pts[pts.length - 1];
    const x0 = start.x * width;
    const y0 = start.y * height;
    const x1 = end.x * width;
    const y1 = end.y * height;
    const rx = Math.min(x0, x1);
    const ry = Math.min(y0, y1);
    const rw = Math.abs(x1 - x0);
    const rh = Math.abs(y1 - y0);
    if (rw >= 1 || rh >= 1) {
      ctx.save();
      ctx.globalAlpha = opacity * 0.1;
      ctx.shadowBlur = 0;
      ctx.fillRect(rx, ry, rw, rh);
      ctx.restore();
      ctx.strokeRect(rx, ry, rw, rh);
    }
  } else {
    // Freehand pen
    if (pts.length === 1) {
      ctx.beginPath();
      ctx.arc(pts[0].x * width, pts[0].y * height, lineWidth * 0.65, 0, Math.PI * 2);
      ctx.fill();
    } else {
      ctx.beginPath();
      ctx.moveTo(pts[0].x * width, pts[0].y * height);
      for (let i = 1; i < pts.length - 1; i++) {
        const xc = ((pts[i].x + pts[i + 1].x) * 0.5) * width;
        const yc = ((pts[i].y + pts[i + 1].y) * 0.5) * height;
        ctx.quadraticCurveTo(pts[i].x * width, pts[i].y * height, xc, yc);
      }
      const last = pts[pts.length - 1];
      ctx.lineTo(last.x * width, last.y * height);
      ctx.stroke();
    }
  }
  ctx.restore();
}

export function renderStrokesToContext(ctx, strokes, width, height, nowMs) {
  if (!ctx || !Array.isArray(strokes) || strokes.length === 0) {
    return { activeCount: 0, animating: false };
  }
  let activeCount = 0;
  let animating = false;
  for (const stroke of strokes) {
    const opacity = computeStrokeOpacity(stroke, nowMs);
    if (opacity <= 0) {
      continue;
    }
    activeCount++;
    if (stroke.autoFade !== false && stroke.finishedAt != null) {
      animating = true;
    }
    renderStrokeOnContext(ctx, stroke, width, height, opacity);
  }
  return { activeCount, animating };
}

function clamp01(value) {
  if (!Number.isFinite(value)) {
    return 0;
  }
  return Math.min(1, Math.max(0, value));
}

function hasLiveVideoFrame(video) {
  return Boolean(
    video
    && Number(video.videoWidth) > 0
    && Number(video.videoHeight) > 0
    && (video.readyState === undefined || video.readyState >= 2),
  );
}

function defaultTriggerDownload(blob, filename, { doc = globalThis.document, urlApi = globalThis.URL, revokeDelayMs = 4000 } = {}) {
  if (!blob || !doc || typeof urlApi?.createObjectURL !== "function") {
    return false;
  }
  const objectUrl = urlApi.createObjectURL(blob);
  const anchor = doc.createElement("a");
  anchor.href = objectUrl;
  anchor.download = filename;
  if (doc.body?.append) {
    doc.body.append(anchor);
  }
  anchor.click();
  anchor.remove?.();
  if (typeof urlApi.revokeObjectURL === "function") {
    setTimeout(() => {
      try {
        urlApi.revokeObjectURL(objectUrl);
      } catch {
        // Ignore already-revoked URLs.
      }
    }, revokeDelayMs);
  }
  return true;
}

function canvasToPngBlob(canvas) {
  return new Promise((resolve) => {
    if (!canvas || typeof canvas.toBlob !== "function") {
      resolve(null);
      return;
    }
    try {
      canvas.toBlob((blob) => resolve(blob || null), "image/png");
    } catch {
      resolve(null);
    }
  });
}

function buildRecorderFallbackCandidates(preferredMime) {
  const ordered = [];
  if (preferredMime) {
    ordered.push(preferredMime);
  }
  for (const candidate of RECORDER_MIME_CANDIDATES) {
    if (!ordered.includes(candidate)) {
      ordered.push(candidate);
    }
  }
  ordered.push("");
  return ordered;
}

export function makeCaptureTools({
  current = () => null,
  getAudioTrack = null,
  releaseInput = () => {},
  onAnnotationChange = null,
  toast = () => {},
  log = () => {},
  doc = globalThis.document,
  win = globalThis.window,
  nav = globalThis.navigator,
  urlApi = globalThis.URL,
  MediaRecorderCtor = globalThis.MediaRecorder,
  MediaStreamCtor = globalThis.MediaStream,
  ClipboardItemCtor = globalThis.ClipboardItem,
  BlobCtor = globalThis.Blob,
  now = () => Date.now(),
  nowDate = () => new Date(),
  requestFrame = (cb) => (typeof globalThis.requestAnimationFrame === "function" ? globalThis.requestAnimationFrame(cb) : setTimeout(() => cb(now()), 16)),
  cancelFrame = (id) => (typeof globalThis.cancelAnimationFrame === "function" ? globalThis.cancelAnimationFrame(id) : clearTimeout(id)),
  triggerDownload = null,
  elements = null,
} = {}) {
  const q = (selector) => (elements && selector in elements ? elements[selector] : doc?.querySelector?.(selector) || null);
  const qAll = (selector) => {
    if (elements && selector in elements) {
      return elements[selector];
    }
    return doc?.querySelectorAll ? [...doc.querySelectorAll(selector)] : [];
  };

  const screenEl = q("#screen");
  const hudHotzone = q("#hud-hotzone");
  const screenshotBtn = q("#hud-screenshot-btn");
  const screenshotSaveBtn = q("#hud-screenshot-save-btn");
  const recordBtn = q("#hud-record-btn");
  const recordLabel = q("#hud-record-label");
  const annotateBtn = q("#hud-annotate-btn");
  const recordingPill = q("#recording-pill");
  const recordingPillTime = q("#recording-pill-time");
  const recordingStopBtn = q("#recording-stop-btn");
  const overlayCanvas = q("#annotation-overlay");
  const annotationToolbar = q("#annotation-toolbar");
  const toolButtons = qAll("[data-annotation-tool]");
  const colorButtons = qAll("[data-annotation-color]");
  const fadeToggleBtn = q("#annotation-fade-toggle");
  const clearBtn = q("#annotation-clear-btn");
  const exitBtn = q("#annotation-exit-btn");

  const doDownload = triggerDownload || ((blob, filename, opts) => defaultTriggerDownload(blob, filename, { doc, urlApi, ...opts }));

  let recording = null;
  let annotating = false;
  let activeTool = ANNOTATION_TOOLS[0];
  let activeColor = ANNOTATION_COLORS[0];
  let autoFade = true;
  let strokes = [];
  let drawingStroke = null;
  let activePointerId = null;
  let nextStrokeId = 1;
  let rafId = 0;
  let flashTimer = 0;
  let overlayCssWidth = 0;
  let overlayCssHeight = 0;
  let overlayDpr = 1;

  function flashButton(btn) {
    if (!btn?.dataset) {
      return;
    }
    clearTimeout(flashTimer);
    btn.dataset.flash = "true";
    flashTimer = setTimeout(() => {
      delete btn.dataset.flash;
    }, 650);
  }

  function renderHudState() {
    const session = current();
    const ready = Boolean(session && hasLiveVideoFrame(session.video));
    const isRec = Boolean(recording && !recording.stopping);

    if (screenshotBtn) {
      screenshotBtn.disabled = !ready;
    }
    if (screenshotSaveBtn) {
      screenshotSaveBtn.disabled = !ready;
    }
    if (recordBtn) {
      recordBtn.disabled = !isRec && !ready;
      recordBtn.setAttribute("aria-pressed", String(isRec));
      recordBtn.dataset.recording = String(isRec);
      recordBtn.title = isRec ? "停止录屏并保存到本地" : "开始录制当前远程画面到本地";
    }
    if (recordLabel) {
      recordLabel.textContent = isRec ? "停止录屏" : "录屏";
    }
    if (hudHotzone?.dataset) {
      if (isRec) {
        hudHotzone.dataset.recording = "true";
      } else {
        delete hudHotzone.dataset.recording;
      }
    }
    if (recordingPill) {
      recordingPill.hidden = !isRec;
    }
    if (annotateBtn) {
      annotateBtn.disabled = !annotating && !ready;
      annotateBtn.setAttribute("aria-pressed", String(annotating));
      annotateBtn.dataset.active = String(annotating);
    }
  }

  function renderAnnotationToolbar() {
    if (annotationToolbar) {
      annotationToolbar.hidden = !annotating;
    }
    for (const btn of toolButtons) {
      const tool = btn.dataset?.annotationTool;
      btn.setAttribute("aria-pressed", String(tool === activeTool));
    }
    for (const btn of colorButtons) {
      const color = btn.dataset?.annotationColor;
      btn.setAttribute("aria-pressed", String(color === activeColor));
    }
    if (fadeToggleBtn) {
      fadeToggleBtn.setAttribute("aria-pressed", String(autoFade));
      fadeToggleBtn.dataset.autofade = String(autoFade);
      fadeToggleBtn.textContent = autoFade ? "自动淡出" : "常驻";
      fadeToggleBtn.title = autoFade
        ? "当前：4 秒后自动淡出（点击切换为常驻）"
        : "当前：标注常驻显示（点击切换为自动淡出）";
    }
  }

  function stopAnimationLoop() {
    if (rafId) {
      cancelFrame(rafId);
      rafId = 0;
    }
  }

  function scheduleAnimationLoop() {
    if (rafId) {
      return;
    }
    rafId = requestFrame(() => {
      rafId = 0;
      renderOverlay();
    });
  }

  function syncOverlayVisibility() {
    if (!overlayCanvas) {
      return;
    }
    const visible = annotating || strokes.length > 0;
    overlayCanvas.hidden = !visible;
    if (overlayCanvas.dataset) {
      if (annotating) {
        overlayCanvas.dataset.active = "true";
      } else {
        delete overlayCanvas.dataset.active;
      }
    }
  }

  function renderOverlay(timestampMs = now()) {
    // Prune fully faded strokes first.
    if (strokes.length > 0) {
      strokes = strokes.filter((s) => computeStrokeOpacity(s, timestampMs) > 0);
    }
    syncOverlayVisibility();
    if (!overlayCanvas) {
      stopAnimationLoop();
      return { activeCount: strokes.length, animating: false };
    }
    const ctx = overlayCanvas.getContext?.("2d");
    const w = overlayCanvas.width || 0;
    const h = overlayCanvas.height || 0;
    if (ctx && w > 0 && h > 0) {
      ctx.clearRect(0, 0, w, h);
      const res = renderStrokesToContext(ctx, strokes, w, h, timestampMs);
      if (res.animating) {
        scheduleAnimationLoop();
      } else {
        stopAnimationLoop();
      }
      return res;
    }
    stopAnimationLoop();
    return { activeCount: strokes.length, animating: false };
  }

  function syncOverlayRect() {
    renderHudState();
    if (!overlayCanvas || !screenEl) {
      return;
    }
    const session = current();
    const targetEl = session?.picture || session?.video;
    if (!session || !targetEl || targetEl.hidden || targetEl.dataset?.waiting === "true") {
      overlayCssWidth = 0;
      overlayCssHeight = 0;
      if (!annotating && strokes.length === 0) {
        overlayCanvas.hidden = true;
      }
      return;
    }
    const screenRect = screenEl.getBoundingClientRect?.();
    const picRect = targetEl.getBoundingClientRect?.();
    if (!screenRect || !picRect || picRect.width <= 0 || picRect.height <= 0) {
      return;
    }
    const left = picRect.left - screenRect.left;
    const top = picRect.top - screenRect.top;
    const dpr = Math.min(2, Math.max(1, Number(win?.devicePixelRatio) || 1));
    overlayCssWidth = picRect.width;
    overlayCssHeight = picRect.height;
    overlayDpr = dpr;
    if (overlayCanvas.style) {
      overlayCanvas.style.left = `${left}px`;
      overlayCanvas.style.top = `${top}px`;
      overlayCanvas.style.width = `${picRect.width}px`;
      overlayCanvas.style.height = `${picRect.height}px`;
    }
    const pixelW = Math.max(1, Math.round(picRect.width * dpr));
    const pixelH = Math.max(1, Math.round(picRect.height * dpr));
    if (overlayCanvas.width !== pixelW || overlayCanvas.height !== pixelH) {
      overlayCanvas.width = pixelW;
      overlayCanvas.height = pixelH;
    }
    renderOverlay();
  }

  function normalizedPointFromEvent(event) {
    if (!overlayCanvas?.getBoundingClientRect) {
      return null;
    }
    const rect = overlayCanvas.getBoundingClientRect();
    if (!rect || rect.width <= 0 || rect.height <= 0) {
      return null;
    }
    return {
      x: clamp01((event.clientX - rect.left) / rect.width),
      y: clamp01((event.clientY - rect.top) / rect.height),
    };
  }

  function finishActiveStroke() {
    if (!drawingStroke) {
      return;
    }
    drawingStroke.finishedAt = now();
    const finished = drawingStroke;
    drawingStroke = null;
    if (activePointerId !== null && overlayCanvas?.hasPointerCapture?.(activePointerId)) {
      try {
        overlayCanvas.releasePointerCapture(activePointerId);
      } catch {
        // Ignore already-released pointer capture.
      }
    }
    activePointerId = null;
    if (finished.autoFade !== false) {
      scheduleAnimationLoop();
    }
    renderOverlay();
  }

  function setTool(tool) {
    if (!ANNOTATION_TOOLS.includes(tool)) {
      return;
    }
    activeTool = tool;
    renderAnnotationToolbar();
  }

  function setColor(color) {
    if (!ANNOTATION_COLORS.includes(color)) {
      return;
    }
    activeColor = color;
    renderAnnotationToolbar();
  }

  function setAutoFade(enabled) {
    autoFade = Boolean(enabled);
    renderAnnotationToolbar();
  }

  function clearAnnotations() {
    drawingStroke = null;
    activePointerId = null;
    strokes = [];
    stopAnimationLoop();
    renderOverlay();
  }

  function enterAnnotation() {
    const session = current();
    if (!session || !hasLiveVideoFrame(session.video)) {
      toast("正在等待远程画面，暂无法标注", true, 2400);
      return false;
    }
    if (annotating) {
      return true;
    }
    releaseInput();
    annotating = true;
    syncOverlayRect();
    renderAnnotationToolbar();
    renderHudState();
    onAnnotationChange?.(true);
    log("capture", "annotation mode entered", session.name || "");
    return true;
  }

  function exitAnnotation({ clearStrokes = false } = {}) {
    const wasAnnotating = annotating;
    if (drawingStroke) {
      finishActiveStroke();
    }
    annotating = false;
    if (clearStrokes) {
      strokes = [];
      stopAnimationLoop();
    }
    renderAnnotationToolbar();
    renderOverlay();
    renderHudState();
    if (wasAnnotating) {
      onAnnotationChange?.(false);
      log("capture", `annotation mode exited clear=${Boolean(clearStrokes)}`, current()?.name || "");
    }
    return wasAnnotating;
  }

  function toggleAnnotation() {
    return annotating ? exitAnnotation() : enterAnnotation();
  }

  // ---------- Feature 1: High-DPI Screenshot ----------
  async function takeScreenshot({ downloadOnly = false } = {}) {
    const session = current();
    const video = session?.video;
    if (!session || !hasLiveVideoFrame(video)) {
      toast("正在等待远程画面，暂无法截图", true, 2400);
      return { ok: false, reason: "no-frame" };
    }
    const width = video.videoWidth;
    const height = video.videoHeight;
    const offscreen = doc?.createElement?.("canvas");
    if (!offscreen) {
      toast("当前环境不支持画布截图", true, 2600);
      return { ok: false, reason: "no-canvas" };
    }
    offscreen.width = width;
    offscreen.height = height;
    const ctx = offscreen.getContext?.("2d");
    if (!ctx) {
      toast("无法创建截图上下文，请重试", true, 2600);
      return { ok: false, reason: "no-context" };
    }
    try {
      ctx.drawImage(video, 0, 0, width, height);
    } catch {
      toast("读取远程画面失败，请重试", true, 2600);
      return { ok: false, reason: "draw-failed" };
    }
    // Composite any currently visible annotation strokes at full native resolution.
    if (strokes.length > 0) {
      renderStrokesToContext(ctx, strokes, width, height, now());
    }
    const blob = await canvasToPngBlob(offscreen);
    if (!blob) {
      toast("生成截图失败，请重试", true, 2600);
      return { ok: false, reason: "encode-failed" };
    }
    const filename = buildCaptureFilename(session.name || "远程设备", "png", nowDate());

    if (downloadOnly) {
      doDownload(blob, filename, { revokeDelayMs: 3000 });
      flashButton(screenshotSaveBtn);
      toast(`已保存高清截图 ${filename}`, false, 2800);
      log("capture", `screenshot saved ${width}x${height} file=${filename}`, session.name || "");
      return { ok: true, mode: "download", filename, width, height };
    }

    const canClipboard = Boolean(
      nav?.clipboard
      && typeof nav.clipboard.write === "function"
      && typeof ClipboardItemCtor === "function",
    );
    if (canClipboard) {
      try {
        await nav.clipboard.write([new ClipboardItemCtor({ "image/png": blob })]);
        flashButton(screenshotBtn);
        toast("已复制高清截图到剪贴板", false, 2600);
        log("capture", `screenshot copied ${width}x${height}`, session.name || "");
        return { ok: true, mode: "clipboard", filename, width, height };
      } catch {
        // Fall through to local PNG download when clipboard image write is denied or unsupported.
      }
    }

    doDownload(blob, filename, { revokeDelayMs: 3000 });
    flashButton(screenshotBtn);
    toast("已保存高清截图到本地", false, 2800);
    log("capture", `screenshot fallback saved ${width}x${height} file=${filename}`, session.name || "");
    return { ok: true, mode: "download-fallback", filename, width, height };
  }

  // ---------- Feature 2: Local MediaRecorder Screen Recording ----------
  function resolveSessionAudioTrack(session) {
    try {
      const provided = typeof getAudioTrack === "function" ? getAudioTrack(session) : null;
      if (provided && provided.readyState === "live" && provided.enabled !== false) {
        return provided;
      }
    } catch {
      // Ignore audio probe errors and continue video-only.
    }
    const fallbackTracks = typeof session?.audioStream?.getAudioTracks === "function"
      ? session.audioStream.getAudioTracks()
      : [];
    return fallbackTracks.find((t) => t && t.readyState === "live" && t.enabled !== false) || null;
  }

  function acquireRecordingVideoTrack(session) {
    const video = session.video;
    const captureFn = typeof video.captureStream === "function"
      ? () => video.captureStream(30)
      : (typeof video.mozCaptureStream === "function" ? () => video.mozCaptureStream(30) : null);

    if (captureFn) {
      try {
        const stream = captureFn();
        const tracks = typeof stream?.getVideoTracks === "function" ? stream.getVideoTracks() : [];
        const live = tracks.find((t) => t && t.readyState !== "ended");
        if (live) {
          return {
            track: live,
            ownedTracks: tracks,
            cleanup: null,
            source: "video-capture",
          };
        }
      } catch {
        // Fall back to canvas capture below.
      }
    }

    // Canvas fallback when video.captureStream is unavailable (e.g. Safari/WebKit).
    const canvas = doc?.createElement?.("canvas");
    if (canvas && typeof canvas.captureStream === "function") {
      const width = video.videoWidth;
      const height = video.videoHeight;
      canvas.width = width;
      canvas.height = height;
      const ctx = canvas.getContext?.("2d");
      if (ctx) {
        const pump = () => {
          if (!hasLiveVideoFrame(video)) {
            return;
          }
          if (canvas.width !== video.videoWidth || canvas.height !== video.videoHeight) {
            canvas.width = video.videoWidth;
            canvas.height = video.videoHeight;
          }
          try {
            ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
          } catch {
            // Skip frame if video is momentarily unreadable.
          }
        };
        pump();
        const timerId = setInterval(pump, 33);
        try {
          const stream = canvas.captureStream(30);
          const tracks = typeof stream?.getVideoTracks === "function" ? stream.getVideoTracks() : [];
          const live = tracks.find((t) => t && t.readyState !== "ended");
          if (live) {
            return {
              track: live,
              ownedTracks: tracks,
              cleanup: () => clearInterval(timerId),
              source: "canvas-fallback",
            };
          }
        } catch {
          // Cleanup interval below.
        }
        clearInterval(timerId);
      }
    }

    // Final fallback: borrow existing WebRTC video track (never stop it on finalize!).
    const streamTracks = typeof session?.stream?.getVideoTracks === "function"
      ? session.stream.getVideoTracks()
      : [];
    const liveRemote = streamTracks.find((t) => t && t.readyState !== "ended");
    if (liveRemote) {
      return {
        track: liveRemote,
        ownedTracks: [],
        cleanup: null,
        source: "remote-stream",
      };
    }
    return null;
  }

  function createMediaRecorderWithFallback(videoTrack, audioTrack, preferredMime) {
    const candidates = buildRecorderFallbackCandidates(preferredMime);
    const trackCombos = audioTrack ? [[videoTrack, audioTrack], [videoTrack]] : [[videoTrack]];
    let lastError = null;
    for (const tracks of trackCombos) {
      const stream = typeof MediaStreamCtor === "function" ? new MediaStreamCtor(tracks) : { tracks };
      const hasAudio = tracks.length > 1;
      for (const mime of candidates) {
        try {
          const opts = mime ? { mimeType: mime } : undefined;
          const recorder = opts ? new MediaRecorderCtor(stream, opts) : new MediaRecorderCtor(stream);
          return { recorder, mimeType: recorder.mimeType || mime, hasAudio };
        } catch (err) {
          lastError = err;
        }
      }
    }
    throw lastError || new Error("无法启动本地录屏");
  }

  function cleanupRecordingResources(rec) {
    if (!rec) {
      return;
    }
    clearInterval(rec.timerId);
    rec.timerId = 0;
    try {
      rec.cleanupFallback?.();
    } catch {
      // Ignore cleanup errors.
    }
    rec.cleanupFallback = null;
    for (const track of rec.ownedTracks || []) {
      try {
        track.stop?.();
      } catch {
        // Ignore already-stopped tracks.
      }
    }
    rec.ownedTracks = [];
  }

  function finalizeRecording(rec, { aborted = false } = {}) {
    if (!rec || rec.finalized) {
      return;
    }
    rec.finalized = true;
    const elapsed = Math.max(0, now() - rec.startedAt);
    cleanupRecordingResources(rec);
    if (recording === rec) {
      recording = null;
    }
    renderHudState();
    if (recordingPillTime) {
      recordingPillTime.textContent = "00:00";
    }
    if (aborted) {
      return;
    }
    if (!rec.chunks.length) {
      toast("录屏时长过短，未生成文件", true, 2800);
      return;
    }
    const actualMime = rec.recorder?.mimeType || rec.mimeType || rec.chunks[0]?.type || "video/webm";
    const ext = extensionForMimeType(actualMime);
    const filename = buildCaptureFilename(rec.deviceName, ext, nowDate());
    const blob = new BlobCtor(rec.chunks, { type: actualMime });
    doDownload(blob, filename, { revokeDelayMs: 10000 });
    toast(`录屏已保存（${formatRecordingDuration(elapsed)}）`, false, 3200);
    log("capture", `recording saved duration=${formatRecordingDuration(elapsed)} mime=${actualMime} audio=${rec.hasAudio} file=${filename}`, rec.deviceName);
  }

  function updateRecordingClock() {
    if (!recording || !recordingPillTime) {
      return;
    }
    recordingPillTime.textContent = formatRecordingDuration(now() - recording.startedAt);
  }

  function startRecording() {
    if (recording) {
      return { ok: true, alreadyRecording: true };
    }
    if (typeof MediaRecorderCtor !== "function") {
      toast("当前浏览器不支持本地录屏", true, 3200);
      return { ok: false, reason: "unsupported" };
    }
    const session = current();
    if (!session || !hasLiveVideoFrame(session.video)) {
      toast("正在等待远程画面，暂无法录屏", true, 2400);
      return { ok: false, reason: "no-frame" };
    }
    const capturedVideo = acquireRecordingVideoTrack(session);
    if (!capturedVideo) {
      toast("当前环境不支持画面采集，无法录屏", true, 3000);
      return { ok: false, reason: "no-stream" };
    }
    const audioTrack = resolveSessionAudioTrack(session);
    const preferredMime = pickBestRecorderMimeType(MediaRecorderCtor);

    let created;
    try {
      created = createMediaRecorderWithFallback(capturedVideo.track, audioTrack, preferredMime);
    } catch {
      capturedVideo.cleanup?.();
      for (const t of capturedVideo.ownedTracks) {
        try { t.stop?.(); } catch { /* ignore */ }
      }
      toast("启动本地录屏失败，当前编码格式不受支持", true, 3200);
      return { ok: false, reason: "recorder-init-failed" };
    }

    const rec = {
      session,
      sessionKey: session.key,
      deviceName: session.name || "远程设备",
      recorder: created.recorder,
      chunks: [],
      mimeType: created.mimeType,
      hasAudio: created.hasAudio,
      startedAt: now(),
      timerId: 0,
      ownedTracks: capturedVideo.ownedTracks,
      cleanupFallback: capturedVideo.cleanup,
      stopping: false,
      finalized: false,
    };

    const { recorder } = created;
    recorder.ondataavailable = (event) => {
      if (event?.data && event.data.size > 0) {
        rec.chunks.push(event.data);
      }
    };
    recorder.onstop = () => {
      finalizeRecording(rec);
    };
    recorder.onerror = () => {
      toast("录屏发生错误，已停止", true, 3200);
      log("capture", "MediaRecorder runtime error", rec.deviceName, "error");
      finalizeRecording(rec, { aborted: rec.chunks.length === 0 });
    };

    capturedVideo.track.addEventListener?.("ended", () => {
      if (recording === rec && !rec.stopping) {
        stopRecording("track-ended");
      }
    }, { once: true });

    try {
      recorder.start(1000);
    } catch {
      cleanupRecordingResources(rec);
      toast("启动本地录屏失败，请重试", true, 3000);
      return { ok: false, reason: "recorder-start-failed" };
    }

    recording = rec;
    if (recordingPillTime) {
      recordingPillTime.textContent = "00:00";
    }
    rec.timerId = setInterval(updateRecordingClock, 250);
    renderHudState();
    toast(rec.hasAudio ? "开始录屏（含远端声音）" : "开始录屏（仅画面）", false, 2000);
    log("capture", `recording started source=${capturedVideo.source} mime=${rec.mimeType || "default"} audio=${rec.hasAudio}`, rec.deviceName);
    return { ok: true, mimeType: rec.mimeType, hasAudio: rec.hasAudio };
  }

  function stopRecording(reason = "manual") {
    const rec = recording;
    if (!rec || rec.stopping || rec.finalized) {
      return false;
    }
    rec.stopping = true;
    clearInterval(rec.timerId);
    rec.timerId = 0;
    log("capture", `recording stopping reason=${reason}`, rec.deviceName);
    try {
      if (rec.recorder && rec.recorder.state !== "inactive") {
        rec.recorder.stop();
      } else {
        finalizeRecording(rec);
      }
    } catch {
      finalizeRecording(rec);
    }
    renderHudState();
    return true;
  }

  function toggleRecording() {
    if (recording && !recording.stopping) {
      stopRecording("toggle");
      return { ok: true, recording: false };
    }
    const res = startRecording();
    return { ...res, recording: Boolean(res.ok) };
  }

  // ---------- Session Lifecycle Hooks ----------
  function onSessionChange(nextSession) {
    if (recording && (!nextSession || recording.session !== nextSession)) {
      stopRecording("session-switch");
    }
    if (annotating || strokes.length > 0) {
      exitAnnotation({ clearStrokes: true });
    }
    syncOverlayRect();
  }

  function onSessionEnded(endedSession) {
    if (recording && (!endedSession || recording.session === endedSession)) {
      stopRecording("session-disconnect");
    }
    if (!endedSession || current() === endedSession) {
      exitAnnotation({ clearStrokes: true });
    }
    renderHudState();
  }

  // ---------- DOM Event Wiring ----------
  screenshotBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    void takeScreenshot({ downloadOnly: false });
  });

  screenshotSaveBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    void takeScreenshot({ downloadOnly: true });
  });

  recordBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    toggleRecording();
  });

  recordingStopBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    stopRecording("pill-stop");
  });

  annotateBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    toggleAnnotation();
  });

  for (const btn of toolButtons) {
    btn.addEventListener("click", (event) => {
      event.stopPropagation?.();
      setTool(btn.dataset?.annotationTool || ANNOTATION_TOOLS[0]);
    });
  }

  for (const btn of colorButtons) {
    btn.addEventListener("click", (event) => {
      event.stopPropagation?.();
      setColor(btn.dataset?.annotationColor || ANNOTATION_COLORS[0]);
    });
  }

  fadeToggleBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    setAutoFade(!autoFade);
  });

  clearBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    clearAnnotations();
  });

  exitBtn?.addEventListener("click", (event) => {
    event.stopPropagation?.();
    exitAnnotation();
  });

  overlayCanvas?.addEventListener("pointerdown", (event) => {
    if (!annotating) {
      return;
    }
    if (event.button !== undefined && event.button !== 0) {
      return;
    }
    const pt = normalizedPointFromEvent(event);
    if (!pt) {
      return;
    }
    event.preventDefault?.();
    event.stopPropagation?.();
    activePointerId = event.pointerId ?? 0;
    try {
      overlayCanvas.setPointerCapture?.(activePointerId);
    } catch {
      // Ignore if synthetic event has no active pointer id.
    }
    drawingStroke = {
      id: nextStrokeId++,
      tool: activeTool,
      color: activeColor,
      autoFade,
      points: [pt],
      createdAt: now(),
      finishedAt: null,
      holdMs: STROKE_HOLD_MS,
      fadeMs: STROKE_FADE_MS,
    };
    strokes.push(drawingStroke);
    renderOverlay();
  });

  overlayCanvas?.addEventListener("pointermove", (event) => {
    if (!annotating || !drawingStroke) {
      return;
    }
    if (activePointerId !== null && event.pointerId !== undefined && event.pointerId !== activePointerId) {
      return;
    }
    const pt = normalizedPointFromEvent(event);
    if (!pt) {
      return;
    }
    event.preventDefault?.();
    event.stopPropagation?.();
    if (drawingStroke.tool === "pen") {
      const prev = drawingStroke.points[drawingStroke.points.length - 1];
      if (!prev || Math.hypot(pt.x - prev.x, pt.y - prev.y) >= 0.0015) {
        drawingStroke.points.push(pt);
      }
    } else {
      if (drawingStroke.points.length === 1) {
        drawingStroke.points.push(pt);
      } else {
        drawingStroke.points[1] = pt;
      }
    }
    renderOverlay();
  });

  overlayCanvas?.addEventListener("pointerup", (event) => {
    if (!drawingStroke) {
      return;
    }
    if (activePointerId !== null && event.pointerId !== undefined && event.pointerId !== activePointerId) {
      return;
    }
    event.preventDefault?.();
    event.stopPropagation?.();
    finishActiveStroke();
  });

  overlayCanvas?.addEventListener("pointercancel", (event) => {
    if (!drawingStroke) {
      return;
    }
    if (activePointerId !== null && event.pointerId !== undefined && event.pointerId !== activePointerId) {
      return;
    }
    finishActiveStroke();
  });

  renderAnnotationToolbar();
  renderHudState();

  return {
    takeScreenshot,
    startRecording,
    stopRecording,
    toggleRecording,
    enterAnnotation,
    exitAnnotation,
    toggleAnnotation,
    clearAnnotations,
    setTool,
    setColor,
    setAutoFade,
    syncOverlayRect,
    renderOverlay,
    onSessionChange,
    onSessionEnded,
    isRecording: () => Boolean(recording && !recording.stopping),
    isAnnotating: () => annotating,
    getState: () => ({
      recording: Boolean(recording && !recording.stopping),
      annotating,
      tool: activeTool,
      color: activeColor,
      autoFade,
      strokeCount: strokes.length,
      overlayCssWidth,
      overlayCssHeight,
      overlayDpr,
    }),
    getStrokes: () => strokes.slice(),
  };
}
