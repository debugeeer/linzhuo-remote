// Video codec capability detection, smart H.265 preference, optional 4:4:4 chroma mode, and 2s first-frame circuit breakers.

export const HEVC_PREF_STORAGE_KEY = "linzhuo.preferH265.v1";
export const HEVC_FALLBACK_STORAGE_KEY = "linzhuo.h265Fallback.v1";
export const HEVC_FALLBACK_TTL_MS = 24 * 60 * 60 * 1000;
export const HEVC_WATCHDOG_MS = 2000;

export const CHROMA444_PREF_STORAGE_KEY = "linzhuo.prefer444.v1";
export const CHROMA444_FALLBACK_STORAGE_KEY = "linzhuo.chroma444Fallback.v1";
export const CHROMA444_NOTE_STORAGE_KEY = "linzhuo.chroma444Note.v1";
export const CHROMA444_FALLBACK_TTL_MS = 24 * 60 * 60 * 1000;
export const CHROMA444_WATCHDOG_MS = 2000;

export const CHROMA444_RECONNECT_STATUS_TEXT = "已切换编码/色彩设置，需重连当前会话后生效";
export const CHROMA444_UNSUPPORTED_HINT =
  "已尝试 4:4:4 原色，但当前浏览器内核或对方显卡不支持 4:4:4 硬件编解码，已自动保持 4:2:0（画面清晰度仍由高码率保障）。";
export const CHROMA444_ACTIVE_TOOLTIP =
  "4:4:4 原色模式已生效：保留全色度信息，代码与彩色小字更锐利";
export const CHROMA444_OFF_PENDING_TOOLTIP =
  "当前为 4:4:4：已关闭原色模式，请断开重连切回 4:2:0";
export const CHROMA420_RECONNECT_TOOLTIP = "当前仍为 4:2:0：请断开重连生效";
export const CHROMA420_UNSUPPORTED_TOOLTIP =
  "当前浏览器内核或显卡不支持 4:4:4 解码，已保持 4:2:0";
export const CODEC_STANDARD_TOOLTIP = "当前视频编码与色彩模式";

export function normalizeCodecName(codec) {
  const low = String(codec || "").trim().toLowerCase();
  if (!low) return "";
  if (low === "h265" || low === "hevc" || low === "video/h265" || low === "video/hevc") {
    return "h265";
  }
  if (low === "h264" || low === "avc" || low === "video/h264") {
    return "h264";
  }
  return "";
}

export function normalizeChromaMode(chroma) {
  const low = String(chroma || "").trim().toLowerCase();
  if (low === "444" || low === "yuv444" || low === "yuv444p") {
    return "444";
  }
  if (low === "420" || low === "yuv420" || low === "yuv420p") {
    return "420";
  }
  return "";
}

function isCompatibleH265Codec(codec) {
  const mime = String(codec?.mimeType || "").trim().toLowerCase();
  if (mime !== "video/h265" && mime !== "video/hevc") {
    return false;
  }
  const fmtp = String(codec?.sdpFmtpLine || "").trim();
  if (!fmtp) {
    return true;
  }
  let profileId = "1";
  let tierFlag = "0";
  let txMode = "srst";
  for (const part of fmtp.split(";")) {
    const idx = part.indexOf("=");
    if (idx <= 0) continue;
    const key = part.slice(0, idx).trim().toLowerCase();
    const val = part.slice(idx + 1).trim().toLowerCase();
    if (key === "profile-id") profileId = val;
    else if (key === "tier-flag") tierFlag = val;
    else if (key === "tx-mode") txMode = val;
  }
  return profileId === "1" && tierFlag === "0" && txMode === "srst";
}

function resolveVideoCapabilities(capabilities) {
  if (capabilities !== undefined) {
    return capabilities;
  }
  return globalThis.RTCRtpReceiver?.getCapabilities?.("video") || null;
}

/**
 * Reports whether the browser advertises compatible WebRTC H.265/HEVC decode
 * capability (Main 8-bit SRST profile).
 */
