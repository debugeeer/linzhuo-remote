import test from "node:test";
import assert from "node:assert/strict";
import {
  MAX_ZOOM,
  MIN_ZOOM,
  QUICK_KEYS,
  TOUCHPAD_DOUBLE_TAP_HOLD_MS,
  TOUCHPAD_DOUBLE_TAP_WINDOW_MS,
  applyPinchZoom,
  clampViewportTransform,
  classifyTwoFingerGesture,
  computeTouchpadGain,
  createTouchGestureController,
  cursorToScreenPoint,
  followCursorInViewport,
  formatZoomChipLabel,
  getQuickKeys,
  panViewport,
  resolveAndroidBackAction,
  stepTouchpadCursor,
} from "../web/touchpad.js";

function makeFakeClock(start = 1000) {
  let time = start;
  let nextId = 0;
  const timers = new Map();
  return {
    now() {
      return time;
    },
    setTimeout(fn, delay) {
      const id = ++nextId;
      timers.set(id, { fn, runAt: time + delay });
      return id;
    },
    clearTimeout(id) {
      timers.delete(id);
    },
    advance(ms) {
      time += ms;
      while (true) {
        let ready = null;
        for (const [id, item] of timers.entries()) {
          if (item.runAt <= time && (!ready || item.runAt < ready.item.runAt)) {
            ready = { id, item };
          }
        }
        if (!ready) break;
        timers.delete(ready.id);
        ready.item.fn();
      }
    },
    pendingCount() {
      return timers.size;
    },
  };
}

function makeControllerFixture(overrides = {}) {
  const clock = makeFakeClock();
  const events = [];
  const viewports = [];
  const cursors = [];
  let control = true;
  let inputMode = "touchpad";
  const bounds = {
    stageWidth: 360,
    stageHeight: 640,
    centerX: 180,
    centerY: 320,
    contentWidth: 360,
    contentHeight: 202.5,
    ...(overrides.bounds || {}),
  };

  const controller = createTouchGestureController({
    getBounds: () => bounds,
    canControl: () => control,
    getInputMode: () => inputMode,
    onMove: (x, y, reliable) => events.push({ type: "move", x, y, reliable }),
    onButton: (button, down, x, y) => events.push({ type: "button", button, down, x, y }),
    onWheel: (x, y, deltaX, deltaY) => events.push({ type: "wheel", x, y, deltaX, deltaY }),
    onReleaseDirect: () => events.push({ type: "release-direct" }),
    onViewportChange: (vp) => viewports.push(vp),
    onCursorChange: (cur) => cursors.push(cur),
    onClickFeedback: (button) => events.push({ type: "click-feedback", button }),
    clock,
  });

  return {
    clock,
    events,
    viewports,
    cursors,
    bounds,
    controller,
    setControl(next) { control = next; },
    setInputMode(next) { inputMode = next; },
  };
}

test("touchpad acceleration provides slow precision, fast acceleration, and [0, 1] clamping", () => {
  const slowGain = computeTouchpadGain(2, 0, 16);
  const mediumGain = computeTouchpadGain(12, 0, 16);
  const fastGain = computeTouchpadGain(80, 0, 16);
  assert.equal(slowGain, 0.85);
  assert.ok(mediumGain > slowGain && mediumGain < 2.6, `unexpected mediumGain=${mediumGain}`);
  assert.equal(fastGain, 2.6);

  // Moving slowly at 1x vs 3x zoom scales normalized step down proportionally when zoomed in.
  const step1x = stepTouchpadCursor({ x: 0.5, y: 0.5 }, 10, 0, 16, { width: 400, height: 225, zoom: 1 });
  const step3x = stepTouchpadCursor({ x: 0.5, y: 0.5 }, 10, 0, 16, { width: 400, height: 225, zoom: 3 });
  assert.ok(step1x.x > 0.5);
  assert.ok(Math.abs((step1x.x - 0.5) - (step3x.x - 0.5) * 3) < 1e-9);

  // Clamping at boundaries.
  const maxEdge = stepTouchpadCursor({ x: 0.99, y: 0.99 }, 500, 500, 16, { width: 360, height: 240, zoom: 1 });
  assert.equal(maxEdge.x, 1);
  assert.equal(maxEdge.y, 1);
  const minEdge = stepTouchpadCursor({ x: 0.01, y: 0.01 }, -500, -500, 16, { width: 360, height: 240, zoom: 1 });
  assert.equal(minEdge.x, 0);
  assert.equal(minEdge.y, 0);
});

