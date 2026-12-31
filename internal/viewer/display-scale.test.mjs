import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  AUTO_MATCH_RES_KEY,
  DISPLAY_SCALE_KEY,
  computeEdgePan,
  computePictureLayout,
  loadAutoMatchRes,
  loadScaleMode,
  mountAutoMatchResSetting,
  normalizeScaleMode,
  pickBestAutoMatchMode,
  saveAutoMatchRes,
  saveScaleMode,
} from "./web/display-scale.js";
import { makeDisplays, savePreferredResolution } from "./web/displays.js";

const here = dirname(fileURLToPath(import.meta.url));

function memoryStorage() {
  const map = new Map();
  return {
    getItem: (k) => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => map.set(k, String(v)),
    removeItem: (k) => map.delete(k),
  };
}

test("normalizeScaleMode and preference persistence handle defaults and invalid values", () => {
  assert.equal(DISPLAY_SCALE_KEY, "linzhuo.display.scaleMode.v1");
  assert.equal(AUTO_MATCH_RES_KEY, "linzhuo.display.autoMatchRes.v1");

  assert.equal(normalizeScaleMode("fit"), "fit");
  assert.equal(normalizeScaleMode("native"), "native");
  assert.equal(normalizeScaleMode("FILL"), "fill");
  assert.equal(normalizeScaleMode("  Native "), "native");
  assert.equal(normalizeScaleMode("stretch"), "fit");
  assert.equal(normalizeScaleMode(null), "fit");
  assert.equal(normalizeScaleMode(undefined), "fit");

  const store = memoryStorage();
  assert.equal(loadScaleMode(store), "fit");
  assert.equal(saveScaleMode("native", store), "native");
  assert.equal(loadScaleMode(store), "native");
  assert.equal(store.getItem(DISPLAY_SCALE_KEY), "native");
  assert.equal(saveScaleMode("unknown", store), "fit");
  assert.equal(loadScaleMode(store), "fit");

  // Auto-match resolution MUST default to false (strictly opt-in).
  assert.equal(loadAutoMatchRes(store), false);
  assert.equal(saveAutoMatchRes(true, store), true);
  assert.equal(loadAutoMatchRes(store), true);
  assert.equal(store.getItem(AUTO_MATCH_RES_KEY), "1");
  assert.equal(saveAutoMatchRes(false, store), false);
  assert.equal(loadAutoMatchRes(store), false);

  // Storage failures never throw.
  const broken = {
    getItem() { throw new Error("blocked"); },
    setItem() { throw new Error("quota"); },
  };
  assert.equal(loadScaleMode(broken), "fit");
  assert.equal(saveScaleMode("fill", broken), "fill");
  assert.equal(loadAutoMatchRes(broken), false);
  assert.equal(saveAutoMatchRes(true, broken), true);
});

test("computePictureLayout preserves exact fit geometry and resets pan", () => {
  // 16:9 remote in 4:3 stage -> letterboxed
  const fit = computePictureLayout({
    stageWidth: 800,
    stageHeight: 600,
    videoWidth: 1920,
    videoHeight: 1080,
    mode: "fit",
    panX: 120,
    panY: -80,
    dpr: 2,
  });
  assert.equal(fit.valid, true);
  assert.equal(fit.mode, "fit");
  assert.equal(fit.width, 800);
  assert.equal(fit.height, 450);
  assert.equal(fit.panX, 0);
  assert.equal(fit.panY, 0);
  assert.equal(fit.maxPanX, 0);
  assert.equal(fit.maxPanY, 0);
  assert.equal(fit.canPan, false);
  assert.equal(fit.offsetX, 0);
  assert.equal(fit.offsetY, 75);

  // Invalid dimensions
  const bad = computePictureLayout({ stageWidth: 0, stageHeight: 600, videoWidth: 1920, videoHeight: 1080 });
  assert.equal(bad.valid, false);
  assert.equal(bad.canPan, false);
});

