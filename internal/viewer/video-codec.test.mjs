import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  CHROMA420_RECONNECT_TOOLTIP,
  CHROMA420_UNSUPPORTED_TOOLTIP,
  CHROMA444_ACTIVE_TOOLTIP,
  CHROMA444_FALLBACK_TTL_MS,
  CHROMA444_OFF_PENDING_TOOLTIP,
  CHROMA444_PREF_STORAGE_KEY,
  CHROMA444_RECONNECT_STATUS_TEXT,
  CHROMA444_UNSUPPORTED_HINT,
  CHROMA444_WATCHDOG_MS,
  HEVC_FALLBACK_TTL_MS,
  HEVC_PREF_STORAGE_KEY,
  HEVC_WATCHDOG_MS,
  answerSupportsH265,
  browserSupportsH265,
  clear444FallbackNote,
  clear444Fallbacks,
  clearH265Fallbacks,
  create444Watchdog,
  createH265Watchdog,
  evaluate444HintState,
  evaluateCodecHudState,
  formatCodecBadge,
  get444FallbackNote,
  get444Preference,
  is444Tripped,
  isH265Tripped,
  loadPrefer444,
  loadPreferH265,
  mountVideoCodecSettings,
  normalizeChromaMode,
  normalizeCodecName,
  prioritizeOfferCodec,
  remember444FallbackNote,
  savePrefer444,
  savePreferH265,
  selectOfferCodecs,
  shouldRequest444,
  shouldRequestH265,
  trip444Fallback,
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

test("Sharp Text 4:4:4 defaults OFF, formats codec badges, and honors 24h circuit breaker", () => {
  assert.equal(normalizeChromaMode("444"), "444");
  assert.equal(normalizeChromaMode("yuv444p"), "444");
  assert.equal(normalizeChromaMode("420"), "420");
  assert.equal(normalizeChromaMode("unknown"), "");

  assert.equal(formatCodecBadge("h265", "444"), "H.265 4:4:4");
  assert.equal(formatCodecBadge("h264", "444"), "H.264 4:4:4");
  assert.equal(formatCodecBadge("h265", "420"), "H.265");
  assert.equal(formatCodecBadge("h264", "420"), "H.264");
  assert.equal(formatCodecBadge("h265"), "H.265");
  assert.equal(formatCodecBadge("h264"), "H.264");

  const storage = createMemoryStorage();
  // Default OFF when storage is unset
  assert.equal(loadPrefer444(storage), false);
  assert.equal(shouldRequest444({ deviceKey: "pc2", storage, now: 1000 }), false);

  // Explicit opt-in persists as "1"
  savePrefer444(true, storage);
  assert.equal(storage.store.get(CHROMA444_PREF_STORAGE_KEY), "1");
  assert.equal(loadPrefer444(storage), true);
  assert.equal(shouldRequest444({ deviceKey: "pc2", storage, now: 1000 }), true);
  assert.equal(shouldRequest444({ deviceKey: "pc2", force420: true, storage, now: 1000 }), false);

  // 24h per-device circuit breaker isolates tripped devices cleanly
  trip444Fallback("pc2", "first-frame-timeout", storage, 10_000);
  assert.equal(is444Tripped("pc2", storage, 20_000), true);
  assert.equal(is444Tripped("eagle", storage, 20_000), false);
  assert.equal(shouldRequest444({ deviceKey: "pc2", storage, now: 20_000 }), false);
  assert.equal(shouldRequest444({ deviceKey: "eagle", storage, now: 20_000 }), true);

  // Expires cleanly after 24h TTL
  assert.equal(is444Tripped("pc2", storage, 10_000 + CHROMA444_FALLBACK_TTL_MS + 1), false);
  assert.equal(shouldRequest444({ deviceKey: "pc2", storage, now: 10_000 + CHROMA444_FALLBACK_TTL_MS + 1 }), true);

  // Manual clear resets immediately
  trip444Fallback("pc2", "chroma444-decode-stalled", storage, 50_000);
  clear444Fallbacks(storage);
  assert.equal(is444Tripped("pc2", storage, 51_000), false);
});