export function browserSupportsH265(capabilities) {
  const caps = resolveVideoCapabilities(capabilities);
  if (!caps || !Array.isArray(caps.codecs)) {
    return false;
  }
  return caps.codecs.some(isCompatibleH265Codec);
}

/**
 * Inspects an SDP Answer (string or RTCSessionDescriptionInit) and reports
 * whether the negotiated video m-line selected H.265/HEVC as its primary
 * payload type (or listed H.265 in its accepted formats).
 */
export function answerSupportsH265(answer) {
  const sdp = typeof answer === "string" ? answer : String(answer?.sdp || "");
  if (!sdp) return false;
  let inVideo = false;
  let listedPTs = null;
  let primaryPT = "";
  const h265PTs = new Set();

  for (const rawLine of sdp.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (line.startsWith("m=")) {
      if (inVideo) break;
      if (line.startsWith("m=video ")) {
        inVideo = true;
        const parts = line.split(/\s+/);
        const fmts = parts.slice(3);
        listedPTs = new Set(fmts);
        primaryPT = fmts[0] || "";
      }
      continue;
    }
    if (!inVideo || !listedPTs) continue;
    if (line.startsWith("a=rtpmap:")) {
      const rest = line.slice("a=rtpmap:".length);
      const sp = rest.indexOf(" ");
      if (sp <= 0) continue;
      const pt = rest.slice(0, sp).trim();
      const codec = rest.slice(sp + 1).trim().toLowerCase();
      if (listedPTs.has(pt) && (codec.startsWith("h265/90000") || codec.startsWith("hevc/90000"))) {
        h265PTs.add(pt);
      }
    }
  }
  if (h265PTs.size === 0) return false;
  return primaryPT ? h265PTs.has(primaryPT) : true;
}

/**
 * Computes ordered RTP codec preference lists. When preferH265 is true and the
 * browser supports H.265, H.265 entries are placed first with H.264 directly
 * behind as a seamless fallback. Otherwise only H.264 (+ RTX) is selected.
 */
export function selectOfferCodecs(preferH265, capabilities) {
  const caps = resolveVideoCapabilities(capabilities);
  if (!caps || !Array.isArray(caps.codecs)) {
    return { useH265: false, hasH264: false, withRtx: [], withoutRtx: [] };
  }
  const h265Codecs = caps.codecs.filter(isCompatibleH265Codec);
  const h264Codecs = caps.codecs.filter(
    (codec) => String(codec?.mimeType || "").trim().toLowerCase() === "video/h264",
  );
  const rtxCodecs = caps.codecs.filter(
    (codec) => String(codec?.mimeType || "").trim().toLowerCase() === "video/rtx",
  );
  const useH265 = Boolean(preferH265) && h265Codecs.length > 0;
  const withoutRtx = useH265 ? [...h265Codecs, ...h264Codecs] : [...h264Codecs];
  const withRtx = withoutRtx.length ? [...withoutRtx, ...rtxCodecs] : [];
  return {
    useH265,
    hasH264: h264Codecs.length > 0,
    withRtx,
    withoutRtx,
  };
}

/**
 * Applies codec ordering to a WebRTC video transceiver. H.265 is placed first
 * only when preferred AND supported by the browser, always keeping H.264 behind
 * it so hosts without hardware HEVC negotiate H.264 with zero error.
 */
export function prioritizeOfferCodec(transceiver, preferH265, capabilities) {
  const caps = resolveVideoCapabilities(capabilities);
  if (!caps || !Array.isArray(caps.codecs) || !transceiver?.setCodecPreferences) {
    return {
      applied: false,
      preferred: "h264",
      hasH264: true,
      h265Requested: false,
      codecs: [],
    };
  }
  const plan = selectOfferCodecs(preferH265, caps);
  if (!plan.hasH264) {
    return {
      applied: false,
      preferred: "h264",
      hasH264: false,
      h265Requested: false,
      codecs: [],
    };
  }
  let appliedList = plan.withRtx;
  try {
    transceiver.setCodecPreferences(plan.withRtx);
  } catch {
    appliedList = plan.withoutRtx;
    transceiver.setCodecPreferences(plan.withoutRtx);
  }
  return {
    applied: true,
    preferred: plan.useH265 ? "h265" : "h264",
    hasH264: true,
    h265Requested: plan.useH265,
    codecs: appliedList,
  };
}