test("computePictureLayout handles native 1:1 mode across 1x and HiDPI DPR with pan clamping", () => {
  // 4K remote on 1080p@1x laptop -> overflows symmetrically and clamps pan
  const native1x = computePictureLayout({
    stageWidth: 1920,
    stageHeight: 1080,
    videoWidth: 3840,
    videoHeight: 2160,
    mode: "native",
    panX: 5000,
    panY: -5000,
    dpr: 1,
  });
  assert.equal(native1x.valid, true);
  assert.equal(native1x.width, 3840);
  assert.equal(native1x.height, 2160);
  assert.equal(native1x.maxPanX, 960);
  assert.equal(native1x.maxPanY, 540);
  assert.equal(native1x.panX, 960);
  assert.equal(native1x.panY, -540);
  assert.equal(native1x.canPan, true);
  assert.equal(native1x.offsetX, 0); // Far-left edge aligned with viewport left
  assert.equal(native1x.offsetY, -1080); // Far-bottom edge aligned with viewport bottom

  // 4K remote on 1920x1080 CSS stage @ 2x Retina -> exact 1 physical pixel = 1 remote pixel, no pan needed
  const nativeRetinaExact = computePictureLayout({
    stageWidth: 1920,
    stageHeight: 1080,
    videoWidth: 3840,
    videoHeight: 2160,
    mode: "native",
    panX: 100,
    panY: 100,
    dpr: 2,
  });
  assert.equal(nativeRetinaExact.width, 1920);
  assert.equal(nativeRetinaExact.height, 1080);
  assert.equal(nativeRetinaExact.maxPanX, 0);
  assert.equal(nativeRetinaExact.maxPanY, 0);
  assert.equal(nativeRetinaExact.panX, 0);
  assert.equal(nativeRetinaExact.panY, 0);
  assert.equal(nativeRetinaExact.canPan, false);

  // 4K remote on MacBook 1440x900 CSS stage @ 2x Retina -> 1920x1080 CSS px -> overflows cleanly
  const nativeRetinaOverflow = computePictureLayout({
    stageWidth: 1440,
    stageHeight: 900,
    videoWidth: 3840,
    videoHeight: 2160,
    mode: "native",
    panX: -120,
    panY: 50,
    dpr: 2,
  });
  assert.equal(nativeRetinaOverflow.width, 1920);
  assert.equal(nativeRetinaOverflow.height, 1080);
  assert.equal(nativeRetinaOverflow.maxPanX, 240);
  assert.equal(nativeRetinaOverflow.maxPanY, 90);
  assert.equal(nativeRetinaOverflow.panX, -120);
  assert.equal(nativeRetinaOverflow.panY, 50);
  assert.equal(nativeRetinaOverflow.canPan, true);

  // Smaller 720p remote on 1080p@1x -> centered without panning
  const smallCentered = computePictureLayout({
    stageWidth: 1920,
    stageHeight: 1080,
    videoWidth: 1280,
    videoHeight: 720,
    mode: "native",
    panX: 40,
    panY: -40,
    dpr: 1,
  });
  assert.equal(smallCentered.width, 1280);
  assert.equal(smallCentered.height, 720);
  assert.equal(smallCentered.canPan, false);
  assert.equal(smallCentered.offsetX, 320);
  assert.equal(smallCentered.offsetY, 180);
});

test("computePictureLayout handles fill mode edge-to-edge without black bars", () => {
  // 16:9 video in 16:10 window -> overflows horizontally only
  const fillX = computePictureLayout({
    stageWidth: 1440,
    stageHeight: 900,
    videoWidth: 1920,
    videoHeight: 1080,
    mode: "fill",
    panX: 1000,
    panY: 1000,
  });
  assert.equal(fillX.width, 1600);
  assert.equal(fillX.height, 900);
  assert.equal(fillX.maxPanX, 80);
  assert.equal(fillX.maxPanY, 0);
  assert.equal(fillX.panX, 80);
  assert.equal(fillX.panY, 0);
  assert.equal(fillX.overflowX, true);
  assert.equal(fillX.overflowY, false);
  assert.equal(fillX.canPan, true);

  // Same aspect ratio -> no false overflow
  const fillSame = computePictureLayout({
    stageWidth: 1280,
    stageHeight: 720,
    videoWidth: 1920,
    videoHeight: 1080,
    mode: "fill",
  });
  assert.equal(fillSame.width, 1280);
  assert.equal(fillSame.height, 720);
  assert.equal(fillSame.canPan, false);
});