test("create444Watchdog trips after 2s without frame and cancels when frame arrives", () => {
  assert.equal(CHROMA444_WATCHDOG_MS, 2000);

  let scheduledFn = null;
  let scheduledMs = 0;
  let cleared = 0;
  const trips = [];
  const wd = create444Watchdog({
    onTrip: (reason) => trips.push(reason),
    setTimer: (fn, ms) => {
      scheduledFn = fn;
      scheduledMs = ms;
      return 7;
    },
    clearTimer: () => {
      cleared += 1;
      scheduledFn = null;
    },
  });

  assert.equal(wd.arm(), true);
  assert.equal(scheduledMs, 2000);
  scheduledFn();
  assert.deepEqual(trips, ["first-frame-timeout"]);
  assert.equal(wd.isTripped(), true);

  const trips2 = [];
  const wd2 = create444Watchdog({
    onTrip: (reason) => trips2.push(reason),
    setTimer: (fn) => {
      scheduledFn = fn;
      return 8;
    },
    clearTimer: () => {
      cleared += 1;
      scheduledFn = null;
    },
  });
  assert.equal(wd2.arm(), true);
  wd2.markFrame();
  assert.equal(wd2.isArmed(), false);
  assert.equal(trips2.length, 0);
  assert.ok(cleared >= 1);
});

test("mountVideoCodecSettings wires #prefer-444-toggle default OFF and clears fallbacks on re-enable", () => {
  let listener444 = null;
  const toggle444 = {
    checked: true,
    disabled: true,
    addEventListener(ev, fn) {
      if (ev === "change") listener444 = fn;
    },
    triggerChange(val) {
      this.checked = val;
      listener444?.();
    },
  };
  const toggleH265 = { checked: false, disabled: false, addEventListener() {} };
  const doc = {
    querySelector(sel) {
      if (sel === "#prefer-h265-toggle") return toggleH265;
      if (sel === "#prefer-444-toggle") return toggle444;
      return null;
    },
  };
  const storage = createMemoryStorage();
  trip444Fallback("pc2", "first-frame-timeout", storage);

  // Even on H.264-only browser, 4:4:4 toggle mounts cleanly and defaults OFF.
  const res = mountVideoCodecSettings(doc, storage, { codecs: [H264_HIGH] });
  assert.equal(res.supported, false);
  assert.equal(res.prefer444Mounted, true);
  assert.equal(toggle444.disabled, false);
  assert.equal(toggle444.checked, false);

  toggle444.triggerChange(true);
  assert.equal(loadPrefer444(storage), true);
  assert.equal(is444Tripped("pc2", storage), false);

  toggle444.triggerChange(false);
  assert.equal(loadPrefer444(storage), false);
});

