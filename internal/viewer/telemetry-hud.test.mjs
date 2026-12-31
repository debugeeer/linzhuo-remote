import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  TELEMETRY_HISTORY_CAPACITY,
  TelemetryHistory,
  classifyMetricHealth,
  computeSparklinePoints,
  drawSparkline,
  formatCodecPipelineBadges,
  formatDiagnosticSummary,
  makeTelemetryHud,
  normalizeEncoderBadge,
  normalizeTransportLabel,
  sanitizeDiagnosticText,
} from "./web/telemetry-hud.js";

const here = dirname(fileURLToPath(import.meta.url));

function createMockElement(tag = "div", extra = {}) {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    tagName: tag.toUpperCase(),
    className: "",
    hidden: false,
    textContent: "",
    title: "",
    dataset: {},
    style: {},
    children: [],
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
    replaceChildren(...nodes) {
      this.children = [...nodes];
    },
    ...extra,
  };
  return el;
}

function createMockCanvas(width = 144, height = 30) {
  const ops = [];
  const ctx = {
    ops,
    strokeStyle: "",
    fillStyle: "",
    lineWidth: 1,
    lineCap: "butt",
    lineJoin: "miter",
    save() { ops.push(["save"]); },
    restore() { ops.push(["restore"]); },
    setTransform(a, b, c, d, e, f) { ops.push(["setTransform", a, b, c, d, e, f]); },
    clearRect(x, y, w, h) { ops.push(["clearRect", x, y, w, h]); },
    beginPath() { ops.push(["beginPath"]); },
    closePath() { ops.push(["closePath"]); },
    moveTo(x, y) { ops.push(["moveTo", x, y]); },
    lineTo(x, y) { ops.push(["lineTo", x, y]); },
    arc(x, y, r, s, e) { ops.push(["arc", x, y, r, s, e]); },
    stroke() { ops.push(["stroke", this.strokeStyle]); },
    fill() { ops.push(["fill", this.fillStyle]); },
    createLinearGradient(x0, y0, x1, y1) {
      const stops = [];
      return {
        stops,
        addColorStop(offset, color) { stops.push([offset, color]); },
      };
    },
  };
  return {
    tagName: "CANVAS",
    width,
    height,
    clientWidth: width,
    clientHeight: height,
    _ctx: ctx,
    getContext(kind) {
      return kind === "2d" ? ctx : null;
    },
  };
}

