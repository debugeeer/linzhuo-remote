import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  HEVC_FALLBACK_TTL_MS,
  HEVC_PREF_STORAGE_KEY,
  HEVC_WATCHDOG_MS,
  answerSupportsH265,
  browserSupportsH265,
  clearH265Fallbacks,
  createH265Watchdog,
  formatCodecBadge,
  isH265Tripped,
  loadPreferH265,
  mountVideoCodecSettings,
  normalizeCodecName,
  prioritizeOfferCodec,
  savePreferH265,
  selectOfferCodecs,
  shouldRequestH265,
  tripH265Fallback,
} from "./web/video-codec.js";
import { ZH_TO_EN, translateText } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

const H265_MAIN = {
  mimeType: "video/H265",
  clockRate: 90000,
  sdpFmtpLine: "level-id=180;profile-id=1;tier-flag=0;tx-mode=SRST",
};
const H265_MAIN10 = {
  mimeType: "video/H265",
  clockRate: 90000,
  sdpFmtpLine: "level-id=180;profile-id=2;tier-flag=0;tx-mode=SRST",
};
const H264_HIGH = {
  mimeType: "video/H264",
  clockRate: 90000,
  sdpFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f",
};
const H264_BASE = {
  mimeType: "video/H264",
  clockRate: 90000,
  sdpFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
};
const VP8 = { mimeType: "video/VP8", clockRate: 90000 };
const RTX = { mimeType: "video/rtx", clockRate: 90000 };

function createMemoryStorage() {
  const store = new Map();
  return {
    store,
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
  };
}

test("browserSupportsH265 detects compatible H.265/HEVC decode capabilities", () => {
  assert.equal(browserSupportsH265(null), false);
  assert.equal(browserSupportsH265({ codecs: [] }), false);
  assert.equal(browserSupportsH265({ codecs: [VP8, H264_HIGH, RTX] }), false);
  assert.equal(browserSupportsH265({ codecs: [H265_MAIN10, H264_HIGH] }), false);
  assert.equal(browserSupportsH265({ codecs: [VP8, H265_MAIN, H264_HIGH, RTX] }), true);
  assert.equal(browserSupportsH265({ codecs: [{ mimeType: "video/hevc", clockRate: 90000 }] }), true);
});

test("answerSupportsH265 accurately inspects negotiated SDP video m-line", () => {
  const h265Answer = {
    type: "answer",
    sdp: [
      "v=0",
      "m=video 9 UDP/TLS/RTP/SAVPF 104 102",
      "a=rtpmap:104 H265/90000",
      "a=rtpmap:102 H264/90000",
      "m=audio 9 UDP/TLS/RTP/SAVPF 111",
      "a=rtpmap:111 opus/48000/2",
    ].join("\r\n"),
  };
  const h264Answer = {
    type: "answer",
    sdp: [
      "v=0",
      "m=video 9 UDP/TLS/RTP/SAVPF 102 104",
      "a=rtpmap:102 H264/90000",
      "a=rtpmap:104 H265/90000",
    ].join("\r\n"),
  };
  const h264Only = "v=0\r\nm=video 9 UDP/TLS/RTP/SAVPF 102\r\na=rtpmap:102 H264/90000\r\n";

  assert.equal(answerSupportsH265(h265Answer), true);
  assert.equal(answerSupportsH265(h264Answer), false);
  assert.equal(answerSupportsH265(h264Only), false);
  assert.equal(answerSupportsH265(null), false);
});

