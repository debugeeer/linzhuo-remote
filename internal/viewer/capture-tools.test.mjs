import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  ANNOTATION_COLORS,
  ANNOTATION_TOOLS,
  RECORDER_MIME_CANDIDATES,
  STROKE_FADE_MS,
  STROKE_HOLD_MS,
  buildCaptureFilename,
  computeStrokeOpacity,
  extensionForMimeType,
  formatRecordingDuration,
  makeCaptureTools,
  pickBestRecorderMimeType,
  sanitizeCaptureName,
} from "./web/capture-tools.js";

const here = dirname(fileURLToPath(import.meta.url));

function createMockElement(tag = "div", extra = {}) {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    tagName: tag.toUpperCase(),
    hidden: false,
    disabled: false,
    textContent: "",
    title: "",
    dataset: {},
    style: {},
    width: 0,
    height: 0,
    _capturedPointers: new Set(),
    addEventListener(type, fn) {
      if (!listeners.has(type)) {
        listeners.set(type, []);
      }
      listeners.get(type).push(fn);
    },
    dispatch(type, event = {}) {
      for (const fn of listeners.get(type) || []) {
        fn(event);
      }
    },
    setAttribute(name, value) {
      attrs.set(name, String(value));
    },
    getAttribute(name) {
      return attrs.has(name) ? attrs.get(name) : null;
    },
    setPointerCapture(id) {
      this._capturedPointers.add(id);
    },
    hasPointerCapture(id) {
      return this._capturedPointers.has(id);
    },
    releasePointerCapture(id) {
      this._capturedPointers.delete(id);
    },
    ...extra,
  };
  return el;
}

function createMockCanvasContext() {
  const ops = [];
  return {
    ops,
    globalAlpha: 1,
    strokeStyle: "",
    fillStyle: "",
    lineWidth: 1,
    lineCap: "butt",
    lineJoin: "miter",
    shadowColor: "",
    shadowBlur: 0,
    save() { ops.push(["save"]); },
    restore() { ops.push(["restore"]); },
    clearRect(x, y, w, h) { ops.push(["clearRect", x, y, w, h]); },
    drawImage(...args) { ops.push(["drawImage", ...args]); },
    beginPath() { ops.push(["beginPath"]); },
    closePath() { ops.push(["closePath"]); },
    moveTo(x, y) { ops.push(["moveTo", x, y]); },
    lineTo(x, y) { ops.push(["lineTo", x, y]); },
    quadraticCurveTo(cx, cy, x, y) { ops.push(["quadraticCurveTo", cx, cy, x, y]); },
    arc(x, y, r, s, e) { ops.push(["arc", x, y, r, s, e]); },
    stroke() { ops.push(["stroke", this.strokeStyle, this.globalAlpha]); },
    fill() { ops.push(["fill", this.fillStyle, this.globalAlpha]); },
    fillRect(x, y, w, h) { ops.push(["fillRect", x, y, w, h, this.globalAlpha]); },
    strokeRect(x, y, w, h) { ops.push(["strokeRect", x, y, w, h, this.strokeStyle, this.globalAlpha]); },
  };
}

