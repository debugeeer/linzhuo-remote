// Pro Real-Time Performance Telemetry Sparkline Overlay (Parsec / Moonlight style).
// Maintains per-session rolling 60-sample history, hardware pipeline badges,
// crisp DPR-scaled Canvas sparklines, and sanitized one-click diagnostic summaries.

import { normalizeChromaMode, normalizeCodecName } from "./video-codec.js";

export const TELEMETRY_HISTORY_CAPACITY = 60;

export const TELEMETRY_METRICS = Object.freeze([
  "fps",
  "rtt",
  "bitrateMbps",
  "lossPct",
  "decodeMs",
]);

export const SPARKLINE_PALETTE = Object.freeze({
  good: Object.freeze({
    stroke: "#30d158",
    fillTop: "rgba(48, 209, 88, 0.30)",
    fillBottom: "rgba(48, 209, 88, 0.02)",
    glow: "rgba(48, 209, 88, 0.28)",
  }),
  warn: Object.freeze({
    stroke: "#ff9f0a",
    fillTop: "rgba(255, 159, 10, 0.30)",
    fillBottom: "rgba(255, 159, 10, 0.02)",
    glow: "rgba(255, 159, 10, 0.30)",
  }),
  bad: Object.freeze({
    stroke: "#ff453a",
    fillTop: "rgba(255, 69, 58, 0.34)",
    fillBottom: "rgba(255, 69, 58, 0.03)",
    glow: "rgba(255, 69, 58, 0.34)",
  }),
  neutral: Object.freeze({
    stroke: "#38bdf8",
    fillTop: "rgba(56, 189, 248, 0.26)",
    fillBottom: "rgba(56, 189, 248, 0.02)",
    glow: "rgba(56, 189, 248, 0.26)",
  }),
});

const COPY_FEEDBACK_MS = 1800;

function toNonNegativeNumber(value) {
  if (value === null || value === undefined || value === "") {
    return null;
  }
  const num = Number(value);
  return Number.isFinite(num) && num >= 0 ? num : null;
}

function toPositiveNumber(value) {
  if (value === null || value === undefined || value === "") {
    return null;
  }
  const num = Number(value);
  return Number.isFinite(num) && num > 0 ? num : null;
}

function cleanShortString(value, maxLen = 64) {
  if (typeof value !== "string") {
    return "";
  }
  return value.replace(/[\r\n\t]+/g, " ").trim().slice(0, maxLen);
}

/**
 * Strips URLs, IP addresses, host:port strings, and secret/token parameters
 * so exported diagnostic text never leaks credentials or network addresses.
 */