test("prioritizeOfferCodec orders H.265 first when preferred and keeps H.264 fallback", () => {
  const capsWithH265 = { codecs: [VP8, H264_HIGH, H264_BASE, H265_MAIN, RTX] };
  const capsH264Only = { codecs: [VP8, H264_HIGH, H264_BASE, RTX] };

  let applied = null;
  const transceiver = { setCodecPreferences(list) { applied = list; } };
  const resOff = prioritizeOfferCodec(transceiver, false, capsWithH265);
  assert.equal(resOff.applied, true);
  assert.equal(resOff.preferred, "h264");
  assert.equal(resOff.h265Requested, false);
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H264", "video/H264", "video/rtx"],
  );

  applied = null;
  const resOn = prioritizeOfferCodec(transceiver, true, capsWithH265);
  assert.equal(resOn.applied, true);
  assert.equal(resOn.preferred, "h265");
  assert.equal(resOn.h265Requested, true);
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H265", "video/H264", "video/H264", "video/rtx"],
  );

  applied = null;
  const resFallback = prioritizeOfferCodec(transceiver, true, capsH264Only);
  assert.equal(resFallback.applied, true);
  assert.equal(resFallback.preferred, "h264");
  assert.equal(resFallback.h265Requested, false);
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H264", "video/H264", "video/rtx"],
  );

  let calls = 0;
  applied = null;
  const rtxRejecting = {
    setCodecPreferences(list) {
      calls++;
      if (list.some((c) => c.mimeType === "video/rtx")) {
        throw new Error("RTX not allowed in preferences");
      }
      applied = list;
    },
  };
  const resNoRtx = prioritizeOfferCodec(rtxRejecting, true, capsWithH265);
  assert.equal(calls, 2);
  assert.equal(resNoRtx.preferred, "h265");
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H265", "video/H264", "video/H264"],
  );

  const noH264 = prioritizeOfferCodec(transceiver, false, { codecs: [VP8] });
  assert.equal(noH264.hasH264, false);
  assert.equal(noH264.applied, false);
});

test("Smart H.265 preference defaults ON, persists opt-out, and honors 24h circuit breaker", () => {
  assert.equal(normalizeCodecName("video/H265"), "h265");
  assert.equal(normalizeCodecName("HEVC"), "h265");
  assert.equal(normalizeCodecName("video/h264"), "h264");
  assert.equal(normalizeCodecName("vp8"), "");

  assert.equal(formatCodecBadge("h265"), "H.265");
  assert.equal(formatCodecBadge("video/HEVC"), "H.265");
  assert.equal(formatCodecBadge("h264"), "H.264");
  assert.equal(formatCodecBadge(""), "H.264");

  const storage = createMemoryStorage();
  const caps = { codecs: [H264_HIGH, H265_MAIN] };

  // Default ON when storage is unset
  assert.equal(loadPreferH265(storage), true);
  assert.equal(shouldRequestH265({ deviceKey: "pc2", storage, capabilities: caps, now: 1000 }), true);

  // Explicit opt-out persists as "0"
  savePreferH265(false, storage);
  assert.equal(storage.store.get(HEVC_PREF_STORAGE_KEY), "0");
  assert.equal(loadPreferH265(storage), false);
  assert.equal(shouldRequestH265({ deviceKey: "pc2", storage, capabilities: caps, now: 1000 }), false);

  // Re-enabling sets "1"
  savePreferH265(true, storage);
  assert.equal(storage.store.get(HEVC_PREF_STORAGE_KEY), "1");
  assert.equal(loadPreferH265(storage), true);

  // Circuit breaker blocks tripped device for 24h without affecting sibling devices
  tripH265Fallback("pc2", "first-frame-timeout", storage, 10_000);
  assert.equal(isH265Tripped("pc2", storage, 20_000), true);
  assert.equal(isH265Tripped("eagle", storage, 20_000), false);
  assert.equal(shouldRequestH265({ deviceKey: "pc2", storage, capabilities: caps, now: 20_000 }), false);
  assert.equal(shouldRequestH265({ deviceKey: "eagle", storage, capabilities: caps, now: 20_000 }), true);
  assert.equal(shouldRequestH265({ deviceKey: "eagle", forceH264: true, storage, capabilities: caps, now: 20_000 }), false);

  // Expires cleanly after TTL
  assert.equal(isH265Tripped("pc2", storage, 10_000 + HEVC_FALLBACK_TTL_MS + 1), false);
  assert.equal(shouldRequestH265({ deviceKey: "pc2", storage, capabilities: caps, now: 10_000 + HEVC_FALLBACK_TTL_MS + 1 }), true);

  // Manual clear resets immediately
  tripH265Fallback("pc2", "decode-stalled", storage, 50_000);
  clearH265Fallbacks(storage);
  assert.equal(isH265Tripped("pc2", storage, 51_000), false);

  const plan = selectOfferCodecs(true, caps);
  assert.equal(plan.useH265, true);
  assert.equal(plan.withoutRtx[0].mimeType, "video/H265");
  assert.equal(plan.withoutRtx[1].mimeType, "video/H264");
});