function createHarness(overrides = {}) {
  let nowMs = 10_000;
  let fixedDate = new Date(2026, 11, 31, 9, 5, 7);
  const toasts = [];
  const logs = [];
  const downloads = [];
  const createdCanvases = [];
  const rafQueue = [];
  let nextRafId = 1;
  let releasedCount = 0;
  const annotationChanges = [];

  const screenEl = createMockElement("div", {
    getBoundingClientRect: () => ({ left: 100, top: 50, width: 1000, height: 600 }),
  });
  const hudHotzone = createMockElement("button");
  const screenshotBtn = createMockElement("button");
  const screenshotSaveBtn = createMockElement("button");
  const recordBtn = createMockElement("button");
  const recordLabel = createMockElement("span");
  const annotateBtn = createMockElement("button");
  const recordingPill = createMockElement("div", { hidden: true });
  const recordingPillTime = createMockElement("span", { textContent: "00:00" });
  const recordingStopBtn = createMockElement("button");

  const overlayCtx = createMockCanvasContext();
  const overlayCanvas = createMockElement("canvas", {
    hidden: true,
    getContext: () => overlayCtx,
    getBoundingClientRect: () => ({ left: 140, top: 80, width: 800, height: 450 }),
  });
  const annotationToolbar = createMockElement("div", { hidden: true });
  const toolButtons = ANNOTATION_TOOLS.map((tool) => {
    const btn = createMockElement("button");
    btn.dataset.annotationTool = tool;
    return btn;
  });
  const colorButtons = ANNOTATION_COLORS.map((color) => {
    const btn = createMockElement("button");
    btn.dataset.annotationColor = color;
    return btn;
  });
  const fadeToggleBtn = createMockElement("button");
  const clearBtn = createMockElement("button");
  const exitBtn = createMockElement("button");

  const elements = {
    "#screen": screenEl,
    "#hud-hotzone": hudHotzone,
    "#hud-screenshot-btn": screenshotBtn,
    "#hud-screenshot-save-btn": screenshotSaveBtn,
    "#hud-record-btn": recordBtn,
    "#hud-record-label": recordLabel,
    "#hud-annotate-btn": annotateBtn,
    "#recording-pill": recordingPill,
    "#recording-pill-time": recordingPillTime,
    "#recording-stop-btn": recordingStopBtn,
    "#annotation-overlay": overlayCanvas,
    "#annotation-toolbar": annotationToolbar,
    "[data-annotation-tool]": toolButtons,
    "[data-annotation-color]": colorButtons,
    "#annotation-fade-toggle": fadeToggleBtn,
    "#annotation-clear-btn": clearBtn,
    "#annotation-exit-btn": exitBtn,
  };

  const doc = {
    createElement(tag) {
      if (tag === "canvas") {
        const ctx = createMockCanvasContext();
        const canvas = createMockElement("canvas", {
          getContext: () => ctx,
          _ctx: ctx,
          toBlob(cb, mime) {
            cb(new FakeBlob(["png-bytes"], { type: mime || "image/png" }));
          },
          captureStream() {
            const track = createFakeTrack("video");
            return { getVideoTracks: () => [track] };
          },
        });
        createdCanvases.push(canvas);
        return canvas;
      }
      return createMockElement(tag);
    },
  };

  let activeSession = overrides.session ?? null;

  const tools = makeCaptureTools({
    current: () => activeSession,
    getAudioTrack: overrides.getAudioTrack ?? null,
    releaseInput: () => { releasedCount++; },
    onAnnotationChange: (val) => annotationChanges.push(val),
    toast: (msg, isError, ms) => toasts.push({ msg, isError: Boolean(isError), ms }),
    log: (cat, msg, dev, lvl) => logs.push({ cat, msg, dev, lvl }),
    doc: overrides.doc ?? doc,
    win: overrides.win ?? { devicePixelRatio: 2 },
    nav: overrides.nav ?? {},
    MediaRecorderCtor: overrides.MediaRecorderCtor,
    MediaStreamCtor: overrides.MediaStreamCtor ?? FakeMediaStream,
    ClipboardItemCtor: overrides.ClipboardItemCtor ?? FakeClipboardItem,
    BlobCtor: FakeBlob,
    now: () => nowMs,
    nowDate: () => fixedDate,
    requestFrame: (cb) => {
      const id = nextRafId++;
      rafQueue.push({ id, cb });
      return id;
    },
    cancelFrame: (id) => {
      const idx = rafQueue.findIndex((item) => item.id === id);
      if (idx >= 0) rafQueue.splice(idx, 1);
    },
    triggerDownload: (blob, filename) => {
      downloads.push({ blob, filename });
      return true;
    },
    elements,
  });

  return {
    tools,
    elements,
    overlayCtx,
    createdCanvases,
    toasts,
    logs,
    downloads,
    rafQueue,
    annotationChanges,
    getReleasedCount: () => releasedCount,
    setActiveSession(next) { activeSession = next; },
    setNow(ms) { nowMs = ms; },
    advanceNow(delta) { nowMs += delta; },
    flushRaf() {
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const item of batch) {
        item.cb(nowMs);
      }
    },
  };
}

class FakeBlob {
  constructor(parts, opts = {}) {
    this.parts = parts;
    this.type = opts.type || "";
    this.size = parts.reduce((sum, p) => sum + (p?.size ?? String(p).length), 0);
  }
}

class FakeClipboardItem {
  constructor(items) {
    this.items = items;
  }
}