function createHudHarness(overrides = {}) {
  const timers = new Map();
  let nextTimerId = 1;
  const copiedTexts = [];
  const visibilityEvents = [];

  const elements = new Map([
    ["#telemetry-status-dot", createMockElement("span")],
    ["#telemetry-device", createMockElement("span", { hidden: true })],
    ["#telemetry-copy-btn", createMockElement("button")],
    ["#telemetry-copy-label", createMockElement("span", { textContent: "复制诊断" })],
    ["#telemetry-close-btn", createMockElement("button")],
    ["#telemetry-badges", createMockElement("div")],
    ['[data-telemetry-metric="fps"]', createMockElement("div")],
    ['[data-telemetry-metric="rtt"]', createMockElement("div")],
    ['[data-telemetry-metric="bitrateMbps"]', createMockElement("div")],
    ['[data-telemetry-metric="lossPct"]', createMockElement("div")],
    ["#telemetry-fps-value", createMockElement("span", { textContent: "—" })],
    ["#telemetry-rtt-value", createMockElement("span", { textContent: "—" })],
    ["#telemetry-bitrate-value", createMockElement("span", { textContent: "—" })],
    ["#telemetry-loss-value", createMockElement("span", { textContent: "—" })],
    ["#telemetry-spark-fps", createMockCanvas(144, 30)],
    ["#telemetry-spark-rtt", createMockCanvas(144, 30)],
    ["#telemetry-spark-bitrate", createMockCanvas(144, 30)],
    ["#telemetry-spark-loss", createMockCanvas(144, 30)],
    ["#telemetry-decode-value", createMockElement("strong", { textContent: "—" })],
    ["#telemetry-sender-fps-value", createMockElement("strong", { textContent: "—" })],
    ["#telemetry-jb-value", createMockElement("strong", { textContent: "—" })],
    ["#telemetry-warning", createMockElement("div", { hidden: true })],
  ]);

  const container = createMockElement("div", {
    hidden: true,
    querySelector(selector) {
      return elements.get(selector) || null;
    },
  });

  const doc = {
    createElement: (tag) => createMockElement(tag),
    querySelector: (selector) => (selector === "#stream-telemetry" ? container : elements.get(selector) || null),
  };

  const hud = makeTelemetryHud({
    container,
    doc,
    win: { devicePixelRatio: overrides.dpr ?? 2 },
    onVisibilityChange: (v) => visibilityEvents.push(v),
    copyText: overrides.copyText ?? (async (text) => {
      copiedTexts.push(text);
      return true;
    }),
    setTimer: (fn, ms) => {
      const id = nextTimerId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimer: (id) => {
      timers.delete(id);
    },
  });

  return {
    hud,
    container,
    elements,
    copiedTexts,
    visibilityEvents,
    flushTimers() {
      const pending = [...timers.values()];
      timers.clear();
      for (const item of pending) {
        item.fn();
      }
    },
  };
}

test("TelemetryHistory enforces 60-sample ring buffer cap and computes accurate min/max/avg stats", () => {
  assert.equal(TELEMETRY_HISTORY_CAPACITY, 60);
  const hist = new TelemetryHistory();

  for (let i = 1; i <= 80; i++) {
    hist.push({
      timestamp: 1000 + i * 1000,
      fps: i,
      rtt: i * 0.5,
      bitrateMbps: i * 0.2,
      lossPct: i % 5 === 0 ? 1.5 : 0,
      decodeMs: 2 + (i % 4),
      codec: "hevc",
      chroma: "444",
      encoder: "hevc_nvenc",
      resolution: "2560×1440",
      targetFPS: 60,
      senderTxFPS: 60,
      viewerLink: "wired",
      hostLink: "wired",
      deviceName: "Studio-PC",
    });
  }

  assert.equal(hist.size, 60);
  const fpsSeries = hist.series("fps");
  assert.equal(fpsSeries.length, 60);
  assert.equal(fpsSeries[0], 21);
  assert.equal(fpsSeries[59], 80);

  const fpsStats = hist.stats("fps");
  assert.equal(fpsStats.count, 60);
  assert.equal(fpsStats.min, 21);
  assert.equal(fpsStats.max, 80);
  assert.equal(fpsStats.current, 80);
  assert.ok(Math.abs(fpsStats.avg - 50.5) < 1e-9);

  // Invalid / negative sentinels (e.g. -1 RTT or NaN) are sanitized to null without polluting min/max/avg.
  const sparse = new TelemetryHistory(10);
  sparse.push({ fps: 60, rtt: -1, bitrateMbps: 8.5, lossPct: null, decodeMs: -1 });
  sparse.push({ fps: 58, rtt: 12, bitrateMbps: NaN, lossPct: 0.25, decodeMs: 4 });
  sparse.push({ fps: 59, rtt: 18, bitrateMbps: 9.5, lossPct: 0.75, decodeMs: 6 });

  assert.deepEqual(sparse.series("rtt"), [null, 12, 18]);
  assert.deepEqual(sparse.stats("rtt"), { current: 18, min: 12, max: 18, avg: 15, count: 2 });
  assert.deepEqual(sparse.stats("bitrateMbps"), { current: 9.5, min: 8.5, max: 9.5, avg: 9, count: 2 });
  assert.deepEqual(sparse.stats("decodeMs"), { current: 6, min: 4, max: 6, avg: 5, count: 2 });

  // Warning updates & clears cleanly across ticks while stable metadata persists.
  sparse.push({ fps: 40, healthWarning: "网络延迟或丢包偏高，建议降低码率", deviceName: "Lab-Mac" });
  assert.equal(sparse.snapshot().meta.healthWarning, "网络延迟或丢包偏高，建议降低码率");
  assert.equal(sparse.snapshot().meta.deviceName, "Lab-Mac");
  sparse.push({ fps: 60, healthWarning: "" });
  assert.equal(sparse.snapshot().meta.healthWarning, "");
  assert.equal(sparse.snapshot().meta.deviceName, "Lab-Mac");

  sparse.clear();
  assert.equal(sparse.size, 0);
  assert.equal(sparse.stats("fps").count, 0);
});

test("computeSparklinePoints normalizes series, handles flat lines, single points, and null gaps", () => {
  // Empty / invalid inputs
  assert.equal(computeSparklinePoints([], 144, 30, 0, 60).hasData, false);
  assert.equal(computeSparklinePoints([null, undefined, NaN], 144, 30, 0, 60).hasData, false);
  assert.equal(computeSparklinePoints([10, 20], 0, 30, 0, 60).hasData, false);

  // Normal range 0..60 with padding=3 -> drawY in [3, 27]
  const res = computeSparklinePoints([0, 30, 60], 106, 30, 0, 60, 3);
  assert.equal(res.hasData, true);
  assert.equal(res.min, 0);
  assert.equal(res.max, 60);
  assert.equal(res.points.length, 3);
  assert.deepEqual(res.points.map((p) => [p.x, p.y]), [
    [3, 27],
    [53, 15],
    [103, 3],
  ]);

  // Dynamic expansion above maxFloor (e.g. 120 FPS exceeds 60 floor)
  const expanded = computeSparklinePoints([0, 60, 120], 106, 30, 0, 60, 3);
  assert.equal(expanded.max, 120);
  assert.equal(expanded.points[1].y, 15);
  assert.equal(expanded.points[2].y, 3);

  // Flat line at zero (0% packet loss) sits cleanly at bottom baseline without NaN
  const zeroFlat = computeSparklinePoints([0, 0, 0, 0], 106, 30, 0, 0, 3);
  assert.equal(zeroFlat.hasData, true);
  assert.ok(zeroFlat.points.every((p) => Number.isFinite(p.x) && p.y === 27));

  // Degenerate flat positive line where minFloor === maxFloor centers cleanly
  const posFlat = computeSparklinePoints([45, 45, 45], 106, 30, 45, 45, 3);
  assert.equal(posFlat.hasData, true);
  assert.ok(posFlat.points.every((p) => Number.isFinite(p.x) && p.y === 15));

  // Single sample produces valid centered x coordinate
  const single = computeSparklinePoints([60], 106, 30, 0, 60, 3);
  assert.equal(single.points.length, 1);
  assert.equal(single.points[0].x, 53);
  assert.equal(single.points[0].y, 3);

  // Sparse null gaps preserve horizontal slot indices
  const sparse = computeSparklinePoints([0, null, 60], 106, 30, 0, 60, 3);
  assert.equal(sparse.points.length, 2);
  assert.equal(sparse.points[0].x, 3);
  assert.equal(sparse.points[1].x, 103);
});

test("formatCodecPipelineBadges, normalizeEncoderBadge, and normalizeTransportLabel map all hardware pipelines", () => {
  assert.equal(normalizeEncoderBadge("hevc_nvenc").label, "NVENC");
  assert.equal(normalizeEncoderBadge("hevc_nvenc").kind, "hw");
  assert.equal(normalizeEncoderBadge("h264_videotoolbox").label, "VideoToolbox");
  assert.equal(normalizeEncoderBadge("hevc_qsv").label, "QSV");
  assert.equal(normalizeEncoderBadge("h264_amf").label, "AMF");
  assert.equal(normalizeEncoderBadge("h264_vaapi").label, "VAAPI");
  assert.equal(normalizeEncoderBadge("libx264").label, "软件编码");
  assert.equal(normalizeEncoderBadge("libx264").kind, "sw");
  assert.equal(normalizeEncoderBadge("custom-enc").label, "custom-enc");
  assert.equal(normalizeEncoderBadge(""), null);

  assert.equal(normalizeTransportLabel({ viewerLink: "wired", hostLink: "wired" }), "有线直连");
  assert.equal(normalizeTransportLabel({ viewerLink: "wifi", hostLink: "wired" }), "Wi-Fi");
  assert.equal(normalizeTransportLabel({ viewerLink: "vpn" }), "私有组网");
  assert.equal(normalizeTransportLabel({ candidateType: "srflx" }), "P2P 直连");
  assert.equal(normalizeTransportLabel({ candidateType: "relay" }), "中继连接");
  assert.equal(normalizeTransportLabel({ transport: "有线局域网" }), "有线局域网");

  const hevcBadges = formatCodecPipelineBadges({
    codec: "h265",
    chroma: "420",
    encoder: "hevc_nvenc",
    resolution: "2560×1440",
    targetFPS: 60,
    viewerLink: "wired",
    hostLink: "wired",
    protocol: "UDP",
  });
  assert.deepEqual(
    hevcBadges.map((b) => [b.id, b.text, b.tone]),
    [
      ["codec", "H.265 · 4:2:0", "hevc"],
      ["encoder", "NVENC", "hw"],
      ["resolution", "2560×1440 · 60Hz", "neutral"],
      ["transport", "有线直连", "link"],
    ],
  );

  const chroma444Badges = formatCodecPipelineBadges({
    codec: "h264",
    chroma: "444",
    encoder: "libx264",
    resolution: "1920×1080",
    viewerLink: "vpn",
  });
  assert.deepEqual(
    chroma444Badges.map((b) => [b.id, b.text, b.tone]),
    [
      ["codec", "H.264 · 4:4:4", "chroma444"],
      ["encoder", "软件编码", "sw"],
      ["resolution", "1920×1080", "neutral"],
      ["transport", "私有组网", "link"],
    ],
  );

  // When encoder and resolution are absent, those badges are omitted cleanly.
  const minimal = formatCodecPipelineBadges({ codec: "h264" });
  assert.deepEqual(minimal.map((b) => b.id), ["codec", "transport"]);
});

test("classifyMetricHealth maps FPS, RTT, packet loss, bitrate, and decode latency to health tones", () => {
  assert.equal(classifyMetricHealth("fps", 60, { targetFPS: 60 }), "good");
  assert.equal(classifyMetricHealth("fps", 45, { targetFPS: 60 }), "warn");
  assert.equal(classifyMetricHealth("fps", 20, { targetFPS: 60 }), "bad");
  assert.equal(classifyMetricHealth("fps", 60, { targetFPS: 60, stalled: true }), "bad");

  assert.equal(classifyMetricHealth("rtt", 8), "good");
  assert.equal(classifyMetricHealth("rtt", 55), "warn");
  assert.equal(classifyMetricHealth("rtt", 120), "bad");

  assert.equal(classifyMetricHealth("lossPct", 0.1), "good");
  assert.equal(classifyMetricHealth("lossPct", 1.2), "warn");
  assert.equal(classifyMetricHealth("lossPct", 3.5), "bad");

  assert.equal(classifyMetricHealth("decodeMs", 4), "good");
  assert.equal(classifyMetricHealth("decodeMs", 18), "warn");
  assert.equal(classifyMetricHealth("decodeMs", 35), "bad");
});

test("formatDiagnosticSummary produces readable stats and strips ALL tokens, URLs, IPs, and secrets", () => {
  const hist = new TelemetryHistory();
  hist.push({
    fps: 58,
    rtt: 4,
    bitrateMbps: 11.2,
    lossPct: 0.0,
    decodeMs: 3.0,
    codec: "h265",
    chroma: "444",
    encoder: "hevc_nvenc",
    decoder: "ExternalDecoder",
    resolution: "2560×1440",
    targetFPS: 60,
    senderTxFPS: 60,
    viewerLink: "wired",
    hostLink: "wired",
    protocol: "UDP",
    jitterBufferMs: 9,
    deviceName: "Workstation-A",
  });
  hist.push({
    fps: 60,
    rtt: 6,
    bitrateMbps: 13.6,
    lossPct: 0.2,
    decodeMs: 4.0,
    healthWarning: "网络延迟或丢包偏高，建议降低码率",
  });

  const cleanText = formatDiagnosticSummary(hist.snapshot());
  assert.match(cleanText, /邻桌 Linzhuo 实时性能诊断（最近 2 次采样）/);
  assert.match(cleanText, /设备: Workstation-A/);
  assert.match(cleanText, /画面: 2560×1440 · 60Hz \| 编码: H\.265 · 4:4:4 \| 编码器: NVENC \| 解码器: ExternalDecoder/);
  assert.match(cleanText, /链路: 有线直连 \(UDP\)/);
  assert.match(cleanText, /帧率: 当前 60 FPS（均值 59\.0 \/ 最低 58 \/ 最高 60）/);
  assert.match(cleanText, /延迟: 当前 6 ms（均值 5\.0 \/ 最低 4 \/ 最高 6）/);
  assert.match(cleanText, /码率: 当前 13\.6 Mbps（均值 12\.4 \/ 最低 11\.2 \/ 最高 13\.6）/);
  assert.match(cleanText, /丢包: 当前 0\.20%（均值 0\.10% \/ 最高 0\.20%）/);
  assert.match(cleanText, /解码耗时: 当前 4\.0 ms（均值 3\.5 ms） \| 发送出帧: 60 FPS \| 视频缓冲: 9 ms/);
  assert.match(cleanText, /状态: 告警 · 网络延迟或丢包偏高，建议降低码率/);

  // Adversarial secret / URL / IP injection test: ZERO leakage permitted!
  const leakySnapshot = {
    sampleCount: 5,
    invite: "lanremote://192.168.10.39:48731?t=topsecret123#deadbeefdeadbeefdeadbeefdeadbeef",
    token: "Bearer superSecretTokenValue9876543210",
    desktopKey: "desktop-secret-9999",
    meta: {
      deviceName: "Office lanremote://192.168.10.39:48731?t=secret42#aabbccddeeff00112233445566778899 100.88.1.9 [fd00::2]:48731",
      codec: "h264",
      chroma: "444",
      encoder: "h264_nvenc token=leakme999",
      decoder: "https://internal.local:8443/dec?key=abc123",
      resolution: "1920×1080",
      transport: "私有组网 mac.tailnet.ts.net:48731",
      healthWarning: "Bearer eyJhbGciOiJIUzI1NiJ91234567890abcdef0123456789 10.0.0.5 延迟偏高",
      fingerprint: "0123456789abcdef0123456789abcdef",
      ip: "192.168.1.100",
    },
    stats: hist.snapshot().stats,
  };

  const sanitized = formatDiagnosticSummary(leakySnapshot);
  assert.doesNotMatch(sanitized, /lanremote:\/\//i);
  assert.doesNotMatch(sanitized, /https?:\/\//i);
  assert.doesNotMatch(sanitized, /\b192\.168\.\d+\.\d+/);
  assert.doesNotMatch(sanitized, /\b100\.88\.1\.9\b/);
  assert.doesNotMatch(sanitized, /\b10\.0\.0\.5\b/);
  assert.doesNotMatch(sanitized, /fd00::2/i);
  assert.doesNotMatch(sanitized, /tailnet\.ts\.net/i);
  assert.doesNotMatch(sanitized, /secret|token=|key=|Bearer|deadbeef|aabbccdd|desktop-secret/i);
  // Preserves valid chroma notation and Chinese warning message!
  assert.match(sanitized, /H\.264 · 4:4:4/);
  assert.match(sanitized, /延迟偏高/);
  assert.equal(sanitizeDiagnosticText("H.265 4:4:4 / 4:2:0"), "H.265 4:4:4 / 4:2:0");
});

test("makeTelemetryHud has zero Canvas CPU overhead when hidden, renders on demand, switches sessions, and copies diagnostics", async () => {
  const h = createHudHarness({ dpr: 2 });

  // 1. Record samples while hidden -> history updates, ZERO canvas draws!
  h.hud.setActiveSession("sess-a");
  h.hud.record("sess-a", {
    fps: 60,
    rtt: 5,
    bitrateMbps: 10.5,
    lossPct: 0,
    decodeMs: 3,
    codec: "h265",
    chroma: "420",
    encoder: "hevc_nvenc",
    resolution: "2560×1440",
    targetFPS: 60,
    senderTxFPS: 60,
    jitterBufferMs: 8,
    viewerLink: "wired",
    hostLink: "wired",
    deviceName: "Desktop-A",
  });
  assert.equal(h.container.hidden, true);
  assert.equal(h.hud.getRenderCount(), 0);
  assert.equal(h.elements.get("#telemetry-spark-fps")._ctx.ops.length, 0);
  assert.equal(h.hud.getHistory("sess-a").size, 1);

  // 2. Show HUD -> draws crisp DPR-scaled sparklines & populates all readouts + badges!
  h.hud.setVisible(true);
  assert.equal(h.container.hidden, false);
  assert.equal(h.hud.getRenderCount(), 1);
  assert.equal(h.elements.get("#telemetry-fps-value").textContent, "60");
  assert.equal(h.elements.get("#telemetry-rtt-value").textContent, "5 ms");
  assert.equal(h.elements.get("#telemetry-bitrate-value").textContent, "10.5");
  assert.equal(h.elements.get("#telemetry-loss-value").textContent, "0.00%");
  assert.equal(h.elements.get("#telemetry-decode-value").textContent, "3.0 ms");
  assert.equal(h.elements.get("#telemetry-sender-fps-value").textContent, "60 FPS");
  assert.equal(h.elements.get("#telemetry-jb-value").textContent, "8 ms");
  assert.equal(h.elements.get("#telemetry-device").textContent, "Desktop-A");
  assert.equal(h.elements.get("#telemetry-warning").hidden, true);
  assert.equal(h.elements.get("#telemetry-badges").children.length, 4);

  const fpsCanvas = h.elements.get("#telemetry-spark-fps");
  assert.equal(fpsCanvas.width, 288); // 144 * 2 DPR
  assert.equal(fpsCanvas.height, 60); // 30 * 2 DPR
  assert.ok(fpsCanvas._ctx.ops.some((op) => op[0] === "stroke" && op[1] === "#30d158"));

  // 3. Record into background session B -> must NOT re-render active session A!
  h.hud.record("sess-b", {
    fps: 24,
    rtt: 135,
    bitrateMbps: 2.4,
    lossPct: 3.2,
    decodeMs: 28,
    codec: "h264",
    chroma: "444",
    encoder: "h264_videotoolbox",
    resolution: "1920×1080",
    targetFPS: 60,
    viewerLink: "wifi",
    healthWarning: "网络延迟或丢包偏高，建议降低码率",
    deviceName: "MacBook-B",
  });
  assert.equal(h.hud.getRenderCount(), 1);

  // 4. Switch active session to B -> displays B's history, amber/red tones, and health warning!
  h.hud.setActiveSession("sess-b");
  assert.equal(h.hud.getRenderCount(), 2);
  assert.equal(h.elements.get("#telemetry-device").textContent, "MacBook-B");
  assert.equal(h.elements.get("#telemetry-rtt-value").textContent, "135 ms");
  assert.equal(h.elements.get('[data-telemetry-metric="rtt"]').dataset.tone, "bad");
  assert.equal(h.elements.get("#telemetry-warning").hidden, false);
  assert.equal(h.elements.get("#telemetry-warning").textContent, "网络延迟或丢包偏高，建议降低码率");
  assert.equal(h.container.dataset.warn, "true");

  // 5. One-click copy diagnostic summary gives inline "已复制" feedback and resets on timer.
  const copyRes = await h.hud.copyDiagnostic();
  assert.equal(copyRes.ok, true);
  assert.equal(h.copiedTexts.length, 1);
  assert.match(h.copiedTexts[0], /MacBook-B/);
  assert.match(h.copiedTexts[0], /H\.264 · 4:4:4/);
  assert.match(h.copiedTexts[0], /VideoToolbox/);
  assert.equal(h.elements.get("#telemetry-copy-label").textContent, "已复制");
  assert.equal(h.elements.get("#telemetry-copy-btn").dataset.copied, "true");

  h.flushTimers();
  assert.equal(h.elements.get("#telemetry-copy-label").textContent, "复制诊断");
  assert.equal(h.elements.get("#telemetry-copy-btn").dataset.copied, undefined);

  // 6. Close button hides overlay and notifies parent visibility handler.
  h.elements.get("#telemetry-close-btn").dispatch("click", { stopPropagation() {} });
  assert.equal(h.hud.isVisible(), false);
  assert.equal(h.container.hidden, true);
  assert.deepEqual(h.visibilityEvents, [false]);

  // 7. Clear session removes ring buffer cleanly.
  h.hud.clearSession("sess-b");
  assert.equal(h.hud.getHistory("sess-b"), null);
  assert.ok(h.hud.getHistory("sess-a") !== null);
});

test("drawSparkline handles empty canvas and single/multi-point DPR rendering cleanly", () => {
  const canvas = createMockCanvas(120, 28);
  assert.equal(drawSparkline(null, [10, 20]), false);
  assert.equal(drawSparkline(canvas, [], { win: { devicePixelRatio: 1 } }), true);
  assert.equal(drawSparkline(canvas, [40, 50, 60], { tone: "warn", minFloor: 0, maxFloor: 60, win: { devicePixelRatio: 2 } }), true);
  assert.equal(canvas.width, 240);
  assert.equal(canvas.height, 56);
  assert.ok(canvas._ctx.ops.some((op) => op[0] === "stroke" && op[1] === "#ff9f0a"));
});

test("index.html and telemetry-hud.css wire Pro Telemetry HUD cleanly with zero backdrop-filter over video", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  const css = readFileSync(join(here, "web", "telemetry-hud.css"), "utf8");

  assert.match(html, /<link rel="stylesheet" href="\/telemetry-hud\.css">/);
  assert.ok(html.indexOf("/telemetry-hud.css") > html.indexOf("/capture-tools.css"));

  // Preserve existing #stats and #stream-telemetry IDs cleanly.
  assert.match(html, /id="stats"/);
  assert.match(html, /id="stream-telemetry"[^>]*data-viewer-ui/);

  for (const id of [
    "telemetry-status-dot",
    "telemetry-device",
    "telemetry-copy-btn",
    "telemetry-copy-label",
    "telemetry-close-btn",
    "telemetry-badges",
    "telemetry-metrics",
    "telemetry-fps-value",
    "telemetry-rtt-value",
    "telemetry-bitrate-value",
    "telemetry-loss-value",
    "telemetry-spark-fps",
    "telemetry-spark-rtt",
    "telemetry-spark-bitrate",
    "telemetry-spark-loss",
    "telemetry-footer",
    "telemetry-decode-value",
    "telemetry-sender-fps-value",
    "telemetry-jb-value",
    "telemetry-warning",
  ]) {
    assert.ok(html.includes(`id="${id}"`), `index.html missing #${id}`);
  }

  // Strictly zero backdrop-filter blur over video.
  assert.match(css, /backdrop-filter:\s*none/);
  assert.doesNotMatch(css, /backdrop-filter:\s*blur\(/i);
});