/**
 * Formats an active video codec identifier (and optional chroma subsampling)
 * for the HUD stream telemetry badge. When 4:4:4 is active, always displays
 * `4:4:4`; when the user prefers 4:4:4 or a fallback occurred, explicitly
 * surfaces `4:2:0` so chroma state is never ambiguous.
 */
export function formatCodecBadge(codec, chroma, options = {}) {
  const base = normalizeCodecName(codec) === "h265" ? "H.265" : "H.264";
  if (normalizeChromaMode(chroma) === "444") {
    return `${base} 4:4:4`;
  }
  const show420 = Boolean(
    options?.show420 ||
    options?.prefer444 ||
    options?.fallbackHappened ||
    options?.fallbackReason,
  );
  if (show420) {
    return `${base} 4:2:0`;
  }
  return base;
}

/**
 * Smart H.265 preference defaults to ON (true) so capable endpoints get
 * hardware HEVC automatically while protected by the 2s first-frame fallback
 * circuit breaker. Explicit "0"/"false" opts out cleanly.
 */
export function loadPreferH265(storage = globalThis.localStorage) {
  if (!storage) return true;
  try {
    const val = storage.getItem(HEVC_PREF_STORAGE_KEY);
    if (val === null || val === undefined || val === "") {
      return true;
    }
    if (val === "0" || val === "false") {
      return false;
    }
    return val === "1" || val === "true";
  } catch {
    return true;
  }
}

export function savePreferH265(enabled, storage = globalThis.localStorage) {
  const next = Boolean(enabled);
  if (!storage) return next;
  try {
    storage.setItem(HEVC_PREF_STORAGE_KEY, next ? "1" : "0");
  } catch {
    // Ignore storage write errors.
  }
  return next;
}

export function loadH265Fallbacks(storage = globalThis.localStorage, now = Date.now()) {
  if (!storage) return {};
  try {
    const raw = storage.getItem(HEVC_FALLBACK_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const active = {};
    for (const [key, entry] of Object.entries(parsed)) {
      if (!key || !entry || typeof entry !== "object") continue;
      const at = Number(entry.at);
      if (!Number.isFinite(at) || now - at >= HEVC_FALLBACK_TTL_MS || at > now + 60_000) {
        continue;
      }
      active[key] = {
        at,
        reason: typeof entry.reason === "string" ? entry.reason : "fallback",
      };
    }
    return active;
  } catch {
    return {};
  }
}

export function isH265Tripped(deviceKey, storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string") return false;
  const map = loadH265Fallbacks(storage, now);
  return Boolean(map[deviceKey]);
}

export function tripH265Fallback(deviceKey, reason = "first-frame-timeout", storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string" || !storage) return false;
  try {
    const map = loadH265Fallbacks(storage, now);
    map[deviceKey] = {
      at: now,
      reason: String(reason || "first-frame-timeout"),
    };
    // Cap stored keys to prevent unbounded growth.
    const entries = Object.entries(map).sort((a, b) => b[1].at - a[1].at).slice(0, 64);
    storage.setItem(HEVC_FALLBACK_STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)));
    return true;
  } catch {
    return false;
  }
}

export function clearH265Fallbacks(storage = globalThis.localStorage) {
  if (!storage) return;
  try {
    storage.removeItem(HEVC_FALLBACK_STORAGE_KEY);
  } catch {
    // Ignore storage removal errors.
  }
}

/**
 * Decides whether a new connection attempt should request H.265:
 * requires no explicit forceH264 override, user preference enabled (default ON),
 * compatible browser decode support, and no active 24h fallback circuit-breaker
 * trip for this device.
 */
export function shouldRequestH265(options = {}) {
  const {
    deviceKey = "",
    forceH264 = false,
    storage = globalThis.localStorage,
    capabilities,
    now = Date.now(),
  } = options;
  if (forceH264) return false;
  if (!loadPreferH265(storage)) return false;
  if (!browserSupportsH265(capabilities)) return false;
  if (deviceKey && isH265Tripped(deviceKey, storage, now)) return false;
  return true;
}