class FakeMediaStream {
  constructor(tracks = []) {
    this._tracks = [...tracks];
  }
  getTracks() { return this._tracks.slice(); }
  getVideoTracks() { return this._tracks.filter((t) => t.kind === "video"); }
  getAudioTracks() { return this._tracks.filter((t) => t.kind === "audio"); }
}

function createFakeTrack(kind = "video", extra = {}) {
  const listeners = new Map();
  return {
    kind,
    readyState: "live",
    enabled: true,
    stopped: false,
    stop() {
      this.stopped = true;
      this.readyState = "ended";
    },
    addEventListener(type, fn) {
      listeners.set(type, fn);
    },
    emit(type) {
      listeners.get(type)?.();
    },
    ...extra,
  };
}

function makeFakeSession(overrides = {}) {
  const videoTrack = createFakeTrack("video");
  const video = {
    videoWidth: 1920,
    videoHeight: 1080,
    readyState: 4,
    captureStream: () => ({
      getVideoTracks: () => [videoTrack],
    }),
    ...overrides.video,
  };
  const picture = createMockElement("div", {
    hidden: false,
    getBoundingClientRect: () => ({ left: 140, top: 80, width: 800, height: 450 }),
    ...overrides.picture,
  });
  return {
    key: "dev-1",
    name: "Studio PC",
    video,
    picture,
    _videoTrack: videoTrack,
    ...overrides,
  };
}

test("sanitizeCaptureName handles spaces, special chars, CJK, and empty fallbacks", () => {
  assert.equal(sanitizeCaptureName("Studio PC (Main)"), "Studio-PC-Main");
  assert.equal(sanitizeCaptureName("工作室 / 1号机"), "工作室-1号机");
  assert.equal(sanitizeCaptureName('bad:name*with?"<>|chars'), "bad-name-with-chars");
  assert.equal(sanitizeCaptureName("  ...///---  "), "remote");
  assert.equal(sanitizeCaptureName(""), "remote");
  assert.equal(sanitizeCaptureName(null), "remote");
  assert.equal(sanitizeCaptureName("a".repeat(80)).length, 48);
});

test("buildCaptureFilename and extensionForMimeType produce clean timestamped filenames", () => {
  const dt = new Date(2026, 11, 31, 9, 5, 7);
  assert.equal(buildCaptureFilename("Studio PC", "png", dt), "linzhuo-Studio-PC-20261231-090507.png");
  assert.equal(buildCaptureFilename("工作室 01", ".MP4", dt), "linzhuo-工作室-01-20261231-090507.mp4");
  assert.equal(buildCaptureFilename("///", "", dt), "linzhuo-remote-20261231-090507.png");

  assert.equal(extensionForMimeType("video/mp4;codecs=avc1"), "mp4");
  assert.equal(extensionForMimeType("video/webm;codecs=vp9,opus"), "webm");
  assert.equal(extensionForMimeType("video/webm"), "webm");
  assert.equal(extensionForMimeType("image/png"), "png");
  assert.equal(extensionForMimeType(""), "webm");
});

test("pickBestRecorderMimeType follows exact codec preference order", () => {
  assert.deepEqual(RECORDER_MIME_CANDIDATES, [
    "video/mp4;codecs=avc1",
    "video/webm;codecs=vp9,opus",
    "video/webm;codecs=vp8,opus",
    "video/webm",
  ]);

  assert.equal(
    pickBestRecorderMimeType({ isTypeSupported: (t) => t === "video/mp4;codecs=avc1" || t.startsWith("video/webm") }),
    "video/mp4;codecs=avc1",
  );
  assert.equal(
    pickBestRecorderMimeType({ isTypeSupported: (t) => t === "video/webm;codecs=vp9,opus" || t === "video/webm" }),
    "video/webm;codecs=vp9,opus",
  );
  assert.equal(
    pickBestRecorderMimeType({ isTypeSupported: (t) => t === "video/webm;codecs=vp8,opus" || t === "video/webm" }),
    "video/webm;codecs=vp8,opus",
  );
  assert.equal(
    pickBestRecorderMimeType({ isTypeSupported: (t) => t === "video/webm" }),
    "video/webm",
  );
  assert.equal(pickBestRecorderMimeType({ isTypeSupported: () => false }), "");
  assert.equal(pickBestRecorderMimeType(null), "");
  assert.equal(pickBestRecorderMimeType((t) => t === "video/webm;codecs=vp8,opus"), "video/webm;codecs=vp8,opus");
});

