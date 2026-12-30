// Video codec capability detection, offer prioritization, and preference persistence.

export const HEVC_PREF_STORAGE_KEY = "linzhuo.preferH265.v1";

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
 * only when opted in AND supported by the browser, always keeping H.264 behind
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
 * Formats an active video codec identifier for the HUD stream telemetry badge.
 */
export function formatCodecBadge(codec) {
  return normalizeCodecName(codec) === "h265" ? "H.265" : "H.264";
}

export function loadPreferH265(storage = globalThis.localStorage) {
  if (!storage) return false;
  try {
    const val = storage.getItem(HEVC_PREF_STORAGE_KEY);
    return val === "1" || val === "true";
  } catch {
    return false;
  }
}

export function savePreferH265(enabled, storage = globalThis.localStorage) {
  const next = Boolean(enabled);
  if (!storage) return next;
  try {
    if (next) {
      storage.setItem(HEVC_PREF_STORAGE_KEY, "1");
    } else {
      storage.removeItem(HEVC_PREF_STORAGE_KEY);
    }
  } catch {
    // Ignore storage write errors.
  }
  return next;
}

export function mountVideoCodecSettings(doc = globalThis.document, storage = globalThis.localStorage, capabilities) {
  if (!doc) return null;
  const toggle = doc.querySelector("#prefer-h265-toggle");
  const row = doc.querySelector("#prefer-h265-row");
  const hint = doc.querySelector("#prefer-h265-hint");
  const badge = doc.querySelector("#video-codec-badge");
  if (!toggle) return null;

  const supported = browserSupportsH265(capabilities);
  if (!supported) {
    toggle.checked = false;
    toggle.disabled = true;
    if (row) row.dataset.disabled = "true";
    if (hint) hint.hidden = false;
    if (badge) badge.hidden = true;
    return { supported: false };
  }

  toggle.disabled = false;
  toggle.checked = loadPreferH265(storage);
  if (row) delete row.dataset.disabled;
  if (hint) hint.hidden = true;
  if (badge) badge.hidden = false;

  toggle.addEventListener("change", () => {
    savePreferH265(toggle.checked, storage);
  });
  return { supported: true };
}