/**
 * Sharp Text 4:4:4 chroma mode defaults to OFF (false) so standard 4:2:0
 * zero-copy streaming stays untouched unless the user explicitly opts in.
 */
export function loadPrefer444(storage = globalThis.localStorage) {
  if (!storage) return false;
  try {
    const val = storage.getItem(CHROMA444_PREF_STORAGE_KEY);
    return val === "1" || val === "true";
  } catch {
    return false;
  }
}

export const get444Preference = loadPrefer444;

export function savePrefer444(enabled, storage = globalThis.localStorage) {
  const next = Boolean(enabled);
  if (!storage) return next;
  try {
    storage.setItem(CHROMA444_PREF_STORAGE_KEY, next ? "1" : "0");
  } catch {
    // Ignore storage write errors.
  }
  return next;
}

export function load444Fallbacks(storage = globalThis.localStorage, now = Date.now()) {
  if (!storage) return {};
  try {
    const raw = storage.getItem(CHROMA444_FALLBACK_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const active = {};
    for (const [key, entry] of Object.entries(parsed)) {
      if (!key || !entry || typeof entry !== "object") continue;
      const at = Number(entry.at);
      if (!Number.isFinite(at) || now - at >= CHROMA444_FALLBACK_TTL_MS || at > now + 60_000) {
        continue;
      }
      active[key] = {
        at,
        reason: typeof entry.reason === "string" ? entry.reason : "fallback",
      };
    }
    return active;
  } catch {
    return {};
  }
}

export function is444Tripped(deviceKey, storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string") return false;
  const map = load444Fallbacks(storage, now);
  return Boolean(map[deviceKey]);
}

export function trip444Fallback(deviceKey, reason = "first-frame-timeout", storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string" || !storage) return false;
  try {
    const map = load444Fallbacks(storage, now);
    map[deviceKey] = {
      at: now,
      reason: String(reason || "first-frame-timeout"),
    };
    const entries = Object.entries(map).sort((a, b) => b[1].at - a[1].at).slice(0, 64);
    storage.setItem(CHROMA444_FALLBACK_STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)));
    return true;
  } catch {
    return false;
  }
}

export function clear444Fallbacks(storage = globalThis.localStorage) {
  if (!storage) return;
  try {
    storage.removeItem(CHROMA444_FALLBACK_STORAGE_KEY);
  } catch {
    // Ignore storage removal errors.
  }
}

export function load444FallbackNotes(storage = globalThis.localStorage, now = Date.now()) {
  if (!storage) return {};
  try {
    const raw = storage.getItem(CHROMA444_NOTE_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const active = {};
    for (const [key, entry] of Object.entries(parsed)) {
      if (!key || !entry || typeof entry !== "object") continue;
      const at = Number(entry.at);
      if (!Number.isFinite(at) || now - at >= CHROMA444_FALLBACK_TTL_MS || at > now + 60_000) {
        continue;
      }
      active[key] = {
        at,
        reason: typeof entry.reason === "string" ? entry.reason : "unsupported",
      };
    }
    return active;
  } catch {
    return {};
  }
}

export function get444FallbackNote(deviceKey, storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string") return null;
  const map = load444FallbackNotes(storage, now);
  return map[deviceKey] || null;
}

export function remember444FallbackNote(deviceKey, reason = "unsupported", storage = globalThis.localStorage, now = Date.now()) {
  if (!deviceKey || typeof deviceKey !== "string" || !storage) return false;
  try {
    const map = load444FallbackNotes(storage, now);
    map[deviceKey] = {
      at: now,
      reason: String(reason || "unsupported"),
    };
    const entries = Object.entries(map).sort((a, b) => b[1].at - a[1].at).slice(0, 64);
    storage.setItem(CHROMA444_NOTE_STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)));
    return true;
  } catch {
    return false;
  }
}