test("formatRecordingDuration formats mm:ss and h:mm:ss cleanly", () => {
  assert.equal(formatRecordingDuration(0), "00:00");
  assert.equal(formatRecordingDuration(-5000), "00:00");
  assert.equal(formatRecordingDuration(NaN), "00:00");
  assert.equal(formatRecordingDuration(999), "00:00");
  assert.equal(formatRecordingDuration(12_000), "00:12");
  assert.equal(formatRecordingDuration(65_000), "01:05");
  assert.equal(formatRecordingDuration(3_599_000), "59:59");
  assert.equal(formatRecordingDuration(3_600_000), "1:00:00");
  assert.equal(formatRecordingDuration(3_723_000), "1:02:03");
  assert.equal(formatRecordingDuration(36_000_000), "10:00:00");
});

test("computeStrokeOpacity implements hold + fade + prune curve and respects persistent mode", () => {
  assert.equal(STROKE_HOLD_MS, 4000);
  assert.equal(STROKE_FADE_MS, 1200);
  assert.equal(computeStrokeOpacity(null, 5000), 0);

  // Active (in-progress) stroke never fades
  assert.equal(computeStrokeOpacity({ autoFade: true, finishedAt: null }, 999_999), 1);

  // Persistent ("常驻") stroke never fades
  assert.equal(computeStrokeOpacity({ autoFade: false, finishedAt: 1000 }, 999_999), 1);

  // Auto-fade stroke holds for 4000ms then fades smoothly over 1200ms
  const stroke = { autoFade: true, finishedAt: 10_000 };
  assert.equal(computeStrokeOpacity(stroke, 10_000), 1);
  assert.equal(computeStrokeOpacity(stroke, 14_000), 1);
  assert.ok(Math.abs(computeStrokeOpacity(stroke, 14_600) - 0.5) < 1e-9);
  assert.ok(Math.abs(computeStrokeOpacity(stroke, 14_900) - 0.25) < 1e-9);
  assert.equal(computeStrokeOpacity(stroke, 15_200), 0);
  assert.equal(computeStrokeOpacity(stroke, 20_000), 0);
});

test("takeScreenshot captures native resolution, composites active strokes, and supports clipboard + download fallback", async () => {
  const session = makeFakeSession({ name: "Mac Mini", video: { videoWidth: 2560, videoHeight: 1440, readyState: 4 } });
  const clipboardWrites = [];
  const h = createHarness({
    session,
    nav: {
      clipboard: {
        write: async (items) => { clipboardWrites.push(items); },
      },
    },
  });

  // Draw one annotation stroke before taking screenshot so it gets composited.
  assert.equal(h.tools.enterAnnotation(), true);
  h.elements["#annotation-overlay"].dispatch("pointerdown", { button: 0, pointerId: 1, clientX: 240, clientY: 180 });
  h.elements["#annotation-overlay"].dispatch("pointermove", { pointerId: 1, clientX: 540, clientY: 280 });
  h.elements["#annotation-overlay"].dispatch("pointerup", { pointerId: 1 });

  const clipRes = await h.tools.takeScreenshot({ downloadOnly: false });
  assert.equal(clipRes.ok, true);
  assert.equal(clipRes.mode, "clipboard");
  assert.equal(clipRes.width, 2560);
  assert.equal(clipRes.height, 1440);
  assert.equal(clipboardWrites.length, 1);
  assert.equal(h.downloads.length, 0);
  assert.equal(h.toasts.at(-1).msg, "已复制高清截图到剪贴板");

  const shotCanvas = h.createdCanvases.at(-1);
  assert.equal(shotCanvas.width, 2560);
  assert.equal(shotCanvas.height, 1440);
  assert.equal(shotCanvas._ctx.ops[0][0], "drawImage");
  assert.ok(shotCanvas._ctx.ops.some((op) => op[0] === "stroke"), "expected annotation stroke composited onto screenshot");

  // Direct save button always triggers PNG download.
  const dlRes = await h.tools.takeScreenshot({ downloadOnly: true });
  assert.equal(dlRes.ok, true);
  assert.equal(dlRes.mode, "download");
  assert.equal(h.downloads.length, 1);
  assert.equal(h.downloads[0].filename, "linzhuo-Mac-Mini-20261231-090507.png");

  // When clipboard write throws, falls back cleanly to local download.
  const hFallback = createHarness({
    session,
    nav: {
      clipboard: {
        write: async () => { throw new Error("clipboard denied"); },
      },
    },
  });
  const fbRes = await hFallback.tools.takeScreenshot({ downloadOnly: false });
  assert.equal(fbRes.ok, true);
  assert.equal(fbRes.mode, "download-fallback");
  assert.equal(hFallback.downloads.length, 1);
  assert.equal(hFallback.downloads[0].filename, "linzhuo-Mac-Mini-20261231-090507.png");
});

