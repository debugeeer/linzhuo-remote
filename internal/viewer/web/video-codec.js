// Video codec capability detection, smart H.265 preference, optional 4:4:4 chroma mode, and 2s first-frame circuit breakers.

export const HEVC_PREF_STORAGE_KEY = "linzhuo.preferH265.v1";
export const HEVC_FALLBACK_STORAGE_KEY = "linzhuo.h265Fallback.v1";
export const HEVC_FALLBACK_TTL_MS = 24 * 60 * 60 * 1000;
export const HEVC_WATCHDOG_MS = 2000;

export const CHROMA444_PREF_STORAGE_KEY = "linzhuo.prefer444.v1";
export const CHROMA444_FALLBACK_STORAGE_KEY = "linzhuo.chroma444Fallback.v1";
export const CHROMA444_FALLBACK_TTL_MS = 24 * 60 * 60 * 1000;
export const CHROMA444_WATCHDOG_MS = 2000;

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
 * for the HUD stream telemetry badge.
 */
export function formatCodecBadge(codec, chroma) {
  const base = normalizeCodecName(codec) === "h265" ? "H.265" : "H.264";
  return normalizeChromaMode(chroma) === "444" ? `${base} 4:4:4` : base;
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

export function mountVideoCodecSettings(doc = globalThis.document, storage = globalThis.localStorage, capabilities) {
  if (!doc) return null;
  const toggle = doc.querySelector("#prefer-h265-toggle");
  const row = doc.querySelector("#prefer-h265-row");
  const hint = doc.querySelector("#prefer-h265-hint");
  const badge = doc.querySelector("#video-codec-badge");
  const toggle444 = doc.querySelector("#prefer-444-toggle");

  if (toggle444) {
    toggle444.disabled = false;
    toggle444.checked = loadPrefer444(storage);
    toggle444.addEventListener("change", () => {
      savePrefer444(toggle444.checked, storage);
      if (toggle444.checked) {
        // Re-enabling 4:4:4 clears cached per-device 24h fallbacks so the
        // user can immediately retry after GPU driver or browser updates.
        clear444Fallbacks(storage);
      }
    });
  }

  if (!toggle) {
    return toggle444 ? { supported: false, prefer444Mounted: true } : null;
  }

  const supported = browserSupportsH265(capabilities);
  if (!supported) {
    toggle.checked = false;
    toggle.disabled = true;
    if (row) row.dataset.disabled = "true";
    if (hint) hint.hidden = false;
    if (badge) badge.hidden = true;
    return { supported: false, prefer444Mounted: Boolean(toggle444) };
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
  });
  return { supported: true, prefer444Mounted: Boolean(toggle444) };
}