export function clear444FallbackNote(deviceKey = "", storage = globalThis.localStorage) {
  if (!storage) return;
  try {
    if (!deviceKey) {
      storage.removeItem(CHROMA444_NOTE_STORAGE_KEY);
      return;
    }
    const raw = storage.getItem(CHROMA444_NOTE_STORAGE_KEY);
    if (!raw) return;
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      storage.removeItem(CHROMA444_NOTE_STORAGE_KEY);
      return;
    }
    if (!Object.prototype.hasOwnProperty.call(parsed, deviceKey)) return;
    delete parsed[deviceKey];
    if (Object.keys(parsed).length === 0) {
      storage.removeItem(CHROMA444_NOTE_STORAGE_KEY);
    } else {
      storage.setItem(CHROMA444_NOTE_STORAGE_KEY, JSON.stringify(parsed));
    }
  } catch {
    // Ignore storage removal errors.
  }
}

/**
 * Computes the live HUD codec/chroma pill state and explanatory tooltip so
 * users can always tell whether 4:4:4 is active, pending reconnect, or fell
 * back to 4:2:0 due to encoder/decoder limits.
 */
export function evaluateCodecHudState(session, options = {}) {
  const storage = options.storage !== undefined ? options.storage : globalThis.localStorage;
  const now = typeof options.now === "number" ? options.now : Date.now();
  const prefer444 = options.prefer444 !== undefined ? Boolean(options.prefer444) : loadPrefer444(storage);
  if (!session) {
    return {
      visible: false,
      badge: "",
      chroma: "",
      tone: "standard",
      tooltip: "",
      show420: false,
      needsReconnect: false,
      fallbackHappened: false,
    };
  }

  const visible = Boolean(session.hasFrame || session.capabilitiesReceived || session.statsText);
  const activeChroma = normalizeChromaMode(session.activeChroma);
  const tripped = Boolean(session.key && is444Tripped(session.key, storage, now));
  const fallbackHappened = activeChroma !== "444" && Boolean(
    session.chroma444FallbackTriggered ||
    session.chroma444Unavailable ||
    session.force420 ||
    session.chroma444FallbackReason ||
    tripped ||
    (session.chroma444Attempted && session.capabilitiesReceived),
  );

  if (activeChroma === "444") {
    return {
      visible,
      badge: formatCodecBadge(session.activeCodec, "444"),
      chroma: "444",
      tone: "active-444",
      tooltip: prefer444 ? CHROMA444_ACTIVE_TOOLTIP : CHROMA444_OFF_PENDING_TOOLTIP,
      show420: false,
      needsReconnect: !prefer444,
      fallbackHappened: false,
    };
  }

  if (fallbackHappened) {
    return {
      visible,
      badge: formatCodecBadge(session.activeCodec, "420", { fallbackHappened: true }),
      chroma: "420",
      tone: "fallback-420",
      tooltip: CHROMA420_UNSUPPORTED_TOOLTIP,
      show420: true,
      needsReconnect: false,
      fallbackHappened: true,
    };
  }

  if (prefer444) {
    const negotiating = Boolean(session.chroma444Requested && !session.capabilitiesReceived);
    return {
      visible,
      badge: formatCodecBadge(session.activeCodec, "420", { prefer444: true }),
      chroma: "420",
      tone: negotiating ? "standard" : "pending-reconnect",
      tooltip: negotiating ? CODEC_STANDARD_TOOLTIP : CHROMA420_RECONNECT_TOOLTIP,
      show420: true,
      needsReconnect: !negotiating,
      fallbackHappened: false,
    };
  }

  return {
    visible,
    badge: formatCodecBadge(session.activeCodec, "420"),
    chroma: "420",
    tone: "standard",
    tooltip: CODEC_STANDARD_TOOLTIP,
    show420: false,
    needsReconnect: false,
    fallbackHappened: false,
  };
}

/**
 * Computes the Settings -> General `#prefer-444-hint` status note so users
 * know immediately when 4:4:4 is active vs why 4:2:0 was kept.
 */