test("recording controller combines video+audio, updates HUD & pill, handles fallback and session switch/disconnect", () => {
  const createdRecorders = [];
  class FakeMediaRecorder {
    static isTypeSupported(mime) {
      return mime === "video/mp4;codecs=avc1" || mime === "video/webm;codecs=vp9,opus";
    }
    constructor(stream, opts = {}) {
      this.stream = stream;
      this.mimeType = opts.mimeType || "video/mp4;codecs=avc1";
      this.state = "inactive";
      createdRecorders.push(this);
    }
    start() {
      this.state = "recording";
    }
    stop() {
      this.state = "inactive";
      this.ondataavailable?.({ data: new FakeBlob(["chunk-1"], { type: this.mimeType }) });
      this.onstop?.();
    }
  }

  const remoteAudioTrack = createFakeTrack("audio");
  const sessionA = makeFakeSession({ key: "pc-a", name: "工作站 A" });
  const sessionB = makeFakeSession({ key: "pc-b", name: "MacBook Pro" });

  const h = createHarness({
    session: sessionA,
    getAudioTrack: (s) => (s === sessionA ? remoteAudioTrack : null),
    MediaRecorderCtor: FakeMediaRecorder,
  });

  const startRes = h.tools.startRecording();
  assert.equal(startRes.ok, true);
  assert.equal(startRes.mimeType, "video/mp4;codecs=avc1");
  assert.equal(startRes.hasAudio, true);
  assert.equal(h.tools.isRecording(), true);
  assert.equal(h.elements["#hud-record-label"].textContent, "停止录屏");
  assert.equal(h.elements["#hud-record-btn"].dataset.recording, "true");
  assert.equal(h.elements["#recording-pill"].hidden, false);
  assert.equal(createdRecorders[0].stream.getTracks().length, 2);

  // Stopping on session switch finalizes & downloads MP4, without stopping remote audio track!
  h.advanceNow(12_000);
  h.tools.onSessionChange(sessionB);
  assert.equal(h.tools.isRecording(), false);
  assert.equal(h.elements["#hud-record-label"].textContent, "录屏");
  assert.equal(h.elements["#recording-pill"].hidden, true);
  assert.equal(h.downloads.length, 1);
  assert.equal(h.downloads[0].filename, "linzhuo-工作站-A-20261231-090507.mp4");
  assert.equal(h.toasts.at(-1).msg, "录屏已保存（00:12）");
  assert.equal(remoteAudioTrack.stopped, false, "must never stop borrowed remote audio track");
  assert.equal(sessionA._videoTrack.stopped, true, "owned captureStream video track should be stopped");

  // Canvas fallback when video.captureStream is missing + auto-stop on session disconnect.
  const noCaptureSession = makeFakeSession({
    key: "safari-host",
    name: "Safari Host",
    video: { videoWidth: 1280, videoHeight: 720, readyState: 4, captureStream: undefined },
  });
  h.setActiveSession(noCaptureSession);
  const startFallback = h.tools.startRecording();
  assert.equal(startFallback.ok, true);
  assert.equal(startFallback.hasAudio, false);
  assert.equal(h.tools.isRecording(), true);

  h.advanceNow(65_000);
  h.tools.onSessionEnded(noCaptureSession);
  assert.equal(h.tools.isRecording(), false);
  assert.equal(h.downloads.length, 2);
  assert.equal(h.downloads[1].filename, "linzhuo-Safari-Host-20261231-090507.mp4");
  assert.equal(h.toasts.at(-1).msg, "录屏已保存（01:05）");
});