export function sanitizeDiagnosticText(value, fallback = "") {
  if (typeof value !== "string") {
    return fallback;
  }
  let text = value.replace(/[\r\n\t]+/g, " ").trim();
  if (!text) {
    return fallback;
  }
  // Strip any URI/URL (lanremote://, http://, https://, ws://, wss://, etc.).
  text = text.replace(/\b[a-z][a-z0-9+.-]*:\/\/\S+/gi, "");
  // Strip Authorization / custom header tokens.
  text = text.replace(/\b(?:Bearer|Basic|X-LanRemote-[A-Za-z-]+)\s+[^\s;,]+/gi, "");
  // Strip query-like secret parameters (token=, key=, t=, fp=, desktop=, etc.).
  text = text.replace(/(?:[?&]|\b)(?:token|access_token|secret|key|desktop|t|fp|fingerprint|auth|password|passwd|session_key)=[^\s&#;,]+/gi, "");
  // Strip bracketed IPv6 literals with optional port.
  text = text.replace(/\[[0-9a-fA-F:]+\](?::\d{1,5})?/g, "");
  // Strip bare IPv6 literals (with :: or 3+ colons, preserving 4:4:4 / 4:2:0 / hh:mm:ss).
  text = text.replace(/\b(?:[0-9a-fA-F]{0,4}::[0-9a-fA-F:]{1,35}|[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{1,4}){3,7})\b/g, "");
  // Strip IPv4 addresses with optional port.
  text = text.replace(/\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?::\d{1,5})?\b/g, "");
  // Strip dotted host:port endpoints (e.g. mac.tailnet.ts.net:48731).
  text = text.replace(/\b[a-z0-9-]+(?:\.[a-z0-9-]+)+:\d{2,5}\b/gi, "");
  // Strip standalone long hex hashes/fingerprints (24+ hex chars).
  text = text.replace(/\b[0-9a-fA-F]{24,}\b/g, "");
  // Strip standalone long opaque secret tokens (32+ chars containing both letters and digits).
  text = text.replace(/\b(?=[A-Za-z0-9_-]{32,}\b)(?=.*[A-Za-z])(?=.*\d)[A-Za-z0-9_-]+\b/g, "");
  // Collapse leftover punctuation/spacing artifacts.
  text = text.replace(/\(\s*\)|\[\s*\]/g, "").replace(/\s{2,}/g, " ").replace(/^[-,:;@#/\s]+|[-,:;@#/\s]+$/g, "").trim();
  return text || fallback;
}

/**
 * Normalizes a raw codec string into a crisp display label ("H.265" / "H.264").
 */
export function formatCodecDisplay(codec) {
  const normalized = normalizeCodecName(codec);
  if (normalized === "h265") return "H.265";
  if (normalized === "h264") return "H.264";
  const raw = cleanShortString(codec, 24);
  if (!raw) return "H.264";
  if (/av1/i.test(raw)) return "AV1";
  if (/vp9/i.test(raw)) return "VP9";
  return raw.toUpperCase();
}

/**
 * Normalizes a chroma mode string into "4:4:4" or "4:2:0".
 */
export function formatChromaDisplay(chroma) {
  const raw = String(chroma || "").trim().toLowerCase();
  if (raw === "4:4:4" || normalizeChromaMode(raw) === "444") {
    return "4:4:4";
  }
  if (raw === "4:2:0" || normalizeChromaMode(raw) === "420") {
    return "4:2:0";
  }
  return "4:2:0";
}

/**
 * Normalizes sender-reported encoder names (e.g. hevc_nvenc, h264_videotoolbox,
 * libx264) into concise hardware/software pipeline badges.
 */
export function normalizeEncoderBadge(rawEncoder) {
  const cleaned = cleanShortString(rawEncoder, 48);
  if (!cleaned) {
    return null;
  }
  const low = cleaned.toLowerCase();
  if (low.includes("nvenc")) {
    return { label: "NVENC", kind: "hw", raw: cleaned };
  }
  if (low.includes("videotoolbox") || low.includes("sck")) {
    return { label: "VideoToolbox", kind: "hw", raw: cleaned };
  }
  if (low.includes("qsv") || low.includes("quicksync")) {
    return { label: "QSV", kind: "hw", raw: cleaned };
  }
  if (low.includes("amf")) {
    return { label: "AMF", kind: "hw", raw: cleaned };
  }
  if (low.includes("vaapi")) {
    return { label: "VAAPI", kind: "hw", raw: cleaned };
  }
  if (low.includes("mediacodec")) {
    return { label: "MediaCodec", kind: "hw", raw: cleaned };
  }
  if (low.includes("_mf") || low === "mf" || low.includes("mediafoundation")) {
    return { label: "MediaFoundation", kind: "hw", raw: cleaned };
  }
  if (
    low.includes("libx264") ||
    low.includes("libx265") ||
    low === "x264" ||
    low === "x265" ||
    low.includes("openh264") ||
    low.includes("software") ||
    low === "sw" ||
    cleaned === "软件编码"
  ) {
    return { label: "软件编码", kind: "sw", raw: cleaned };
  }
  return { label: cleaned, kind: "unknown", raw: cleaned };
}

/**
 * Derives a concise Chinese transport/link label from explicit transport or
 * viewerLink / hostLink / ICE candidate type signals.
 */
export function normalizeTransportLabel(meta = {}) {
  const explicit = cleanShortString(meta?.transport, 32);
  if (explicit) {
    return explicit;
  }
  const viewerLink = String(meta?.viewerLink || "").trim().toLowerCase();
  const hostLink = String(meta?.hostLink || "").trim().toLowerCase();
  const candidateType = String(meta?.candidateType || "").trim().toLowerCase();

  if (viewerLink === "vpn" || hostLink === "vpn") {
    return "私有组网";
  }
  if (candidateType === "relay") {
    return "中继连接";
  }
  if (viewerLink === "routed" || hostLink === "routed" || candidateType === "srflx" || candidateType === "prflx") {
    return "P2P 直连";
  }
  if (viewerLink === "wifi" || hostLink === "wifi") {
    return "Wi-Fi";
  }
  if (viewerLink === "wired" && (hostLink === "wired" || !hostLink)) {
    return "有线直连";
  }
  if (viewerLink === "wired" || hostLink === "wired") {
    return "有线局域网";
  }
  if (viewerLink === "virtual" || hostLink === "virtual") {
    return "虚拟网卡";
  }
  return "局域网直连";
}

/**
 * Formats the top hardware-pipeline badge strip for `#stream-telemetry`.
 * Returns an ordered array of `{ id, text, tone, title }` items.
 */
export function formatCodecPipelineBadges(meta = {}) {
  const badges = [];
  const codec = formatCodecDisplay(meta?.codec);
  const chroma = formatChromaDisplay(meta?.chroma);
  badges.push({
    id: "codec",
    text: `${codec} · ${chroma}`,
    tone: chroma === "4:4:4" ? "chroma444" : (codec === "H.265" ? "hevc" : "default"),
    title: `视频编码 ${codec}，色度采样 ${chroma}`,
  });

  const enc = normalizeEncoderBadge(meta?.encoder);
  if (enc) {
    badges.push({
      id: "encoder",
      text: enc.label,
      tone: enc.kind === "hw" ? "hw" : (enc.kind === "sw" ? "sw" : "default"),
      title: enc.raw && enc.raw !== enc.label ? `被控端编码器：${enc.raw}` : `被控端编码器：${enc.label}`,
    });
  }

  const res = cleanShortString(meta?.resolution, 32);
  const targetFPS = toPositiveNumber(meta?.targetFPS);
  if (res && res !== "等待画面") {
    badges.push({
      id: "resolution",
      text: targetFPS ? `${res} · ${Math.round(targetFPS)}Hz` : res,
      tone: "neutral",
      title: targetFPS ? `画面分辨率 ${res}，目标帧率 ${Math.round(targetFPS)}Hz` : `画面分辨率 ${res}`,
    });
  }

  const transport = normalizeTransportLabel(meta);
  if (transport) {
    const proto = cleanShortString(meta?.protocol, 12).toUpperCase();
    badges.push({
      id: "transport",
      text: transport,
      tone: transport === "中继连接" ? "warn" : "link",
      title: proto ? `传输链路：${transport}（${proto}）` : `传输链路：${transport}`,
    });
  }

  return badges;
}

/**
 * Classifies a metric sample into a health color tone:
 * "good" (green), "warn" (amber), "bad" (red), or "neutral" (cyan/idle).
 */
export function classifyMetricHealth(metric, value, context = {}) {
  const num = toNonNegativeNumber(value);
  if (num === null) {
    return "neutral";
  }
  switch (metric) {
    case "fps": {
      if (context.stalled) return "bad";
      const target = toPositiveNumber(context.targetFPS) || 60;
      const ratio = num / target;
      if (ratio >= 0.85 || num >= target - 4) return "good";
      if (ratio >= 0.55) return "warn";
      return "bad";
    }
    case "rtt": {
      if (num <= 30) return "good";
      if (num <= 80) return "warn";
      return "bad";
    }
    case "lossPct": {
      if (num < 0.5) return "good";
      if (num < 2.0) return "warn";
      return "bad";
    }
    case "bitrateMbps": {
      if (context.stalled && num === 0) return "bad";
      if (num <= 0) return "warn";
      if (context.perfLevel > 0) return "warn";
      return "good";
    }
    case "decodeMs": {
      if (num <= 12) return "good";
      if (num <= 25) return "warn";
      return "bad";
    }
    default:
      return "neutral";
  }
}

/**
 * Computes normalized (x, y) Canvas coordinates for a sparkline series.
 * Handles sparse nulls, single samples, flat lines, and custom min/max floors
 * without ever producing NaN or Infinity.
 */
export function computeSparklinePoints(values, width, height, minFloor = 0, maxFloor = 1, padding = 3) {
  const w = Number(width);
  const h = Number(height);
  if (!Array.isArray(values) || !Number.isFinite(w) || !Number.isFinite(h) || w <= 0 || h <= 0) {
    return { points: [], min: minFloor, max: maxFloor, hasData: false };
  }
  const pad = Math.min(Math.max(0, Number(padding) || 0), Math.min(w, h) / 4);
  const drawW = Math.max(1, w - pad * 2);
  const drawH = Math.max(1, h - pad * 2);

  const valid = [];
  for (let i = 0; i < values.length; i++) {
    const v = values[i];
    if (typeof v === "number" && Number.isFinite(v)) {
      valid.push({ index: i, value: v });
    }
  }
  if (valid.length === 0) {
    return {
      points: [],
      min: Number.isFinite(minFloor) ? minFloor : 0,
      max: Number.isFinite(maxFloor) ? maxFloor : 1,
      hasData: false,
    };
  }

  let dataMin = valid[0].value;
  let dataMax = valid[0].value;
  for (let i = 1; i < valid.length; i++) {
    if (valid[i].value < dataMin) dataMin = valid[i].value;
    if (valid[i].value > dataMax) dataMax = valid[i].value;
  }

  const lo = Number.isFinite(minFloor) ? Math.min(minFloor, dataMin) : dataMin;
  const hi = Number.isFinite(maxFloor) ? Math.max(maxFloor, dataMax) : dataMax;
  const span = hi - lo;
  const totalSlots = values.length;

  const points = valid.map(({ index, value }) => {
    const x = totalSlots <= 1
      ? pad + drawW / 2
      : pad + (index / (totalSlots - 1)) * drawW;
    let y;
    if (span <= 0) {
      // Degenerate flat-line where min === max: zero rests on bottom baseline,
      // positive constant centers cleanly inside the sparkline band.
      y = value === 0 ? (pad + drawH) : (pad + drawH / 2);
    } else {
      const ratio = Math.min(1, Math.max(0, (value - lo) / span));
      y = pad + drawH * (1 - ratio);
    }
    return {
      x: Number(x.toFixed(2)),
      y: Number(y.toFixed(2)),
      value,
      index,
    };
  });

  return {
    points,
    min: lo,
    max: hi,
    hasData: true,
  };
}

/**
 * Rolling ring buffer storing up to `capacity` (default 60) telemetry samples
 * plus the latest pipeline/session metadata.
 */
export class TelemetryHistory {
  constructor(capacity = TELEMETRY_HISTORY_CAPACITY) {
    const cap = Number.isInteger(capacity) && capacity >= 1 ? capacity : TELEMETRY_HISTORY_CAPACITY;
    this.capacity = cap;
    this._samples = [];
    this._updatedAt = 0;
    this._meta = this._createEmptyMeta();
  }

  _createEmptyMeta() {
    return {
      codec: "H.264",
      chroma: "4:2:0",
      encoder: "",
      decoder: "",
      resolution: "",
      targetFPS: null,
      senderTxFPS: null,
      transport: "",
      viewerLink: "",
      hostLink: "",
      candidateType: "",
      protocol: "",
      linkSummary: "",
      jitterBufferMs: null,
      audioJitterBufferMs: null,
      capMbps: null,
      maxMbps: null,
      perfLevel: 0,
      stalled: false,
      healthWarning: "",
      deviceName: "",
    };
  }

  get size() {
    return this._samples.length;
  }

  push(sample = {}) {
    if (!sample || typeof sample !== "object") {
      return this;
    }
    const ts = Number.isFinite(sample.timestamp) ? sample.timestamp : Date.now();
    const entry = {
      timestamp: ts,
      fps: toNonNegativeNumber(sample.fps),
      rtt: toNonNegativeNumber(sample.rtt),
      bitrateMbps: toNonNegativeNumber(sample.bitrateMbps),
      lossPct: toNonNegativeNumber(sample.lossPct),
      decodeMs: toNonNegativeNumber(sample.decodeMs),
    };
    this._samples.push(entry);
    if (this._samples.length > this.capacity) {
      this._samples.splice(0, this._samples.length - this.capacity);
    }
    this._updatedAt = ts;
    this.updateMeta(sample);
    return this;
  }

  updateMeta(meta = {}) {
    if (!meta || typeof meta !== "object") {
      return this;
    }
    if (meta.codec) {
      this._meta.codec = formatCodecDisplay(meta.codec);
    }
    if (meta.chroma) {
      this._meta.chroma = formatChromaDisplay(meta.chroma);
    }
    if (typeof meta.encoder === "string") {
      const cleaned = cleanShortString(meta.encoder, 48);
      if (cleaned) this._meta.encoder = cleaned;
    }
    if (typeof meta.decoder === "string") {
      const cleaned = cleanShortString(meta.decoder, 64);
      if (cleaned) this._meta.decoder = cleaned;
    }
    if (typeof meta.resolution === "string") {
      const cleaned = cleanShortString(meta.resolution, 32);
      if (cleaned && cleaned !== "等待画面") this._meta.resolution = cleaned;
    }
    if (meta.targetFPS !== undefined) {
      const target = toPositiveNumber(meta.targetFPS);
      if (target !== null) this._meta.targetFPS = target;
    }
    if (meta.senderTxFPS !== undefined) {
      this._meta.senderTxFPS = toNonNegativeNumber(meta.senderTxFPS);
    }
    if (typeof meta.transport === "string") {
      const cleaned = cleanShortString(meta.transport, 32);
      if (cleaned) this._meta.transport = cleaned;
    }
    if (typeof meta.viewerLink === "string") {
      this._meta.viewerLink = cleanShortString(meta.viewerLink, 24);
    }
    if (typeof meta.hostLink === "string") {
      this._meta.hostLink = cleanShortString(meta.hostLink, 24);
    }
    if (typeof meta.candidateType === "string") {
      this._meta.candidateType = cleanShortString(meta.candidateType, 24);
    }
    if (typeof meta.protocol === "string") {
      const cleaned = cleanShortString(meta.protocol, 12).toUpperCase();
      if (cleaned) this._meta.protocol = cleaned;
    }
    if (typeof meta.linkSummary === "string") {
      const cleaned = cleanShortString(meta.linkSummary, 48);
      if (cleaned) this._meta.linkSummary = cleaned;
    }
    if (meta.jitterBufferMs !== undefined) {
      this._meta.jitterBufferMs = toNonNegativeNumber(meta.jitterBufferMs);
    }
    if (meta.audioJitterBufferMs !== undefined) {
      this._meta.audioJitterBufferMs = toNonNegativeNumber(meta.audioJitterBufferMs);
    }
    if (meta.capMbps !== undefined) {
      this._meta.capMbps = toPositiveNumber(meta.capMbps);
    }
    if (meta.maxMbps !== undefined) {
      this._meta.maxMbps = toPositiveNumber(meta.maxMbps);
    }
    if (meta.perfLevel !== undefined && Number.isFinite(Number(meta.perfLevel))) {
      this._meta.perfLevel = Math.max(0, Math.round(Number(meta.perfLevel)));
    }
    if (meta.stalled !== undefined) {
      this._meta.stalled = Boolean(meta.stalled);
    }
    if (meta.healthWarning !== undefined) {
      this._meta.healthWarning = typeof meta.healthWarning === "string"
        ? cleanShortString(meta.healthWarning, 120)
        : "";
    }
    if (typeof meta.deviceName === "string") {
      const cleaned = cleanShortString(meta.deviceName, 64);
      if (cleaned) this._meta.deviceName = cleaned;
    }
    return this;
  }

  series(metric) {
    if (!TELEMETRY_METRICS.includes(metric)) {
      return [];
    }
    return this._samples.map((item) => item[metric]);
  }

  stats(metric) {
    if (!TELEMETRY_METRICS.includes(metric)) {
      return { current: null, min: null, max: null, avg: null, count: 0 };
    }
    let min = Infinity;
    let max = -Infinity;
    let sum = 0;
    let count = 0;
    let current = null;
    for (const sample of this._samples) {
      const val = sample[metric];
      if (typeof val === "number" && Number.isFinite(val)) {
        if (val < min) min = val;
        if (val > max) max = val;
        sum += val;
        count += 1;
        current = val;
      }
    }
    if (count === 0) {
      return { current: null, min: null, max: null, avg: null, count: 0 };
    }
    return {
      current,
      min,
      max,
      avg: sum / count,
      count,
    };
  }

  snapshot() {
    const series = {};
    const stats = {};
    for (const metric of TELEMETRY_METRICS) {
      series[metric] = this.series(metric);
      stats[metric] = this.stats(metric);
    }
    return {
      sampleCount: this._samples.length,
      capacity: this.capacity,
      updatedAt: this._updatedAt,
      meta: {
        ...this._meta,
        transport: normalizeTransportLabel(this._meta),
      },
      series,
      stats,
    };
  }

  clear() {
    this._samples = [];
    this._updatedAt = 0;
    this._meta = this._createEmptyMeta();
  }
}

function formatNum(value, digits = 0) {
  if (typeof value !== "number" || !Number.isFinite(value)) {
    return "—";
  }
  return digits > 0 ? value.toFixed(digits) : String(Math.round(value));
}

function formatMetricStatLine(label, stat, unit, digits = 0, includeMin = true) {
  if (!stat || stat.count === 0 || stat.current === null) {
    return `${label}: 采样中`;
  }
  const suffix = unit ? (unit === "%" ? "%" : ` ${unit}`) : "";
  const pct = unit === "%" ? "%" : "";
  const cur = `${formatNum(stat.current, digits)}${suffix}`;
  const avgDigits = digits > 0 ? digits : 1;
  const parts = [`均值 ${formatNum(stat.avg, avgDigits)}${pct}`];
  if (includeMin) {
    parts.push(`最低 ${formatNum(stat.min, digits)}${pct}`);
  }
  parts.push(`最高 ${formatNum(stat.max, digits)}${pct}`);
  return `${label}: 当前 ${cur}（${parts.join(" / ")}）`;
}

/**
 * Formats a clean, readable plain-text diagnostic report from a TelemetryHistory
 * snapshot. Strictly strips URLs, IPs, tokens, and secrets.
 */
export function formatDiagnosticSummary(snapshot) {
  const safeSnap = snapshot && typeof snapshot === "object" ? snapshot : {};
  const meta = safeSnap.meta && typeof safeSnap.meta === "object" ? safeSnap.meta : {};
  const stats = safeSnap.stats && typeof safeSnap.stats === "object" ? safeSnap.stats : {};
  const sampleCount = Number.isFinite(safeSnap.sampleCount) ? Math.max(0, Math.round(safeSnap.sampleCount)) : 0;

  const deviceName = sanitizeDiagnosticText(meta.deviceName, "远程设备");
  const codec = formatCodecDisplay(meta.codec);
  const chroma = formatChromaDisplay(meta.chroma);
  const encBadge = normalizeEncoderBadge(meta.encoder);
  const encoderText = encBadge ? sanitizeDiagnosticText(encBadge.label, "未报告") : "未报告";
  const decoderText = sanitizeDiagnosticText(meta.decoder, "未报告");
  const resolution = sanitizeDiagnosticText(meta.resolution, "等待画面");
  const targetFPS = toPositiveNumber(meta.targetFPS);
  const screenDesc = targetFPS && resolution !== "等待画面"
    ? `${resolution} · ${Math.round(targetFPS)}Hz`
    : resolution;
  const transport = sanitizeDiagnosticText(normalizeTransportLabel(meta), "局域网直连");
  const proto = cleanShortString(meta.protocol, 12).toUpperCase();
  const linkLine = proto ? `${transport} (${proto})` : transport;

  const decodeStat = stats.decodeMs;
  const decodeParts = [];
  if (decodeStat && decodeStat.count > 0 && decodeStat.current !== null) {
    decodeParts.push(`解码耗时: 当前 ${formatNum(decodeStat.current, 1)} ms（均值 ${formatNum(decodeStat.avg, 1)} ms）`);
  } else {
    decodeParts.push("解码耗时: —");
  }
  const senderFPS = toNonNegativeNumber(meta.senderTxFPS);
  if (senderFPS !== null) {
    decodeParts.push(`发送出帧: ${Math.round(senderFPS)} FPS`);
  }
  const jbMs = toNonNegativeNumber(meta.jitterBufferMs);
  if (jbMs !== null) {
    decodeParts.push(`视频缓冲: ${Math.round(jbMs)} ms`);
  }

  const warning = sanitizeDiagnosticText(meta.healthWarning, "");
  const statusLine = warning
    ? `状态: 告警 · ${warning}`
    : (meta.stalled ? "状态: 告警 · 解码卡顿" : "状态: 流畅稳定");

  const lines = [
    `邻桌 Linzhuo 实时性能诊断（最近 ${sampleCount} 次采样）`,
    `设备: ${deviceName}`,
    `画面: ${screenDesc} | 编码: ${codec} · ${chroma} | 编码器: ${encoderText} | 解码器: ${decoderText}`,
    `链路: ${linkLine}`,
    formatMetricStatLine("帧率", stats.fps, "FPS", 0, true),
    formatMetricStatLine("延迟", stats.rtt, "ms", 0, true),
    formatMetricStatLine("码率", stats.bitrateMbps, "Mbps", 1, true),
    formatMetricStatLine("丢包", stats.lossPct, "%", 2, false),
    decodeParts.join(" | "),
    statusLine,
  ];

  return lines.join("\n");
}

/**
 * Draws a crisp DPR-scaled anti-aliased sparkline onto a 2D canvas.
 */
export function drawSparkline(canvas, values, options = {}) {
  if (!canvas || typeof canvas.getContext !== "function") {
    return false;
  }
  const ctx = canvas.getContext("2d");
  if (!ctx) {
    return false;
  }
  const win = options.win ?? globalThis.window;
  const cssW = Math.max(40, Math.round(canvas.clientWidth || options.width || 144));
  const cssH = Math.max(18, Math.round(canvas.clientHeight || options.height || 30));
  const dpr = Math.min(3, Math.max(1, Number(win?.devicePixelRatio) || 1));
  const pixelW = Math.round(cssW * dpr);
  const pixelH = Math.round(cssH * dpr);

  if (canvas.width !== pixelW) {
    canvas.width = pixelW;
  }
  if (canvas.height !== pixelH) {
    canvas.height = pixelH;
  }

  if (typeof ctx.setTransform === "function") {
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  } else if (typeof ctx.scale === "function") {
    ctx.scale(dpr, dpr);
  }

  ctx.clearRect(0, 0, cssW, cssH);

  // Subtle horizontal midpoint guide line.
  const midY = Math.round(cssH / 2) + 0.5;
  ctx.save?.();
  ctx.beginPath();
  ctx.strokeStyle = "rgba(255, 255, 255, 0.06)";
  ctx.lineWidth = 1;
  ctx.moveTo(2, midY);
  ctx.lineTo(cssW - 2, midY);
  ctx.stroke();
  ctx.restore?.();

  const tone = options.tone && SPARKLINE_PALETTE[options.tone] ? options.tone : "neutral";
  const palette = SPARKLINE_PALETTE[tone];
  const minFloor = options.minFloor ?? 0;
  const maxFloor = options.maxFloor ?? 1;
  const { points, hasData } = computeSparklinePoints(values, cssW, cssH, minFloor, maxFloor, 3);

  if (!hasData || points.length === 0) {
    return true;
  }

  const baselineY = cssH - 1;
  const buildFillStyle = () => {
    if (typeof ctx.createLinearGradient === "function") {
      const grad = ctx.createLinearGradient(0, 0, 0, cssH);
      grad.addColorStop(0, palette.fillTop);
      grad.addColorStop(1, palette.fillBottom);
      return grad;
    }
    return palette.fillTop;
  };

  if (points.length === 1) {
    const pt = points[0];
    const startX = 3;
    const endX = cssW - 4;
    ctx.save?.();
    ctx.beginPath();
    ctx.moveTo(startX, pt.y);
    ctx.lineTo(endX, pt.y);
    ctx.lineTo(endX, baselineY);
    ctx.lineTo(startX, baselineY);
    ctx.closePath();
    ctx.fillStyle = buildFillStyle();
    ctx.fill();

    ctx.beginPath();
    ctx.moveTo(startX, pt.y);
    ctx.lineTo(endX, pt.y);
    ctx.strokeStyle = palette.stroke;
    ctx.lineWidth = 1.6;
    ctx.lineCap = "round";
    ctx.stroke();

    ctx.beginPath();
    ctx.arc(endX, pt.y, 2.3, 0, Math.PI * 2);
    ctx.fillStyle = palette.stroke;
    ctx.fill();
    ctx.restore?.();
    return true;
  }

  // Area fill underneath sparkline.
  ctx.save?.();
  ctx.beginPath();
  ctx.moveTo(points[0].x, points[0].y);
  for (let i = 1; i < points.length; i++) {
    ctx.lineTo(points[i].x, points[i].y);
  }
  ctx.lineTo(points[points.length - 1].x, baselineY);
  ctx.lineTo(points[0].x, baselineY);
  ctx.closePath();
  ctx.fillStyle = buildFillStyle();
  ctx.fill();

  // Crisp anti-aliased line stroke.
  ctx.beginPath();
  ctx.moveTo(points[0].x, points[0].y);
  for (let i = 1; i < points.length; i++) {
    ctx.lineTo(points[i].x, points[i].y);
  }
  ctx.strokeStyle = palette.stroke;
  ctx.lineWidth = 1.6;
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  ctx.stroke();

  // Subtle glow + endpoint dot for latest reading.
  const last = points[points.length - 1];
  ctx.beginPath();
  ctx.arc(last.x, last.y, 4.2, 0, Math.PI * 2);
  ctx.fillStyle = palette.glow;
  ctx.fill();

  ctx.beginPath();
  ctx.arc(last.x, last.y, 2.2, 0, Math.PI * 2);
  ctx.fillStyle = palette.stroke;
  ctx.fill();
  ctx.restore?.();

  return true;
}

function defaultCopyText(text, { nav, doc } = {}) {
  if (nav?.clipboard && typeof nav.clipboard.writeText === "function") {
    return nav.clipboard.writeText(text).then(() => true).catch(() => fallbackExecCopy(text, doc));
  }
  return Promise.resolve(fallbackExecCopy(text, doc));
}

function fallbackExecCopy(text, doc) {
  if (!doc || typeof doc.createElement !== "function" || !doc.body || typeof doc.execCommand !== "function") {
    return false;
  }
  const textarea = doc.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute?.("readonly", "");
  if (textarea.style) {
    textarea.style.position = "fixed";
    textarea.style.opacity = "0";
    textarea.style.pointerEvents = "none";
  }
  doc.body.appendChild(textarea);
  try {
    textarea.select?.();
    return Boolean(doc.execCommand("copy"));
  } catch {
    return false;
  } finally {
    textarea.remove?.();
  }
}

/**
 * Creates the interactive Pro Telemetry HUD controller wired to `#stream-telemetry`.
 * Zero Canvas / DOM rendering occurs while hidden.
 */
export function makeTelemetryHud(options = {}) {
  const doc = options.doc ?? globalThis.document;
  const win = options.win ?? globalThis.window;
  const nav = options.nav ?? globalThis.navigator;
  const container = options.container ?? doc?.querySelector?.("#stream-telemetry") ?? null;
  const capacity = options.capacity ?? TELEMETRY_HISTORY_CAPACITY;
  const onVisibilityChange = typeof options.onVisibilityChange === "function" ? options.onVisibilityChange : null;
  const copyTextFn = typeof options.copyText === "function"
    ? options.copyText
    : (text) => defaultCopyText(text, { nav, doc });
  const setTimer = typeof options.setTimer === "function" ? options.setTimer : setTimeout;
  const clearTimer = typeof options.clearTimer === "function" ? options.clearTimer : clearTimeout;

  const q = (selector) => container?.querySelector?.(selector) ?? doc?.querySelector?.(selector) ?? null;

  const el = {
    statusDot: q("#telemetry-status-dot"),
    device: q("#telemetry-device"),
    copyBtn: q("#telemetry-copy-btn"),
    copyLabel: q("#telemetry-copy-label"),
    closeBtn: q("#telemetry-close-btn"),
    badges: q("#telemetry-badges"),
    fpsCard: q('[data-telemetry-metric="fps"]'),
    rttCard: q('[data-telemetry-metric="rtt"]'),
    bitrateCard: q('[data-telemetry-metric="bitrateMbps"]'),
    lossCard: q('[data-telemetry-metric="lossPct"]'),
    fpsValue: q("#telemetry-fps-value"),
    rttValue: q("#telemetry-rtt-value"),
    bitrateValue: q("#telemetry-bitrate-value"),
    lossValue: q("#telemetry-loss-value"),
    fpsCanvas: q("#telemetry-spark-fps"),
    rttCanvas: q("#telemetry-spark-rtt"),
    bitrateCanvas: q("#telemetry-spark-bitrate"),
    lossCanvas: q("#telemetry-spark-loss"),
    decodeValue: q("#telemetry-decode-value"),
    senderFpsValue: q("#telemetry-sender-fps-value"),
    jbValue: q("#telemetry-jb-value"),
    warning: q("#telemetry-warning"),
  };

  const histories = new Map();
  let activeSessionId = null;
  let visible = false;
  let copyResetTimer = 0;
  let renderCount = 0;

  function ensureHistory(sessionId) {
    if (!sessionId) return null;
    let hist = histories.get(sessionId);
    if (!hist) {
      hist = new TelemetryHistory(capacity);
      histories.set(sessionId, hist);
    }
    return hist;
  }

  function resetCopyButton() {
    if (copyResetTimer) {
      clearTimer(copyResetTimer);
      copyResetTimer = 0;
    }
    if (el.copyLabel) {
      el.copyLabel.textContent = "复制诊断";
    }
    if (el.copyBtn?.dataset) {
      delete el.copyBtn.dataset.copied;
    }
  }

  function applyVisibility() {
    if (!container) return;
    const shouldShow = Boolean(visible && activeSessionId);
    container.hidden = !shouldShow;
    if (!shouldShow) {
      resetCopyButton();
    }
  }

  function renderBadges(meta) {
    if (!el.badges || !doc?.createElement) return;
    const items = formatCodecPipelineBadges(meta);
    if (typeof el.badges.replaceChildren === "function") {
      const nodes = items.map((item) => {
        const span = doc.createElement("span");
        span.className = "telemetry-badge";
        if (span.dataset) {
          span.dataset.badge = item.id;
          span.dataset.tone = item.tone;
        }
        span.textContent = item.text;
        if (item.title) span.title = item.title;
        return span;
      });
      el.badges.replaceChildren(...nodes);
    }
  }

  function overallHealthTone(snap, metricTones) {
    if (snap.meta.stalled || snap.meta.healthWarning) {
      if (metricTones.lossPct === "bad" || metricTones.rtt === "bad" || snap.meta.stalled) {
        return "bad";
      }
      return "warn";
    }
    if (Object.values(metricTones).includes("bad")) return "bad";
    if (Object.values(metricTones).includes("warn")) return "warn";
    if (snap.sampleCount > 0) return "good";
    return "neutral";
  }

  function render(sessionOverride = null) {
    applyVisibility();
    if (!visible || !activeSessionId || !container) {
      return false;
    }
    const hist = histories.get(activeSessionId);
    const snap = hist ? hist.snapshot() : new TelemetryHistory(capacity).snapshot();

    if (sessionOverride && !snap.meta.deviceName && sessionOverride.name) {
      snap.meta.deviceName = cleanShortString(sessionOverride.name, 64);
    }

    const ctx = {
      targetFPS: snap.meta.targetFPS || 60,
      stalled: snap.meta.stalled,
      perfLevel: snap.meta.perfLevel,
    };

    const fpsCur = snap.stats.fps.current;
    const rttCur = snap.stats.rtt.current;
    const bitrateCur = snap.stats.bitrateMbps.current;
    const lossCur = snap.stats.lossPct.current;
    const decodeCur = snap.stats.decodeMs.current;

    const tones = {
      fps: classifyMetricHealth("fps", fpsCur, ctx),
      rtt: classifyMetricHealth("rtt", rttCur, ctx),
      bitrateMbps: classifyMetricHealth("bitrateMbps", bitrateCur, ctx),
      lossPct: classifyMetricHealth("lossPct", lossCur, ctx),
    };

    const overallTone = overallHealthTone(snap, tones);
    const hasWarn = Boolean(snap.meta.healthWarning || snap.meta.stalled || sessionOverride?.telemetryWarn);
    if (container.dataset) {
      container.dataset.warn = String(hasWarn);
      container.dataset.tone = overallTone;
    }
    if (el.statusDot?.dataset) {
      el.statusDot.dataset.tone = overallTone;
    }
    if (el.device) {
      const name = snap.meta.deviceName;
      el.device.textContent = name;
      el.device.hidden = !name;
    }

    renderBadges(snap.meta);

    if (el.fpsCard?.dataset) el.fpsCard.dataset.tone = tones.fps;
    if (el.rttCard?.dataset) el.rttCard.dataset.tone = tones.rtt;
    if (el.bitrateCard?.dataset) el.bitrateCard.dataset.tone = tones.bitrateMbps;
    if (el.lossCard?.dataset) el.lossCard.dataset.tone = tones.lossPct;

    if (el.fpsValue) el.fpsValue.textContent = fpsCur !== null ? `${Math.round(fpsCur)}` : "—";
    if (el.rttValue) el.rttValue.textContent = rttCur !== null ? `${Math.round(rttCur)} ms` : "—";
    if (el.bitrateValue) el.bitrateValue.textContent = bitrateCur !== null ? bitrateCur.toFixed(1) : "—";
    if (el.lossValue) el.lossValue.textContent = lossCur !== null ? `${lossCur.toFixed(2)}%` : "—";

    const fpsFloorMax = Math.max(snap.meta.targetFPS || 60, 30);
    drawSparkline(el.fpsCanvas, snap.series.fps, { tone: tones.fps, minFloor: 0, maxFloor: fpsFloorMax, win });
    drawSparkline(el.rttCanvas, snap.series.rtt, { tone: tones.rtt, minFloor: 0, maxFloor: 50, win });
    drawSparkline(el.bitrateCanvas, snap.series.bitrateMbps, {
      tone: tones.bitrateMbps,
      minFloor: 0,
      maxFloor: Math.max(snap.meta.maxMbps || 10, 5),
      win,
    });
    drawSparkline(el.lossCanvas, snap.series.lossPct, { tone: tones.lossPct, minFloor: 0, maxFloor: 5, win });

    if (el.decodeValue) {
      el.decodeValue.textContent = decodeCur !== null ? `${decodeCur.toFixed(decodeCur < 10 ? 1 : 0)} ms` : "—";
      if (el.decodeValue.dataset) {
        el.decodeValue.dataset.tone = classifyMetricHealth("decodeMs", decodeCur, ctx);
      }
    }
    if (el.senderFpsValue) {
      el.senderFpsValue.textContent = snap.meta.senderTxFPS !== null ? `${Math.round(snap.meta.senderTxFPS)} FPS` : "—";
    }
    if (el.jbValue) {
      el.jbValue.textContent = snap.meta.jitterBufferMs !== null ? `${Math.round(snap.meta.jitterBufferMs)} ms` : "—";
    }
    if (el.warning) {
      const warnText = snap.meta.healthWarning || (snap.meta.stalled ? "解码暂时卡住，等待关键帧恢复" : "");
      el.warning.textContent = warnText;
      el.warning.hidden = !warnText;
    }

    renderCount += 1;
    return true;
  }

  async function copyDiagnostic() {
    const snap = getSnapshot(activeSessionId);
    const summary = formatDiagnosticSummary(snap);
    const ok = await copyTextFn(summary);
    if (copyResetTimer) {
      clearTimer(copyResetTimer);
      copyResetTimer = 0;
    }
    if (el.copyLabel) {
      el.copyLabel.textContent = ok ? "已复制" : "复制失败";
    }
    if (el.copyBtn?.dataset) {
      el.copyBtn.dataset.copied = ok ? "true" : "error";
    }
    copyResetTimer = setTimer(() => {
      copyResetTimer = 0;
      resetCopyButton();
    }, COPY_FEEDBACK_MS);
    return { ok, summary };
  }

  function setVisible(nextVisible, { notify = false } = {}) {
    const flag = Boolean(nextVisible);
    const changed = visible !== flag;
    visible = flag;
    applyVisibility();
    if (visible && changed && activeSessionId) {
      render();
    }
    if (notify && changed) {
      onVisibilityChange?.(visible);
    }
    return visible;
  }

  function toggle() {
    return setVisible(!visible, { notify: true });
  }

  function setActiveSession(sessionId, sessionMeta = null) {
    activeSessionId = sessionId || null;
    if (activeSessionId && sessionMeta) {
      ensureHistory(activeSessionId)?.updateMeta(sessionMeta);
    }
    applyVisibility();
    if (visible && activeSessionId) {
      render();
    }
  }

  function record(sessionId, sample, recordOptions = {}) {
    if (!sessionId) return null;
    const hist = ensureHistory(sessionId);
    hist.push(sample);
    if (!recordOptions.deferRender && visible && sessionId === activeSessionId) {
      render();
    }
    return hist;
  }

  function sync(session, syncOptions = {}) {
    if (syncOptions.visible !== undefined) {
      visible = Boolean(syncOptions.visible);
    }
    if (!session) {
      activeSessionId = null;
      applyVisibility();
      return false;
    }
    activeSessionId = session.key || null;
    if (activeSessionId) {
      ensureHistory(activeSessionId)?.updateMeta({
        deviceName: session.name || "",
        codec: session.activeCodec || "",
        chroma: session.activeChroma || "",
        viewerLink: session.viewerLink || "",
        hostLink: session.hostLink || "",
      });
    }
    applyVisibility();
    if (visible && activeSessionId) {
      return render(session);
    }
    return false;
  }

  function clearSession(sessionId) {
    if (!sessionId) return;
    histories.delete(sessionId);
    if (activeSessionId === sessionId) {
      activeSessionId = null;
      applyVisibility();
    }
  }

  function getHistory(sessionId = activeSessionId) {
    return sessionId ? (histories.get(sessionId) || null) : null;
  }

  function getSnapshot(sessionId = activeSessionId) {
    const hist = getHistory(sessionId);
    return hist ? hist.snapshot() : new TelemetryHistory(capacity).snapshot();
  }

  if (el.copyBtn) {
    el.copyBtn.addEventListener("click", (event) => {
      event?.stopPropagation?.();
      void copyDiagnostic();
    });
  }
  if (el.closeBtn) {
    el.closeBtn.addEventListener("click", (event) => {
      event?.stopPropagation?.();
      setVisible(false, { notify: true });
    });
  }

  applyVisibility();

  return {
    record,
    sync,
    render,
    setVisible,
    toggle,
    isVisible: () => visible,
    setActiveSession,
    getActiveSessionId: () => activeSessionId,
    clearSession,
    getHistory,
    getSnapshot,
    copyDiagnostic,
    getRenderCount: () => renderCount,
  };
}