test("pinch-zoom clamps scale to [1, 4], snaps 1x cleanly, and respects letterboxed pan bounds", () => {
  const portraitBounds = {
    stageWidth: 360,
    stageHeight: 640,
    centerX: 180,
    centerY: 320,
    contentWidth: 360,
    contentHeight: 200,
  };

  // Below 1x snaps back to exact 1x with zero pan.
  assert.deepEqual(
    clampViewportTransform({ zoom: 0.5, panX: 40, panY: -20 }, portraitBounds),
    { zoom: MIN_ZOOM, panX: 0, panY: 0 },
  );

  // Above 4x clamps cleanly to 4x and keeps pan within content bounds.
  const overMax = clampViewportTransform({ zoom: 6.5, panX: 9999, panY: -9999 }, portraitBounds);
  assert.equal(overMax.zoom, MAX_ZOOM);
  // maxX = (360*4 - 360)/2 = 540, maxY = (200*4 - 640)/2 = 80
  assert.equal(overMax.panX, 540);
  assert.equal(overMax.panY, -80);

  // At 2x zoom on a 360x200 letterboxed video inside 360x640 stage:
  // contentHeight*2 = 400 < 640 -> vertical pan must remain 0 so video cannot pan into black bars.
  const midZoom = clampViewportTransform({ zoom: 2, panX: 500, panY: 200 }, portraitBounds);
  assert.deepEqual(midZoom, { zoom: 2, panX: 180, panY: 0 });

  // Pinching anchored to right side shifts pan left so that point stays under the fingers.
  const zoomed = applyPinchZoom(
    { zoom: 1, panX: 0, panY: 0 },
    { prevMidX: 280, prevMidY: 320, midX: 280, midY: 320, scaleRatio: 2 },
    portraitBounds,
  );
  assert.equal(zoomed.zoom, 2);
  assert.equal(zoomed.panX, -100);
  assert.equal(zoomed.panY, 0);

  // Panning respects bounds.
  const panned = panViewport(zoomed, 500, 100, portraitBounds);
  assert.deepEqual(panned, { zoom: 2, panX: 180, panY: 0 });

  // Follow cursor pans zoomed viewport when cursor approaches far right edge.
  const followed = followCursorInViewport({ zoom: 3, panX: 0, panY: 0 }, { x: 0.98, y: 0.5 }, portraitBounds);
  assert.ok(followed.panX < 0, `expected negative panX to reveal right edge, got ${followed.panX}`);

  // Cursor screen projection matches centered zoomed geometry.
  const pt = cursorToScreenPoint({ x: 0.75, y: 0.5 }, { zoom: 2, panX: -40, panY: 0 }, portraitBounds);
  // x = 180 - 40 + (0.25 * 360 * 2) = 320, y = 320
  assert.equal(pt.x, 320);
  assert.equal(pt.y, 320);
  assert.equal(formatZoomChipLabel(2.34), "2.3× · 1×");
});

test("two-finger gesture classifier distinguishes pinch, scroll, undecided, and mode rules", () => {
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 5, totalRatio: 1.03, midMove: 4 }),
    "undecided",
  );
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 22, totalRatio: 1.05, midMove: 3 }),
    "pinch",
  );
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 8, totalRatio: 1.2, midMove: 3 }),
    "pinch",
  );
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 4, totalRatio: 1.02, midMove: 18, canControl: true, inputMode: "touchpad", zoom: 1 }),
    "scroll",
  );
  // Direct touch when already zoomed prefers panning (pinch mode).
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 4, totalRatio: 1.02, midMove: 18, canControl: true, inputMode: "direct", zoom: 2.2 }),
    "pinch",
  );
  // View-only mode always uses pinch/pan instead of remote scroll.
  assert.equal(
    classifyTwoFingerGesture({ distDelta: 4, totalRatio: 1.02, midMove: 18, canControl: false, inputMode: "touchpad", zoom: 1 }),
    "pinch",
  );
});