test("annotation controller manages drawing, tools/colors, auto-fade pruning, persistent mode, and Esc/session cleanup", () => {
  const session = makeFakeSession();
  const h = createHarness({ session });
  const canvas = h.elements["#annotation-overlay"];

  assert.equal(h.tools.isAnnotating(), false);
  assert.equal(h.tools.enterAnnotation(), true);
  assert.equal(h.tools.isAnnotating(), true);
  assert.equal(h.getReleasedCount(), 1);
  assert.equal(canvas.hidden, false);
  assert.equal(canvas.dataset.active, "true");
  assert.equal(h.elements["#annotation-toolbar"].hidden, false);
  // Overlay matches picture rect relative to screen (140-100=40, 80-50=30, 800x450 @ 2x DPR = 1600x900)
  assert.equal(canvas.style.left, "40px");
  assert.equal(canvas.style.top, "30px");
  assert.equal(canvas.width, 1600);
  assert.equal(canvas.height, 900);

  // Draw an auto-fade arrow in cyan
  h.tools.setTool("arrow");
  h.tools.setColor("#38bdf8");
  canvas.dispatch("pointerdown", { button: 0, pointerId: 7, clientX: 220, clientY: 125 });
  canvas.dispatch("pointermove", { pointerId: 7, clientX: 540, clientY: 305 });
  canvas.dispatch("pointerup", { pointerId: 7 });

  assert.equal(h.tools.getStrokes().length, 1);
  assert.equal(h.tools.getStrokes()[0].tool, "arrow");
  assert.equal(h.tools.getStrokes()[0].color, "#38bdf8");
  assert.equal(h.tools.getStrokes()[0].autoFade, true);

  // Still visible during 4s hold and mid-fade (4.6s)
  h.advanceNow(4600);
  h.flushRaf();
  assert.equal(h.tools.getStrokes().length, 1);

  // Pruned once fade completes (5.2s total)
  h.advanceNow(700);
  h.flushRaf();
  assert.equal(h.tools.getStrokes().length, 0);

  // Switch to persistent ("常驻") mode + rectangle tool + amber color
  h.tools.setAutoFade(false);
  h.tools.setTool("rect");
  h.tools.setColor("#ffcc00");
  assert.equal(h.elements["#annotation-fade-toggle"].textContent, "常驻");
  canvas.dispatch("pointerdown", { button: 0, pointerId: 8, clientX: 200, clientY: 150 });
  canvas.dispatch("pointermove", { pointerId: 8, clientX: 600, clientY: 350 });
  canvas.dispatch("pointerup", { pointerId: 8 });
  assert.equal(h.tools.getStrokes().length, 1);

  // Even 30 seconds later, persistent stroke stays intact
  h.advanceNow(30_000);
  h.tools.renderOverlay();
  assert.equal(h.tools.getStrokes().length, 1);

  // Exiting annotation hides toolbar and disables pointer-capture while preserving persistent stroke
  assert.equal(h.tools.exitAnnotation(), true);
  assert.equal(h.tools.isAnnotating(), false);
  assert.equal(h.elements["#annotation-toolbar"].hidden, true);
  assert.equal(canvas.dataset.active, undefined);
  assert.equal(canvas.hidden, false);

  // Switching/disconnecting session clears strokes and hides overlay canvas
  h.tools.onSessionChange(null);
  assert.equal(h.tools.getStrokes().length, 0);
  assert.equal(canvas.hidden, true);
});

test("index.html wires capture-tools.css and all required HUD/screen capture controls", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /<link rel="stylesheet" href="\/capture-tools\.css">/);
  assert.ok(html.indexOf("/capture-tools.css") > html.indexOf("/session-controls.css"));
  for (const id of [
    "annotation-overlay",
    "recording-pill",
    "recording-pill-time",
    "recording-stop-btn",
    "annotation-toolbar",
    "annotation-fade-toggle",
    "annotation-clear-btn",
    "annotation-exit-btn",
    "hud-capture-strip",
    "hud-screenshot-btn",
    "hud-screenshot-save-btn",
    "hud-record-btn",
    "hud-record-label",
    "hud-annotate-btn",
  ]) {
    assert.ok(html.includes(`id="${id}"`), `index.html missing #${id}`);
  }
});