export function evaluate444HintState(session, options = {}) {
  const storage = options.storage !== undefined ? options.storage : globalThis.localStorage;
  const now = typeof options.now === "number" ? options.now : Date.now();
  const prefer444 = options.prefer444 !== undefined ? Boolean(options.prefer444) : loadPrefer444(storage);

  if (!prefer444) {
    return { visible: false, tone: "", text: "" };
  }

  if (session) {
    if (normalizeChromaMode(session.activeChroma) === "444") {
      const badge = formatCodecBadge(session.activeCodec, "444");
      return {
        visible: true,
        tone: "ok",
        text: `当前会话已生效：${badge} 原色模式。`,
      };
    }
    const hud = evaluateCodecHudState(session, { prefer444, storage, now });
    const hasNote = Boolean(session.key && get444FallbackNote(session.key, storage, now));
    if (hud.fallbackHappened || hasNote) {
      return {
        visible: true,
        tone: "warn",
        text: CHROMA444_UNSUPPORTED_HINT,
      };
    }
    return { visible: false, tone: "", text: "" };
  }

  const hasSavedNote = Object.keys(load444FallbackNotes(storage, now)).length > 0;
  const hasSavedFallback = Object.keys(load444Fallbacks(storage, now)).length > 0;
  if (hasSavedNote || hasSavedFallback) {
    return {
      visible: true,
      tone: "warn",
      text: CHROMA444_UNSUPPORTED_HINT,
    };
  }
  return { visible: false, tone: "", text: "" };
}

/**
 * Decides whether a new connection attempt should request 4:4:4 chroma mode:
 * requires no force420 override, explicit user opt-in (default OFF), and no
 * active 24h per-device 4:4:4 fallback circuit breaker trip.
 */
export function shouldRequest444(options = {}) {
  const {
    deviceKey = "",
    force420 = false,
    storage = globalThis.localStorage,
    now = Date.now(),
  } = options;
  if (force420) return false;
  if (!loadPrefer444(storage)) return false;
  if (deviceKey && is444Tripped(deviceKey, storage, now)) return false;
  return true;
}

/**
 * First-frame watchdog for 4:4:4 chroma sessions. Once armed after ICE
 * connects, if no decoded frame arrives within `timeoutMs` (default 2000ms),
 * trips once so the caller seamlessly reconnects in 4:2:0 while keeping H.265.
 */
export function create444Watchdog(options = {}) {
  return createH265Watchdog({
    ...options,
    timeoutMs: Number.isFinite(options.timeoutMs) && options.timeoutMs > 0
      ? Math.round(options.timeoutMs)
      : CHROMA444_WATCHDOG_MS,
  });
}

/**
 * First-frame watchdog for H.265 sessions. Once armed after ICE connects, if no
 * decoded frame arrives within `timeoutMs` (default 2000ms), trips the circuit
 * breaker once so the caller can seamlessly reconnect using H.264.
 */
export function createH265Watchdog(options = {}) {
  const timeoutMs = Number.isFinite(options.timeoutMs) && options.timeoutMs > 0
    ? Math.round(options.timeoutMs)
    : HEVC_WATCHDOG_MS;
  const onTrip = typeof options.onTrip === "function" ? options.onTrip : null;
  const setTimer = typeof options.setTimer === "function" ? options.setTimer : setTimeout;
  const clearTimer = typeof options.clearTimer === "function" ? options.clearTimer : clearTimeout;

  let timer = null;
  let frameReady = false;
  let tripped = false;

  function cancel() {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
  }

  return {
    arm() {
      if (frameReady || tripped || timer !== null) return false;
      timer = setTimer(() => {
        timer = null;
        if (frameReady || tripped) return;
        tripped = true;
        onTrip?.("first-frame-timeout");
      }, timeoutMs);
      return true;
    },
    markFrame() {
      frameReady = true;
      cancel();
    },
    cancel,
    isArmed: () => timer !== null,
    isTripped: () => tripped,
  };
}