test("computeEdgePan respects center deadzone, smooth edge ramp, direction, and clamping", () => {
  const base = {
    stageWidth: 1000,
    stageHeight: 600,
    currentPanX: 0,
    currentPanY: 0,
    maxPanX: 500,
    maxPanY: 300,
    edgeRatio: 0.14,
    dtMs: 16,
  };

  // Center and exact deadzone edges produce zero motion.
  for (const [pointerX, pointerY] of [[500, 300], [140, 300], [860, 300], [500, 84], [500, 516]]) {
    const res = computeEdgePan({ ...base, pointerX, pointerY });
    assert.equal(res.inEdgeZone, false);
    assert.equal(res.changed, false);
    assert.equal(res.deltaX, 0);
    assert.equal(res.deltaY, 0);
  }

  // Moving left increases panX (bringing hidden left side into view); deeper edge moves faster.
  const leftGentle = computeEdgePan({ ...base, pointerX: 100, pointerY: 300 });
  const leftHard = computeEdgePan({ ...base, pointerX: 10, pointerY: 300 });
  assert.equal(leftGentle.inEdgeZone, true);
  assert.equal(leftGentle.changed, true);
  assert.ok(leftGentle.deltaX > 0);
  assert.ok(leftHard.deltaX > leftGentle.deltaX);
  assert.equal(leftHard.deltaY, 0);

  // Moving right decreases panX; moving bottom decreases panY; moving top increases panY.
  const bottomRight = computeEdgePan({ ...base, pointerX: 990, pointerY: 590 });
  assert.ok(bottomRight.deltaX < 0);
  assert.ok(bottomRight.deltaY < 0);

  const topLeft = computeEdgePan({ ...base, pointerX: 5, pointerY: 5 });
  assert.ok(topLeft.deltaX > 0);
  assert.ok(topLeft.deltaY > 0);

  // Clamping at limit stops cleanly with changed=false once saturated.
  const nearLimit = computeEdgePan({ ...base, currentPanX: 498, pointerX: 0, pointerY: 300 });
  assert.equal(nearLimit.panX, 500);
  assert.equal(nearLimit.changed, true);

  const atLimit = computeEdgePan({ ...base, currentPanX: 500, pointerX: 0, pointerY: 300 });
  assert.equal(atLimit.panX, 500);
  assert.equal(atLimit.deltaX, 0);
  assert.equal(atLimit.changed, false);

  // Single-axis overflow ignores non-pannable axis.
  const xOnly = computeEdgePan({ ...base, maxPanY: 0, pointerX: 500, pointerY: 5 });
  assert.equal(xOnly.inEdgeZone, false);
  assert.equal(xOnly.changed, false);
  assert.equal(xOnly.panY, 0);
});