test("touchpad 1-finger gestures: drag, single tap, double tap, and double-tap-and-hold drag", () => {
  const f = makeControllerFixture();

  // 1) 1-finger drag moves cursor smoothly with no button clicks.
  assert.equal(f.controller.handleTouchStart([{ clientX: 100, clientY: 200 }]), true);
  f.clock.advance(16);
  f.controller.handleTouchMove([{ clientX: 140, clientY: 220 }]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.events.filter((e) => e.type === "button").length, 0);
  const moves = f.events.filter((e) => e.type === "move");
  assert.equal(moves.length, 1);
  assert.ok(moves[0].x > 0.5 && moves[0].y > 0.5);
  assert.equal(moves[0].reliable, false);

  // 2) 1-finger tap fires left-click after double-tap grace window.
  f.events.length = 0;
  f.controller.handleTouchStart([{ clientX: 120, clientY: 220 }]);
  f.clock.advance(60);
  f.controller.handleTouchEnd([]);
  assert.equal(f.events.length, 0);
  f.clock.advance(TOUCHPAD_DOUBLE_TAP_WINDOW_MS);
  assert.deepEqual(
    f.events.filter((e) => e.type === "button").map((e) => [e.button, e.down]),
    [[0, true], [0, false]],
  );

  // 3) Double-tap fires clean double-click immediately on second lift.
  f.events.length = 0;
  f.controller.handleTouchStart([{ clientX: 120, clientY: 220 }]);
  f.clock.advance(40);
  f.controller.handleTouchEnd([]);
  f.clock.advance(80);
  f.controller.handleTouchStart([{ clientX: 122, clientY: 221 }]);
  f.clock.advance(40);
  f.controller.handleTouchEnd([]);
  assert.deepEqual(
    f.events.filter((e) => e.type === "button").map((e) => [e.button, e.down]),
    [[0, true], [0, false], [0, true], [0, false]],
  );

  // 4) Double-tap-and-hold-drag holds left button, sends reliable moves, releases on touchend.
  f.events.length = 0;
  f.controller.handleTouchStart([{ clientX: 120, clientY: 220 }]);
  f.clock.advance(40);
  f.controller.handleTouchEnd([]);
  f.clock.advance(70);
  f.controller.handleTouchStart([{ clientX: 120, clientY: 220 }]);
  f.clock.advance(TOUCHPAD_DOUBLE_TAP_HOLD_MS);
  assert.equal(f.controller.getState().dragging, true);
  f.clock.advance(16);
  f.controller.handleTouchMove([{ clientX: 165, clientY: 230 }]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().dragging, false);
  assert.deepEqual(
    f.events.map((e) => [e.type, e.button ?? null, e.down ?? null, e.reliable ?? null]),
    [
      ["button", 0, true, null],
      ["move", null, null, true],
      ["button", 0, false, null],
    ],
  );
});

