import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  HEVC_PREF_STORAGE_KEY,
  browserSupportsH265,
  formatCodecBadge,
  loadPreferH265,
  mountVideoCodecSettings,
  normalizeCodecName,
  prioritizeOfferCodec,
  savePreferH265,
  selectOfferCodecs,
} from "./web/video-codec.js";
import { ZH_TO_EN } from "./web/i18n.js";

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

test("browserSupportsH265 detects compatible H.265/HEVC decode capabilities", () => {
  assert.equal(browserSupportsH265(null), false);
  assert.equal(browserSupportsH265({ codecs: [] }), false);
  assert.equal(browserSupportsH265({ codecs: [VP8, H264_HIGH, RTX] }), false);
  assert.equal(browserSupportsH265({ codecs: [H265_MAIN10, H264_HIGH] }), false);
  assert.equal(browserSupportsH265({ codecs: [VP8, H265_MAIN, H264_HIGH, RTX] }), true);
  assert.equal(browserSupportsH265({ codecs: [{ mimeType: "video/hevc", clockRate: 90000 }] }), true);
});

test("prioritizeOfferCodec orders H.265 first only when opted in and keeps H.264 fallback", () => {
  const capsWithH265 = { codecs: [VP8, H264_HIGH, H264_BASE, H265_MAIN, RTX] };
  const capsH264Only = { codecs: [VP8, H264_HIGH, H264_BASE, RTX] };

  // 1. Default OFF -> H.264 + RTX only (never includes H.265).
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

  // 2. Opt-in ON + browser supports H.265 -> H.265 first, H.264 right behind as fallback, RTX retained.
  applied = null;
  const resOn = prioritizeOfferCodec(transceiver, true, capsWithH265);
  assert.equal(resOn.applied, true);
  assert.equal(resOn.preferred, "h265");
  assert.equal(resOn.h265Requested, true);
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H265", "video/H264", "video/H264", "video/rtx"],
  );

  // 3. Opt-in ON + browser lacks H.265 -> seamless H.264 fallback.
  applied = null;
  const resFallback = prioritizeOfferCodec(transceiver, true, capsH264Only);
  assert.equal(resFallback.applied, true);
  assert.equal(resFallback.preferred, "h264");
  assert.equal(resFallback.h265Requested, false);
  assert.deepEqual(
    applied.map((c) => c.mimeType),
    ["video/H264", "video/H264", "video/rtx"],
  );

  // 4. Transceiver rejecting RTX retries without RTX while preserving [H.265, H.264] order.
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

  // 5. Missing H.264 is reported so caller can show Firefox OpenH264 guidance.
  const noH264 = prioritizeOfferCodec(transceiver, false, { codecs: [VP8] });
  assert.equal(noH264.hasH264, false);
  assert.equal(noH264.applied, false);
});

test("selectOfferCodecs, normalizeCodecName, formatCodecBadge, and preference storage", () => {
  assert.equal(normalizeCodecName("video/H265"), "h265");
  assert.equal(normalizeCodecName("HEVC"), "h265");
  assert.equal(normalizeCodecName("video/h264"), "h264");
  assert.equal(normalizeCodecName("vp8"), "");

  assert.equal(formatCodecBadge("h265"), "H.265");
  assert.equal(formatCodecBadge("video/HEVC"), "H.265");
  assert.equal(formatCodecBadge("h264"), "H.264");
  assert.equal(formatCodecBadge(""), "H.264");
  assert.equal(formatCodecBadge(undefined), "H.264");

  const store = new Map();
  const storage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
  };
  assert.equal(loadPreferH265(storage), false);
  savePreferH265(true, storage);
  assert.equal(store.get(HEVC_PREF_STORAGE_KEY), "1");
  assert.equal(loadPreferH265(storage), true);
  savePreferH265(false, storage);
  assert.equal(loadPreferH265(storage), false);

  const plan = selectOfferCodecs(true, { codecs: [H264_HIGH, H265_MAIN] });
  assert.equal(plan.useH265, true);
  assert.equal(plan.withoutRtx[0].mimeType, "video/H265");
  assert.equal(plan.withoutRtx[1].mimeType, "video/H264");
});

test("mountVideoCodecSettings disables toggle when unsupported and persists when supported", () => {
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

  const store = new Map();
  const storage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
  };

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
  assert.equal(docSupported.toggle.checked, false);
  assert.equal(docSupported.hint.hidden, true);
  assert.equal(docSupported.badge.hidden, false);
  docSupported.toggle.triggerChange(true);
  assert.equal(loadPreferH265(storage), true);
});

test("index.html and i18n.js wire H.265 toggle and 120 FPS HUD preset", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="video-codec-settings"/);
  assert.match(html, /id="prefer-h265-toggle"/);
  assert.match(html, /data-preset="smooth120"/);
  for (const key of [
    "视频编解码",
    "优先 H.265 硬件编码（实验）",
    "高刷 120 FPS",
    "1080p · 120fps · 20 Mbps（有线局域网）",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing i18n key: ${key}`);
  }
});