test("pickBestAutoMatchMode selects exact highest-Hz, aspect-ratio match, MacBook 16:10, and avoids flicker", () => {
  // 1. Exact match prefers highest refresh rate (accepts both refresh and hz keys).
  const exact = pickBestAutoMatchMode(
    [
      { width: 2560, height: 1440, refresh: 60 },
      { width: 1920, height: 1080, refresh: 60 },
      { width: 1920, height: 1080, refresh: 144 },
      { width: 1920, height: 1080, hz: 120 },
    ],
    1920,
    1080,
    { width: 3840, height: 2160 },
  );
  assert.deepEqual(exact, { width: 1920, height: 1080, hz: 144, refresh: 144 });

  // 2. MacBook 16:10 (2880x1800) prefers 16:10 mode (2560x1600) when available.
  const macWith1610 = pickBestAutoMatchMode(
    [
      { width: 3840, height: 2160, hz: 60 },
      { width: 2560, height: 1600, hz: 60 },
      { width: 2560, height: 1440, hz: 60 },
      { width: 1920, height: 1200, hz: 60 },
      { width: 1920, height: 1080, hz: 60 },
    ],
    2880,
    1800,
    { width: 3840, height: 2160 },
  );
  assert.deepEqual(macWith1610, { width: 2560, height: 1600, hz: 60, refresh: 60 });

  // 3. MacBook 16:10 falls back gracefully to closest 16:9 mode when host has no 16:10 modes.
  const macFallback169 = pickBestAutoMatchMode(
    [
      { width: 3840, height: 2160, hz: 60 },
      { width: 2560, height: 1440, hz: 60 },
      { width: 1920, height: 1080, hz: 60 },
      { width: 1600, height: 1200, hz: 60 },
    ],
    2880,
    1800,
    { width: 3840, height: 2160 },
  );
  assert.deepEqual(macFallback169, { width: 2560, height: 1440, hz: 60, refresh: 60 });

  // 4. Respects [1024x600, 4096x2160] bounds: 5K controller clamps down to 4K mode; tiny modes ignored.
  const clamp5k = pickBestAutoMatchMode(
    [
      { width: 5120, height: 2880, hz: 60 },
      { width: 3840, height: 2160, hz: 60 },
      { width: 800, height: 600, hz: 60 },
    ],
    5120,
    2880,
    { width: 1920, height: 1080 },
  );
  assert.deepEqual(clamp5k, { width: 3840, height: 2160, hz: 60, refresh: 60 });

  // 5. Already-matched current mode (within 40px on both axes, e.g. maximized window with 38px titlebar) -> null.
  assert.equal(
    pickBestAutoMatchMode(
      [
        { width: 3840, height: 2160, hz: 60 },
        { width: 1920, height: 1080, hz: 60 },
      ],
      1920,
      1042,
      { width: 1920, height: 1080 },
    ),
    null,
  );

  // 6. Best candidate equals current mode -> null (no flicker).
  assert.equal(
    pickBestAutoMatchMode(
      [
        { width: 1920, height: 1080, hz: 60 },
        { width: 1280, height: 720, hz: 60 },
      ],
      2560,
      1440,
      { width: 1920, height: 1080 },
    ),
    null,
  );

  // 7. Empty / unsupported / incompatible aspect ratios -> null.
  assert.equal(pickBestAutoMatchMode([], 1920, 1080), null);
  assert.equal(pickBestAutoMatchMode(null, 1920, 1080), null);
  assert.equal(pickBestAutoMatchMode([{ width: 800, height: 600, hz: 60 }], 1920, 1080), null);
  assert.equal(pickBestAutoMatchMode([{ width: 1080, height: 1920, hz: 60 }], 1920, 1080), null);
});

test("displays auto-match triggers once on connect when opted in and respects manual/per-device prefs", () => {
  const hostDisplaysPayload = {
    type: "displays",
    active: "0",
    canSwitchDisplay: false,
    canSwitchResolution: true,
    resolutionModified: false,
    displays: [
      {
        id: "0",
        name: "显示器 1",
        primary: true,
        width: 3840,
        height: 2160,
        hz: 60,
        modes: [
          { width: 3840, height: 2160, hz: 60 },
          { width: 2560, height: 1600, hz: 60 },
          { width: 1920, height: 1080, hz: 60 },
        ],
      },
    ],
  };

  // Case 1: Opt-in OFF by default -> does not send resolution-set.
  {
    const store = memoryStorage();
    const sent = [];
    const session = { fingerprint: "fp-1", control: "ctrl" };
    const displays = makeDisplays({
      current: () => session,
      send: (_ch, msg) => { sent.push(msg); return true; },
      ready: () => true,
      release: () => {},
      toast: () => {},
      getAutoMatchTarget: () => ({ width: 1920, height: 1080 }),
      storage: store,
    });
    displays.receive(session, hostDisplaysPayload);
    assert.deepEqual(sent, []);
  }

  // Case 2: Opt-in ON -> sends resolution-set ONCE on initial displays payload, never on subsequent updates.
  {
    const store = memoryStorage();
    saveAutoMatchRes(true, store);
    const sent = [];
    const session = { fingerprint: "fp-2", control: "ctrl" };
    const displays = makeDisplays({
      current: () => session,
      send: (_ch, msg) => { sent.push(msg); return true; },
      ready: () => true,
      release: () => {},
      toast: () => {},
      getAutoMatchTarget: () => ({ width: 2880, height: 1800 }),
      storage: store,
    });
    displays.receive(session, hostDisplaysPayload);
    assert.deepEqual(sent, [{
      type: "resolution-set",
      display: "0",
      width: 2560,
      height: 1600,
      hz: 60,
    }]);

    // User manually switches back to 3840x2160; subsequent displays update must NOT re-trigger auto-match.
    displays.receive(session, { ...hostDisplaysPayload, resolutionModified: false });
    assert.equal(sent.length, 1);
  }

  // Case 3: Per-device pinned resolution takes priority over global auto-match.
  {
    const store = memoryStorage();
    saveAutoMatchRes(true, store);
    savePreferredResolution("fp-3", "0", { width: 1920, height: 1080, hz: 60 }, true, store);
    const sent = [];
    const session = { fingerprint: "fp-3", control: "ctrl" };
    const displays = makeDisplays({
      current: () => session,
      send: (_ch, msg) => { sent.push(msg); return true; },
      ready: () => true,
      release: () => {},
      toast: () => {},
      getAutoMatchTarget: () => ({ width: 2880, height: 1800 }),
      storage: store,
    });
    displays.receive(session, hostDisplaysPayload);
    assert.deepEqual(sent, [{
      type: "resolution-set",
      display: "0",
      width: 1920,
      height: 1080,
      hz: 60,
    }]);
  }

  // Case 4: Background sessions do not alter host monitor resolution.
  {
    const store = memoryStorage();
    saveAutoMatchRes(true, store);
    const sent = [];
    const session = { fingerprint: "fp-4", control: "ctrl", isBackground: true };
    const displays = makeDisplays({
      current: () => null,
      send: (_ch, msg) => { sent.push(msg); return true; },
      ready: () => true,
      release: () => {},
      toast: () => {},
      getAutoMatchTarget: () => ({ width: 1920, height: 1080 }),
      storage: store,
    });
    displays.receive(session, hostDisplaysPayload);
    assert.deepEqual(sent, []);
  }
});