test("touchpad 2-finger gestures: right-click tap (staggered lift), smooth scroll, and pinch-to-zoom", () => {
  const f = makeControllerFixture();

  // 1) 2-finger tap with staggered lift and tiny 2px jitter emits right-click.
  f.controller.handleTouchStart([
    { clientX: 120, clientY: 250 },
    { clientX: 200, clientY: 250 },
  ]);
  f.clock.advance(70);
  // First finger lifts, second stays 20ms with tiny 2px jitter.
  f.controller.handleTouchEnd([{ clientX: 200, clientY: 250 }]);
  f.clock.advance(10);
  f.controller.handleTouchMove([{ clientX: 201, clientY: 251 }]);
  f.clock.advance(10);
  f.controller.handleTouchEnd([]);
  assert.deepEqual(
    f.events.filter((e) => e.type === "button").map((e) => [e.button, e.down]),
    [[2, true], [2, false]],
  );

  // 2) 2-finger vertical & horizontal drag emits remote mouse wheel scroll.
  f.events.length = 0;
  f.controller.handleTouchStart([
    { clientX: 120, clientY: 300 },
    { clientX: 200, clientY: 300 },
  ]);
  f.clock.advance(16);
  f.controller.handleTouchMove([
    { clientX: 130, clientY: 270 },
    { clientX: 210, clientY: 270 },
  ]);
  f.controller.handleTouchEnd([]);
  const wheels = f.events.filter((e) => e.type === "wheel");
  assert.equal(wheels.length, 1);
  assert.ok(wheels[0].deltaY > 0, "dragging fingers upward should produce positive deltaY (scroll down)");
  assert.ok(wheels[0].deltaX < 0, "dragging fingers rightward should produce negative deltaX");

  // 3) 2-finger pinch zooms viewport smoothly up to 4x and marks zoomed=true.
  f.events.length = 0;
  f.controller.handleTouchStart([
    { clientX: 140, clientY: 320 },
    { clientX: 220, clientY: 320 },
  ]);
  f.clock.advance(16);
  f.controller.handleTouchMove([
    { clientX: 100, clientY: 320 },
    { clientX: 260, clientY: 320 },
  ]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().viewport.zoom, 2);
  assert.equal(f.controller.getState().zoomed, true);
  assert.equal(f.events.filter((e) => e.type === "button" || e.type === "wheel").length, 0);
});

test("direct touch mode passes 1-finger touches through and releases direct input on 2-finger pinch", () => {
  const f = makeControllerFixture();
  f.setInputMode("direct");

  // 1-finger touch is NOT intercepted in direct touch mode.
  assert.equal(f.controller.handleTouchStart([{ clientX: 150, clientY: 250 }]), false);

  // 2-finger touch intercepts, calls onReleaseDirect, and zooms smoothly.
  assert.equal(
    f.controller.handleTouchStart([
      { clientX: 130, clientY: 320 },
      { clientX: 230, clientY: 320 },
    ]),
    true,
  );
  assert.equal(f.events.some((e) => e.type === "release-direct"), true);
  f.controller.handleTouchMove([
    { clientX: 80, clientY: 320 },
    { clientX: 280, clientY: 320 },
  ]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().viewport.zoom, 2);
});

test("view-only mode allows pinch-to-zoom and 1-finger pan without emitting remote input", () => {
  const f = makeControllerFixture();
  f.setControl(false);

  // At 1x zoom, 1-finger touch does nothing.
  assert.equal(f.controller.handleTouchStart([{ clientX: 150, clientY: 250 }]), false);

  // Pinch zoom works in view-only mode.
  f.controller.handleTouchStart([
    { clientX: 130, clientY: 320 },
    { clientX: 230, clientY: 320 },
  ]);
  f.controller.handleTouchMove([
    { clientX: 80, clientY: 320 },
    { clientX: 280, clientY: 320 },
  ]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().viewport.zoom, 2);

  // Now 1-finger drag pans locally.
  assert.equal(f.controller.handleTouchStart([{ clientX: 150, clientY: 320 }]), true);
  f.controller.handleTouchMove([{ clientX: 210, clientY: 320 }]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().viewport.panX, 60);
  assert.equal(f.events.length, 0);
});