test("index.html and i18n.js mount #prefer-444-toggle (OFF) and #host-mute-speaker-toggle (ON)", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="prefer-444-toggle"[^>]*type="checkbox"/);
  assert.doesNotMatch(html, /id="prefer-444-toggle"[^>]*\bchecked\b/);
  assert.match(html, /id="settings-panel-host"/);
  assert.match(html, /id="host-mute-speaker-toggle"[^>]*type="checkbox"[^>]*\bchecked\b/);

  for (const key of [
    "锐利文字 · 4:4:4 原色模式",
    "保留全色度信息，显著提升代码编辑器与设计稿彩色小字清晰度；开启后需较高带宽，若 2 秒内解码异常将自动回退 4:2:0（重连后生效）",
    "被控端 4:4:4 原色硬件编码不可用，已自动回退 4:2:0…",
    "本机声音外放",
    "被控传声时自动静音本机扬声器",
    "默认开启，防止同屋多机同时外放产生回音；远程协助对方需听声音时可关闭（断连始终自动恢复原状态）",
    "已开启：被控传声时将自动静音本机扬声器（断连自动恢复）。",
    "已关闭：被控传声时将保留本机扬声器外放。",
    "无法保存本机扬声器静音设置",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing i18n key: ${key}`);
  }
  assert.equal(
    translateText("pc2：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0", "en"),
    "pc2: 4:4:4 chroma decoding is unsupported on this device; switched to 4:2:0 automatically",
  );
});

test("formatCodecBadge and evaluateCodecHudState surface explicit 4:4:4 / 4:2:0 states and tooltips", () => {
  assert.equal(formatCodecBadge("h264", "420", { prefer444: true }), "H.264 4:2:0");
  assert.equal(formatCodecBadge("h265", "420", { prefer444: true }), "H.265 4:2:0");
  assert.equal(formatCodecBadge("h264", "420", { fallbackHappened: true }), "H.264 4:2:0");
  assert.equal(formatCodecBadge("h265", "444", { prefer444: false }), "H.265 4:4:4");
  assert.equal(formatCodecBadge("h264", "420", { prefer444: false }), "H.264");

  const storage = createMemoryStorage();
  assert.equal(get444Preference(storage), false);

  // Standard 4:2:0 when 4:4:4 preference is OFF
  const standard = evaluateCodecHudState(
    { key: "pc2", activeCodec: "h264", activeChroma: "420", hasFrame: true, capabilitiesReceived: true },
    { storage },
  );
  assert.equal(standard.visible, true);
  assert.equal(standard.badge, "H.264");
  assert.equal(standard.tone, "standard");
  assert.equal(standard.needsReconnect, false);
  assert.equal(standard.fallbackHappened, false);

  // 4:4:4 preference turned ON during an existing 4:2:0 session -> explicit 4:2:0 + reconnect tooltip
  savePrefer444(true, storage);
  assert.equal(get444Preference(storage), true);
  const pending = evaluateCodecHudState(
    {
      key: "pc2",
      activeCodec: "h264",
      activeChroma: "420",
      hasFrame: true,
      capabilitiesReceived: true,
      chroma444Attempted: false,
    },
    { storage },
  );
  assert.equal(pending.badge, "H.264 4:2:0");
  assert.equal(pending.tone, "pending-reconnect");
  assert.equal(pending.tooltip, CHROMA420_RECONNECT_TOOLTIP);
  assert.equal(pending.needsReconnect, true);
  assert.equal(pending.fallbackHappened, false);

  // Active 4:4:4 session -> crisp highlight pill + active tooltip
  const active444 = evaluateCodecHudState(
    {
      key: "pc2",
      activeCodec: "h265",
      activeChroma: "444",
      hasFrame: true,
      capabilitiesReceived: true,
      chroma444Attempted: true,
    },
    { storage },
  );
  assert.equal(active444.badge, "H.265 4:4:4");
  assert.equal(active444.tone, "active-444");
  assert.equal(active444.tooltip, CHROMA444_ACTIVE_TOOLTIP);
  assert.equal(active444.needsReconnect, false);

  // Active 4:4:4 session after user turned toggle OFF -> still truthfully 4:4:4 with reconnect tooltip
  savePrefer444(false, storage);
  const offPending = evaluateCodecHudState(
    { key: "pc2", activeCodec: "h265", activeChroma: "444", hasFrame: true, capabilitiesReceived: true },
    { storage },
  );
  assert.equal(offPending.badge, "H.265 4:4:4");
  assert.equal(offPending.tone, "active-444");
  assert.equal(offPending.tooltip, CHROMA444_OFF_PENDING_TOOLTIP);
  assert.equal(offPending.needsReconnect, true);

  // Host reported 4:4:4 unsupported after reconnect attempt -> explicit 4:2:0 + unsupported tooltip
  savePrefer444(true, storage);
  const hostUnsupported = evaluateCodecHudState(
    {
      key: "pc2",
      activeCodec: "h264",
      activeChroma: "420",
      hasFrame: true,
      capabilitiesReceived: true,
      chroma444Attempted: true,
      chroma444Supported: false,
      chroma444Unavailable: true,
    },
    { storage },
  );
  assert.equal(hostUnsupported.badge, "H.264 4:2:0");
  assert.equal(hostUnsupported.tone, "fallback-420");
  assert.equal(hostUnsupported.tooltip, CHROMA420_UNSUPPORTED_TOOLTIP);
  assert.equal(hostUnsupported.fallbackHappened, true);
  assert.equal(hostUnsupported.needsReconnect, false);

  // Watchdog tripped + reconnected with force420 -> explicit 4:2:0 + unsupported tooltip
  trip444Fallback("pc2", "first-frame-timeout", storage, 50_000);
  const watchdogFallback = evaluateCodecHudState(
    {
      key: "pc2",
      activeCodec: "h265",
      activeChroma: "420",
      hasFrame: true,
      capabilitiesReceived: true,
      force420: true,
    },
    { storage, now: 55_000 },
  );
  assert.equal(watchdogFallback.badge, "H.265 4:2:0");
  assert.equal(watchdogFallback.tone, "fallback-420");
  assert.equal(watchdogFallback.tooltip, CHROMA420_UNSUPPORTED_TOOLTIP);
  assert.equal(watchdogFallback.fallbackHappened, true);
});

test("evaluate444HintState and fallback notes remember friendly 4:2:0 reasons cleanly", () => {
  const storage = createMemoryStorage();
  const now = 100_000;

  // Hidden when 4:4:4 preference is OFF
  assert.deepEqual(evaluate444HintState(null, { storage, now }), { visible: false, tone: "", text: "" });

  // Active 4:4:4 shows positive confirmation note
  savePrefer444(true, storage);
  const okHint = evaluate444HintState(
    { key: "pc2", activeCodec: "h265", activeChroma: "444", hasFrame: true },
    { storage, now },
  );
  assert.deepEqual(okHint, {
    visible: true,
    tone: "ok",
    text: "当前会话已生效：H.265 4:4:4 原色模式。",
  });

  // Fallback note recorded after host-unsupported or watchdog fallback
  remember444FallbackNote("pc2", "host-444-unsupported", storage, now);
  assert.equal(get444FallbackNote("pc2", storage, now + 1000)?.reason, "host-444-unsupported");

  const warnHint = evaluate444HintState(
    {
      key: "pc2",
      activeCodec: "h264",
      activeChroma: "420",
      hasFrame: true,
      capabilitiesReceived: true,
      chroma444Unavailable: true,
    },
    { storage, now: now + 1000 },
  );
  assert.deepEqual(warnHint, {
    visible: true,
    tone: "warn",
    text: CHROMA444_UNSUPPORTED_HINT,
  });

  // Persisted note still explains why even after disconnecting
  const disconnectedHint = evaluate444HintState(null, { storage, now: now + 2000 });
  assert.deepEqual(disconnectedHint, {
    visible: true,
    tone: "warn",
    text: CHROMA444_UNSUPPORTED_HINT,
  });

  // Clearing note resets cleanly
  clear444FallbackNote("pc2", storage);
  assert.equal(get444FallbackNote("pc2", storage, now + 3000), null);
  assert.deepEqual(evaluate444HintState(null, { storage, now: now + 3000 }), { visible: false, tone: "", text: "" });
});

test("mountVideoCodecSettings shows reconnect bar on toggle during active session and triggers reconnect", () => {
  const listeners = new Map();
  const makeEl = (id, extra = {}) => ({
    id,
    hidden: true,
    textContent: "",
    dataset: {},
    addEventListener(ev, fn) {
      listeners.set(`${id}:${ev}`, fn);
    },
    ...extra,
  });

  const toggleH265 = makeEl("prefer-h265-toggle", { checked: false, disabled: false, hidden: false });
  const toggle444 = makeEl("prefer-444-toggle", { checked: false, disabled: false, hidden: false });
  const rowH265 = makeEl("prefer-h265-row", { hidden: false });
  const hintH265 = makeEl("prefer-h265-hint", { hidden: true });
  const badge = makeEl("video-codec-badge", { hidden: true });
  const statusBar = makeEl("prefer-444-status-bar", { hidden: true });
  const statusText = makeEl("prefer-444-status-text", { hidden: false });
  const reconnectBtn = makeEl("video-codec-reconnect-btn", { hidden: false });
  const hint444 = makeEl("prefer-444-hint", { hidden: true });

  const doc = {
    querySelector(sel) {
      return {
        "#prefer-h265-toggle": toggleH265,
        "#prefer-h265-row": rowH265,
        "#prefer-h265-hint": hintH265,
        "#video-codec-badge": badge,
        "#prefer-444-toggle": toggle444,
        "#prefer-444-status-bar": statusBar,
        "#prefer-444-status-text": statusText,
        "#video-codec-reconnect-btn": reconnectBtn,
        "#prefer-444-hint": hint444,
      }[sel] || null;
    },
  };

  const storage = createMemoryStorage();
  let activeSession = null;
  let reconnectClicks = 0;
  const prefChanges = [];

  const controller = mountVideoCodecSettings(doc, storage, { codecs: [H265_MAIN, H264_HIGH] }, {
    getActiveSession: () => activeSession,
    onReconnect: () => { reconnectClicks += 1; },
    onPreferenceChange: (ev) => prefChanges.push(ev),
  });

  // Toggling with no active session keeps reconnect bar hidden
  toggle444.checked = true;
  listeners.get("prefer-444-toggle:change")();
  assert.equal(statusBar.hidden, true);
  assert.deepEqual(prefChanges.at(-1), { codec: "444", enabled: true });

  // Reset OFF, then connect a live 4:2:0 session
  toggle444.checked = false;
  listeners.get("prefer-444-toggle:change")();
  activeSession = {
    key: "pc2",
    activeCodec: "h264",
    activeChroma: "420",
    hasFrame: true,
    capabilitiesReceived: true,
    chroma444Attempted: false,
  };
  controller.syncStatus();
  assert.equal(statusBar.hidden, true);

  // Toggling 4:4:4 ON while connected shows reconnect bar immediately
  toggle444.checked = true;
  listeners.get("prefer-444-toggle:change")();
  assert.equal(statusBar.hidden, false);
  assert.equal(statusText.textContent, CHROMA444_RECONNECT_STATUS_TEXT);

  // Toggling 4:4:4 back OFF on the same 4:2:0 session hides reconnect bar cleanly
  toggle444.checked = false;
  listeners.get("prefer-444-toggle:change")();
  assert.equal(statusBar.hidden, true);

  // Toggling H.265 while connected also shows reconnect bar
  toggleH265.checked = false;
  listeners.get("prefer-h265-toggle:change")();
  assert.equal(statusBar.hidden, false);
  assert.deepEqual(prefChanges.at(-1), { codec: "h265", enabled: false });

  // Clicking one-click reconnect hides bar and invokes onReconnect callback
  listeners.get("video-codec-reconnect-btn:click")();
  assert.equal(reconnectClicks, 1);
  assert.equal(statusBar.hidden, true);

  // After reconnecting with 4:4:4 ON and host reporting 4:2:0 unsupported, hint explains why
  toggle444.checked = true;
  listeners.get("prefer-444-toggle:change")();
  listeners.get("video-codec-reconnect-btn:click")();
  assert.equal(reconnectClicks, 2);

  activeSession = {
    key: "pc2",
    activeCodec: "h264",
    activeChroma: "420",
    hasFrame: true,
    capabilitiesReceived: true,
    chroma444Attempted: true,
    chroma444Supported: false,
    chroma444Unavailable: true,
  };
  remember444FallbackNote("pc2", "host-444-unsupported", storage);
  controller.syncStatus();
  assert.equal(statusBar.hidden, true);
  assert.equal(hint444.hidden, false);
  assert.equal(hint444.dataset.tone, "warn");
  assert.equal(hint444.textContent, CHROMA444_UNSUPPORTED_HINT);
});

test("index.html, app.js, and i18n.js wire HUD codec pill, reconnect bar, and 4:4:4 status copy", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="hud-codec-pill"/);
  assert.match(html, /id="prefer-444-status-bar"[^>]*hidden/);
  assert.match(html, /id="video-codec-reconnect-btn"[^>]*>立即重连当前设备</);
  assert.match(html, /id="prefer-444-hint"[^>]*hidden/);

  const appJs = readFileSync(join(here, "web", "app.js"), "utf8");
  assert.match(appJs, /evaluateCodecHudState/);
  assert.match(appJs, /reconnectActiveSessionForCodecChange/);
  assert.match(appJs, /handleNegotiatedChroma/);

  for (const key of [
    CHROMA444_RECONNECT_STATUS_TEXT,
    "立即重连当前设备",
    CHROMA420_RECONNECT_TOOLTIP,
    CHROMA420_UNSUPPORTED_TOOLTIP,
    CHROMA444_ACTIVE_TOOLTIP,
    CHROMA444_OFF_PENDING_TOOLTIP,
    CHROMA444_UNSUPPORTED_HINT,
    "重连应用编解码设置失败",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing ZH_TO_EN key: ${key}`);
    assert.notEqual(translateText(key, "en"), key, `Expected English translation for: ${key}`);
  }

  assert.equal(
    translateText("正在重连 pc2 以应用编解码设置…", "en"),
    "Reconnecting to pc2 to apply codec settings…",
  );
  assert.equal(
    translateText("pc2：已启用 H.265 4:4:4 原色模式", "en"),
    "pc2: H.265 4:4:4 chroma mode active",
  );
  assert.equal(
    translateText("pc2：已重连，当前编码 H.264 4:2:0", "en"),
    "pc2: reconnected (H.264 4:2:0)",
  );
  assert.equal(
    translateText("当前会话已生效：H.265 4:4:4 原色模式。", "en"),
    "Active on current session: H.265 4:4:4 chroma mode.",
  );
  assert.equal(
    translateText("pc2：已尝试 4:4:4 原色，但当前浏览器内核或对方显卡不支持 4:4:4 硬件编解码，已自动保持 4:2:0", "en"),
    "pc2: tried 4:4:4 chroma, but browser engine or remote GPU lacks hardware 4:4:4 support; keeping 4:2:0",
  );
});