test("createH265Watchdog trips after 2s without frame and cancels cleanly when frame arrives", () => {
  assert.equal(HEVC_WATCHDOG_MS, 2000);

  let scheduledFn = null;
  let scheduledMs = 0;
  let cleared = 0;
  const trips = [];

  const wd1 = createH265Watchdog({
    timeoutMs: 2000,
    onTrip: (r) => trips.push(r),
    setTimer: (fn, ms) => {
      scheduledFn = fn;
      scheduledMs = ms;
      return 42;
    },
    clearTimer: () => {
      cleared += 1;
      scheduledFn = null;
    },
  });

  assert.equal(wd1.arm(), true);
  assert.equal(wd1.arm(), false); // idempotent
  assert.equal(scheduledMs, 2000);
  assert.equal(wd1.isArmed(), true);

  scheduledFn();
  assert.deepEqual(trips, ["first-frame-timeout"]);
  assert.equal(wd1.isTripped(), true);
  assert.equal(wd1.arm(), false); // never re-arms after trip

  // Frame arriving before timeout cancels cleanly and prevents future arming
  const trips2 = [];
  const wd2 = createH265Watchdog({
    timeoutMs: 2000,
    onTrip: (r) => trips2.push(r),
    setTimer: (fn) => {
      scheduledFn = fn;
      return 99;
    },
    clearTimer: () => {
      cleared += 1;
      scheduledFn = null;
    },
  });
  assert.equal(wd2.arm(), true);
  wd2.markFrame();
  assert.equal(wd2.isArmed(), false);
  assert.equal(wd2.arm(), false);
  assert.equal(trips2.length, 0);
  assert.ok(cleared >= 1);
});

test("mountVideoCodecSettings defaults ON when supported and clears fallbacks when re-enabled", () => {
  const makeMockDoc = () => {
    let listener = null;
    const toggle = {
      checked: false,
      disabled: false,
      addEventListener(ev, fn) {
        if (ev === "change") listener = fn;
      },
      triggerChange(val) {
        this.checked = val;
        listener?.();
      },
    };
    const row = { dataset: {} };
    const hint = { hidden: true };
    const badge = { hidden: true };
    return {
      toggle,
      row,
      hint,
      badge,
      querySelector(sel) {
        if (sel === "#prefer-h265-toggle") return toggle;
        if (sel === "#prefer-h265-row") return row;
        if (sel === "#prefer-h265-hint") return hint;
        if (sel === "#video-codec-badge") return badge;
        return null;
      },
    };
  };

  const storage = createMemoryStorage();
  const docUnsupported = makeMockDoc();
  const r1 = mountVideoCodecSettings(docUnsupported, storage, { codecs: [H264_HIGH] });
  assert.equal(r1.supported, false);
  assert.equal(docUnsupported.toggle.disabled, true);
  assert.equal(docUnsupported.toggle.checked, false);
  assert.equal(docUnsupported.row.dataset.disabled, "true");
  assert.equal(docUnsupported.hint.hidden, false);
  assert.equal(docUnsupported.badge.hidden, true);

  const docSupported = makeMockDoc();
  const r2 = mountVideoCodecSettings(docSupported, storage, { codecs: [H265_MAIN, H264_HIGH] });
  assert.equal(r2.supported, true);
  assert.equal(docSupported.toggle.disabled, false);
  assert.equal(docSupported.toggle.checked, true); // smart default ON
  assert.equal(docSupported.hint.hidden, true);
  assert.equal(docSupported.badge.hidden, false);

  tripH265Fallback("pc2", "first-frame-timeout", storage);
  docSupported.toggle.triggerChange(false);
  assert.equal(loadPreferH265(storage), false);
  docSupported.toggle.triggerChange(true);
  assert.equal(loadPreferH265(storage), true);
  assert.equal(isH265Tripped("pc2", storage), false); // cleared on re-enable
});

test("index.html and i18n.js wire smart H.265 toggle and 120 FPS HUD preset", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="video-codec-settings"/);
  assert.match(html, /id="prefer-h265-toggle"/);
  assert.match(html, /data-preset="smooth120"/);
  for (const key of [
    "视频编解码",
    "智能优选",
    "智能优选 H.265 硬件编码",
    "高刷 120 FPS",
    "1080p · 120fps · 20 Mbps（有线局域网）",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing i18n key: ${key}`);
  }
  assert.equal(
    translateText("pc2：H.265 首帧超时，已自动切换为 H.264", "en"),
    "pc2: H.265 playback issue detected; switched to H.264 automatically",
  );
});