test("quick-key definitions cover all 12 combos and adapt cleanly for macOS hosts", () => {
  const labels = QUICK_KEYS.map((k) => k.label);
  assert.deepEqual(labels, [
    "Esc", "Tab", "Ctrl+C", "Ctrl+V", "Ctrl+Z", "Win", "Alt+Tab", "←", "↑", "↓", "→", "Del",
  ]);

  const winKeys = getQuickKeys("windows");
  const byId = Object.fromEntries(winKeys.map((k) => [k.id, k]));
  assert.deepEqual(byId.esc.codes, ["Escape"]);
  assert.deepEqual(byId.tab.codes, ["Tab"]);
  assert.deepEqual(byId.copy.codes, ["ControlLeft", "KeyC"]);
  assert.deepEqual(byId.paste.codes, ["ControlLeft", "KeyV"]);
  assert.deepEqual(byId.undo.codes, ["ControlLeft", "KeyZ"]);
  assert.deepEqual(byId.meta.codes, ["MetaLeft"]);
  assert.deepEqual(byId["switch-app"].codes, ["AltLeft", "Tab"]);
  assert.deepEqual(byId["arrow-left"].codes, ["ArrowLeft"]);
  assert.deepEqual(byId["arrow-up"].codes, ["ArrowUp"]);
  assert.deepEqual(byId["arrow-down"].codes, ["ArrowDown"]);
  assert.deepEqual(byId["arrow-right"].codes, ["ArrowRight"]);
  assert.deepEqual(byId.delete.codes, ["Delete"]);

  // Caller mutation must not alter module defaults.
  byId.copy.codes.push("KeyX");
  assert.deepEqual(getQuickKeys("windows").find((k) => k.id === "copy").codes, ["ControlLeft", "KeyC"]);

  // macOS host adapts copy/paste/undo/meta/switch-app to Command (MetaLeft).
  const macKeys = Object.fromEntries(getQuickKeys("darwin").map((k) => [k.id, k]));
  assert.equal(macKeys.copy.label, "Cmd+C");
  assert.deepEqual(macKeys.copy.codes, ["MetaLeft", "KeyC"]);
  assert.equal(macKeys.paste.label, "Cmd+V");
  assert.deepEqual(macKeys.paste.codes, ["MetaLeft", "KeyV"]);
  assert.equal(macKeys.undo.label, "Cmd+Z");
  assert.deepEqual(macKeys.undo.codes, ["MetaLeft", "KeyZ"]);
  assert.equal(macKeys.meta.label, "Cmd");
  assert.equal(macKeys["switch-app"].label, "Cmd+Tab");
  assert.deepEqual(macKeys["switch-app"].codes, ["MetaLeft", "Tab"]);
});

test("back button hierarchy closes dialog, then quick-keys, then resets zoom before disconnecting", () => {
  assert.equal(
    resolveAndroidBackAction({ dialogOpen: true, quickKeysOpen: true, zoom: 2.5 }),
    "close-dialog",
  );
  assert.equal(
    resolveAndroidBackAction({ dialogOpen: false, quickKeysOpen: true, zoom: 2.5 }),
    "close-quick-keys",
  );
  assert.equal(
    resolveAndroidBackAction({ dialogOpen: false, quickKeysOpen: false, zoom: 2.5 }),
    "reset-zoom",
  );
  assert.equal(
    resolveAndroidBackAction({ dialogOpen: false, quickKeysOpen: false, zoom: 1.02 }),
    "disconnect",
  );
  assert.equal(
    resolveAndroidBackAction({ dialogOpen: false, quickKeysOpen: false, zoom: 1 }),
    "disconnect",
  );
});