export function mountVideoCodecSettings(
  doc = globalThis.document,
  storage = globalThis.localStorage,
  capabilities,
  hooks = {},
) {
  if (!doc) return null;
  const toggle = doc.querySelector("#prefer-h265-toggle");
  const row = doc.querySelector("#prefer-h265-row");
  const hint = doc.querySelector("#prefer-h265-hint");
  const badge = doc.querySelector("#video-codec-badge");
  const toggle444 = doc.querySelector("#prefer-444-toggle");
  const statusBar = doc.querySelector("#prefer-444-status-bar");
  const statusText = doc.querySelector("#prefer-444-status-text");
  const reconnectBtn = doc.querySelector("#video-codec-reconnect-btn");
  const hint444 = doc.querySelector("#prefer-444-hint");

  let pendingH265Reconnect = false;
  let pending444Reconnect = false;

  const getActiveSession = () => (
    typeof hooks?.getActiveSession === "function" ? hooks.getActiveSession() : null
  );

  function syncStatus() {
    const session = getActiveSession();
    if (!session) {
      pendingH265Reconnect = false;
      pending444Reconnect = false;
    }
    const hudState = session ? evaluateCodecHudState(session, { storage }) : null;
    const showReconnectBar = Boolean(
      session && (pendingH265Reconnect || pending444Reconnect || hudState?.needsReconnect),
    );
    if (statusBar) {
      statusBar.hidden = !showReconnectBar;
    }
    if (statusText && showReconnectBar) {
      statusText.textContent = CHROMA444_RECONNECT_STATUS_TEXT;
    }
    if (hint444) {
      const hintState = evaluate444HintState(session, { storage });
      hint444.hidden = !hintState.visible;
      hint444.textContent = hintState.text;
      if (hint444.dataset) {
        if (hintState.tone) {
          hint444.dataset.tone = hintState.tone;
        } else {
          delete hint444.dataset.tone;
        }
      }
    }
  }

  function clearPendingReconnect() {
    pendingH265Reconnect = false;
    pending444Reconnect = false;
    syncStatus();
  }

  if (reconnectBtn) {
    reconnectBtn.addEventListener("click", () => {
      pendingH265Reconnect = false;
      pending444Reconnect = false;
      if (statusBar) {
        statusBar.hidden = true;
      }
      hooks?.onReconnect?.();
    });
  }

  if (toggle444) {
    toggle444.disabled = false;
    toggle444.checked = loadPrefer444(storage);
    toggle444.addEventListener("change", () => {
      savePrefer444(toggle444.checked, storage);
      clear444FallbackNote("", storage);
      if (toggle444.checked) {
        // Re-enabling 4:4:4 clears cached per-device 24h fallbacks so the
        // user can immediately retry after GPU driver or browser updates.
        clear444Fallbacks(storage);
      }
      const session = getActiveSession();
      if (session) {
        const isCurrently444 = normalizeChromaMode(session.activeChroma) === "444";
        pending444Reconnect = toggle444.checked !== isCurrently444;
      } else {
        pending444Reconnect = false;
      }
      syncStatus();
      hooks?.onPreferenceChange?.({ codec: "444", enabled: toggle444.checked });
    });
  }

  if (!toggle) {
    syncStatus();
    return toggle444
      ? { supported: false, prefer444Mounted: true, syncStatus, clearPendingReconnect }
      : null;
  }

  const supported = browserSupportsH265(capabilities);
  if (!supported) {
    toggle.checked = false;
    toggle.disabled = true;
    if (row) row.dataset.disabled = "true";
    if (hint) hint.hidden = false;
    if (badge) badge.hidden = true;
    syncStatus();
    return { supported: false, prefer444Mounted: Boolean(toggle444), syncStatus, clearPendingReconnect };
  }

  toggle.disabled = false;
  toggle.checked = loadPreferH265(storage);
  if (row) delete row.dataset.disabled;
  if (hint) hint.hidden = true;
  if (badge) badge.hidden = false;

  toggle.addEventListener("change", () => {
    savePreferH265(toggle.checked, storage);
    if (toggle.checked) {
      // Re-enabling smart H.265 clears any cached per-device fallback so the
      // user can cleanly re-test after driver or HEVC extension updates.
      clearH265Fallbacks(storage);
    }
    if (getActiveSession()) {
      pendingH265Reconnect = true;
    }
    syncStatus();
    hooks?.onPreferenceChange?.({ codec: "h265", enabled: toggle.checked });
  });
  syncStatus();
  return { supported: true, prefer444Mounted: Boolean(toggle444), syncStatus, clearPendingReconnect };
}