test("mountAutoMatchResSetting syncs checkbox state and persists toggles", () => {
  const store = memoryStorage();
  const listeners = new Map();
  const toggle = {
    checked: true,
    addEventListener(type, fn) { listeners.set(type, fn); },
  };
  const fakeDoc = {
    getElementById(id) { return id === "auto-match-res-toggle" ? toggle : null; },
  };
  const changes = [];
  const ctrl = mountAutoMatchResSetting(fakeDoc, store, { onChange: (v) => changes.push(v) });
  assert.equal(toggle.checked, false);
  assert.equal(ctrl.getEnabled(), false);

  toggle.checked = true;
  listeners.get("change")();
  assert.equal(loadAutoMatchRes(store), true);
  assert.deepEqual(changes, [true]);

  ctrl.setEnabled(false);
  assert.equal(toggle.checked, false);
  assert.equal(loadAutoMatchRes(store), false);
  assert.deepEqual(changes, [true, false]);
});

test("index.html wires display-scale.css, HUD scale slot/popover, and Settings general toggle", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /<link rel="stylesheet" href="\/display-scale\.css">/);

  const resIdx = html.indexOf('id="hud-resolution-slot"');
  const scaleIdx = html.indexOf('id="hud-scale-slot"');
  assert.ok(resIdx > 0 && scaleIdx > resIdx, "#hud-scale-slot must appear right after #hud-resolution-slot");

  assert.match(html, /id="hud-scale-btn"/);
  assert.match(html, /id="hud-scale-label"[^>]*>适应</);
  assert.match(html, /id="hud-scale-popover"/);
  assert.match(html, /data-scale-mode="fit"[^>]*aria-checked="true"/);
  assert.match(html, /data-scale-mode="native"[^>]*aria-checked="false"/);
  assert.match(html, /data-scale-mode="fill"[^>]*aria-checked="false"/);
  assert.match(html, /适应窗口/);
  assert.match(html, /1:1 原始像素/);
  assert.match(html, /撑满画面/);

  const generalPaneStart = html.indexOf('data-settings-pane="general"');
  const hostPaneStart = html.indexOf('data-settings-pane="host"');
  const toggleIdx = html.indexOf('id="auto-match-res-toggle"');
  assert.ok(
    generalPaneStart > 0 && toggleIdx > generalPaneStart && toggleIdx < hostPaneStart,
    "#auto-match-res-toggle must be inside data-settings-pane='general'",
  );
  assert.match(html, /连接时自动匹配本机分辨率/);
  assert.match(html, /支持切换分辨率的被控端将自动适配当前窗口比例，断开后自动还原（默认关闭）/);
});