test("state resets cleanly on PiP entry and disconnect (zoom 1x, cancels timers, releases drag)", () => {
  const f = makeControllerFixture();

  // Zoom in, move cursor, and start a drag.
  f.controller.handleTouchStart([
    { clientX: 130, clientY: 320 },
    { clientX: 230, clientY: 320 },
  ]);
  f.controller.handleTouchMove([
    { clientX: 80, clientY: 320 },
    { clientX: 280, clientY: 320 },
  ]);
  f.controller.handleTouchEnd([]);
  assert.equal(f.controller.getState().viewport.zoom, 2);

  f.controller.handleTouchStart([{ clientX: 150, clientY: 300 }]);
  f.clock.advance(20);
  f.controller.handleTouchMove([{ clientX: 190, clientY: 310 }]);
  f.controller.handleTouchEnd([]);
  const movedCursor = f.controller.getState().cursor;
  assert.ok(movedCursor.x > 0.5);

  // Double-tap-and-hold drag active, then enter PiP.
  f.events.length = 0;
  f.controller.handleTouchStart([{ clientX: 150, clientY: 300 }]);
  f.clock.advance(40);
  f.controller.handleTouchEnd([]);
  f.clock.advance(60);
  f.controller.handleTouchStart([{ clientX: 150, clientY: 300 }]);
  f.clock.advance(TOUCHPAD_DOUBLE_TAP_HOLD_MS);
  assert.equal(f.controller.getState().dragging, true);

  // PiP reset: releases held drag, resets zoom to 1x, keeps cursor position.
  f.controller.resetAll({ resetCursor: false });
  assert.equal(f.controller.getState().dragging, false);
  assert.deepEqual(f.controller.getState().viewport, { zoom: 1, panX: 0, panY: 0 });
  assert.deepEqual(f.controller.getState().cursor, movedCursor);
  assert.deepEqual(
    f.events.filter((e) => e.type === "button").map((e) => [e.button, e.down]),
    [[0, true], [0, false]],
  );

  // Pending tap timer is cancelled on disconnect so no late click leaks after disconnect.
  f.events.length = 0;
  f.controller.handleTouchStart([{ clientX: 150, clientY: 300 }]);
  f.clock.advance(40);
  f.controller.handleTouchEnd([]);
  assert.equal(f.clock.pendingCount(), 1);
  f.controller.resetAll({ resetCursor: true });
  assert.equal(f.clock.pendingCount(), 0);
  f.clock.advance(500);
  assert.equal(f.events.length, 0);
  assert.deepEqual(f.controller.getState().cursor, { x: 0.5, y: 0.5 });
  assert.deepEqual(f.controller.getState().viewport, { zoom: 1, panX: 0, panY: 0 });
});

test("Android host mode passes 1-finger and remote-pinch through, while local 2-finger zooms without mouse wheel or right-click", () => {
  const clock = makeFakeClock();
  const events = [];
  let remotePinch = false;
  const controller = createTouchGestureController({
    getBounds: () => ({
      stageWidth: 360, stageHeight: 640, centerX: 180, centerY: 320,
      contentWidth: 360, contentHeight: 640,
    }),
    canControl: () => true,
    getInputMode: () => "direct",
    isAndroidHost: () => true,
    isRemotePinch: () => remotePinch,
    onMove: (x, y) => events.push({ type: "move", x, y }),
    onButton: (button, down) => events.push({ type: "button", button, down }),
    onWheel: (x, y, dx, dy) => events.push({ type: "wheel", x, y, dx, dy }),
    onReleaseDirect: () => events.push({ type: "release-direct" }),
    clock,
  });

  // 1-finger passes through to app.js AndroidTouch.
  assert.equal(controller.handleTouchStart([{ clientX: 180, clientY: 320 }]), false);

  // 2-finger when remotePinch is OFF cancels AndroidTouch and locally zooms (never emits wheel/right-click).
  assert.equal(controller.handleTouchStart([{ clientX: 140, clientY: 320 }, { clientX: 220, clientY: 320 }]), true);
  assert.equal(events.some((e) => e.type === "release-direct"), true);
  controller.handleTouchMove([{ clientX: 100, clientY: 320 }, { clientX: 260, clientY: 320 }]);
  controller.handleTouchEnd([]);
  assert.equal(controller.getState().viewport.zoom, 2);
  assert.equal(events.filter((e) => e.type === "button" || e.type === "wheel").length, 0);

  // 2-finger tap on Android host never sends right-click.
  events.length = 0;
  controller.handleTouchStart([{ clientX: 140, clientY: 320 }, { clientX: 220, clientY: 320 }]);
  clock.advance(60);
  controller.handleTouchEnd([]);
  assert.equal(events.filter((e) => e.type === "button" || e.type === "wheel").length, 0);

  // When remotePinch is ON, 2-finger touch passes straight through to AndroidTouch.
  remotePinch = true;
  assert.equal(controller.handleTouchStart([{ clientX: 140, clientY: 320 }, { clientX: 220, clientY: 320 }]), false);
});
