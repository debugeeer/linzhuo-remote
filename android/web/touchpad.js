export const MIN_ZOOM = 1;
export const MAX_ZOOM = 4;
export const ZOOM_ACTIVE_THRESHOLD = 1.05;

export const TOUCHPAD_TAP_MAX_MS = 280;
export const TOUCHPAD_MOVE_SLOP_PX = 6;
export const TOUCHPAD_DOUBLE_TAP_WINDOW_MS = 210;
export const TOUCHPAD_DOUBLE_TAP_HOLD_MS = 180;

export const TWO_FINGER_TAP_MAX_MS = 280;
export const TWO_FINGER_PINCH_DIST_PX = 16;
export const TWO_FINGER_PINCH_RATIO_DELTA = 0.14;
export const TWO_FINGER_SCROLL_MOVE_PX = 12;
export const TWO_FINGER_SCROLL_GAIN = 2.0;

export const QUICK_KEYS = Object.freeze([
  Object.freeze({ id: "esc", label: "Esc", codes: Object.freeze(["Escape"]) }),
  Object.freeze({ id: "tab", label: "Tab", codes: Object.freeze(["Tab"]) }),
  Object.freeze({ id: "copy", label: "Ctrl+C", codes: Object.freeze(["ControlLeft", "KeyC"]) }),
  Object.freeze({ id: "paste", label: "Ctrl+V", codes: Object.freeze(["ControlLeft", "KeyV"]) }),
  Object.freeze({ id: "undo", label: "Ctrl+Z", codes: Object.freeze(["ControlLeft", "KeyZ"]) }),
  Object.freeze({ id: "meta", label: "Win", codes: Object.freeze(["MetaLeft"]) }),
  Object.freeze({ id: "switch-app", label: "Alt+Tab", codes: Object.freeze(["AltLeft", "Tab"]) }),
  Object.freeze({ id: "arrow-left", label: "←", codes: Object.freeze(["ArrowLeft"]) }),
  Object.freeze({ id: "arrow-up", label: "↑", codes: Object.freeze(["ArrowUp"]) }),
  Object.freeze({ id: "arrow-down", label: "↓", codes: Object.freeze(["ArrowDown"]) }),
  Object.freeze({ id: "arrow-right", label: "→", codes: Object.freeze(["ArrowRight"]) }),
  Object.freeze({ id: "delete", label: "Del", codes: Object.freeze(["Delete"]) }),
]);

const DARWIN_QUICK_KEY_OVERRIDES = Object.freeze({
  copy: Object.freeze({ label: "Cmd+C", codes: Object.freeze(["MetaLeft", "KeyC"]) }),
  paste: Object.freeze({ label: "Cmd+V", codes: Object.freeze(["MetaLeft", "KeyV"]) }),
  undo: Object.freeze({ label: "Cmd+Z", codes: Object.freeze(["MetaLeft", "KeyZ"]) }),
  meta: Object.freeze({ label: "Cmd", codes: Object.freeze(["MetaLeft"]) }),
  "switch-app": Object.freeze({ label: "Cmd+Tab", codes: Object.freeze(["MetaLeft", "Tab"]) }),
});

export function clamp(value, min, max) {
  if (!Number.isFinite(value)) return min;
  return Math.min(max, Math.max(min, value));
}

export function getQuickKeys(hostOS = "") {
  const isDarwin = String(hostOS || "").toLowerCase() === "darwin";
  return QUICK_KEYS.map((item) => {
    const override = isDarwin ? DARWIN_QUICK_KEY_OVERRIDES[item.id] : null;
    return {
      id: item.id,
      label: override ? override.label : item.label,
      codes: [...(override ? override.codes : item.codes)],
    };
  });
}

export function computeTouchpadGain(dx, dy, dtMs = 16) {
  const dt = Math.max(4, Number.isFinite(dtMs) ? dtMs : 16);
  const dist = Math.hypot(Number(dx) || 0, Number(dy) || 0);
  const speed = dist / dt;
  const raw = 0.85 + Math.pow(Math.max(0, speed - 0.15), 1.15) * 1.45;
  return clamp(raw, 0.85, 2.6);
}

export function stepTouchpadCursor(cursor, dx, dy, dtMs, viewport = {}) {
  const gain = computeTouchpadGain(dx, dy, dtMs);
  const zoom = clamp(Number.isFinite(viewport.zoom) ? viewport.zoom : MIN_ZOOM, MIN_ZOOM, MAX_ZOOM);
  const width = Number.isFinite(viewport.width) && viewport.width > 0 ? viewport.width : 0;
  const height = Number.isFinite(viewport.height) && viewport.height > 0 ? viewport.height : 0;
  const effW = Math.max(width, 240) * zoom;
  const effH = Math.max(height, 180) * zoom;
  const baseX = Number.isFinite(cursor?.x) ? cursor.x : 0.5;
  const baseY = Number.isFinite(cursor?.y) ? cursor.y : 0.5;
  return {
    x: clamp(baseX + ((Number(dx) || 0) * gain) / effW, 0, 1),
    y: clamp(baseY + ((Number(dy) || 0) * gain) / effH, 0, 1),
    gain,
  };
}

export function clampViewportTransform(state, bounds = {}) {
  const zoom = clamp(Number.isFinite(state?.zoom) ? state.zoom : MIN_ZOOM, MIN_ZOOM, MAX_ZOOM);
  if (zoom <= 1.001) {
    return { zoom: 1, panX: 0, panY: 0 };
  }
  const stageW = Math.max(1, Number.isFinite(bounds.stageWidth) ? bounds.stageWidth : 1);
  const stageH = Math.max(1, Number.isFinite(bounds.stageHeight) ? bounds.stageHeight : 1);
  const contentW = Number.isFinite(bounds.contentWidth) && bounds.contentWidth > 0 ? bounds.contentWidth : stageW;
  const contentH = Number.isFinite(bounds.contentHeight) && bounds.contentHeight > 0 ? bounds.contentHeight : stageH;
  const maxX = Math.max(0, (contentW * zoom - stageW) / 2);
  const maxY = Math.max(0, (contentH * zoom - stageH) / 2);
  return {
    zoom,
    panX: clamp(Number.isFinite(state?.panX) ? state.panX : 0, -maxX, maxX),
    panY: clamp(Number.isFinite(state?.panY) ? state.panY : 0, -maxY, maxY),
  };
}

export function applyPinchZoom(state, gesture, bounds = {}) {
  const oldZoom = clamp(Number.isFinite(state?.zoom) ? state.zoom : MIN_ZOOM, MIN_ZOOM, MAX_ZOOM);
  const oldPanX = Number.isFinite(state?.panX) ? state.panX : 0;
  const oldPanY = Number.isFinite(state?.panY) ? state.panY : 0;
  const ratio = Number.isFinite(gesture?.scaleRatio) && gesture.scaleRatio > 0 ? gesture.scaleRatio : 1;
  const nextZoom = clamp(oldZoom * ratio, MIN_ZOOM, MAX_ZOOM);
  const cx = Number.isFinite(bounds.centerX) ? bounds.centerX : (Number(bounds.stageWidth) || 0) / 2;
  const cy = Number.isFinite(bounds.centerY) ? bounds.centerY : (Number(bounds.stageHeight) || 0) / 2;
  const prevRx = (Number.isFinite(gesture?.prevMidX) ? gesture.prevMidX : cx) - cx;
  const prevRy = (Number.isFinite(gesture?.prevMidY) ? gesture.prevMidY : cy) - cy;
  const curRx = (Number.isFinite(gesture?.midX) ? gesture.midX : cx) - cx;
  const curRy = (Number.isFinite(gesture?.midY) ? gesture.midY : cy) - cy;
  const ux = (prevRx - oldPanX) / oldZoom;
  const uy = (prevRy - oldPanY) / oldZoom;
  return clampViewportTransform(
    {
      zoom: nextZoom,
      panX: curRx - ux * nextZoom,
      panY: curRy - uy * nextZoom,
    },
    bounds,
  );
}

export function panViewport(state, dx, dy, bounds = {}) {
  return clampViewportTransform(
    {
      zoom: state?.zoom ?? 1,
      panX: (Number.isFinite(state?.panX) ? state.panX : 0) + (Number(dx) || 0),
      panY: (Number.isFinite(state?.panY) ? state.panY : 0) + (Number(dy) || 0),
    },
    bounds,
  );
}

export function followCursorInViewport(state, cursor, bounds = {}, margin = 28) {
  const clamped = clampViewportTransform(state, bounds);
  if (clamped.zoom <= ZOOM_ACTIVE_THRESHOLD) {
    return clamped;
  }
  const stageW = Math.max(1, Number.isFinite(bounds.stageWidth) ? bounds.stageWidth : 1);
  const stageH = Math.max(1, Number.isFinite(bounds.stageHeight) ? bounds.stageHeight : 1);
  const contentW = Number.isFinite(bounds.contentWidth) && bounds.contentWidth > 0 ? bounds.contentWidth : stageW;
  const contentH = Number.isFinite(bounds.contentHeight) && bounds.contentHeight > 0 ? bounds.contentHeight : stageH;
  const curX = clamp(Number.isFinite(cursor?.x) ? cursor.x : 0.5, 0, 1);
  const curY = clamp(Number.isFinite(cursor?.y) ? cursor.y : 0.5, 0, 1);
  const ux = (curX - 0.5) * contentW;
  const uy = (curY - 0.5) * contentH;
  const vx = ux * clamped.zoom + clamped.panX;
  const vy = uy * clamped.zoom + clamped.panY;
  const limX = Math.max(0, stageW / 2 - margin);
  const limY = Math.max(0, stageH / 2 - margin);
  let nextPanX = clamped.panX;
  let nextPanY = clamped.panY;
  if (vx > limX) nextPanX -= vx - limX;
  else if (vx < -limX) nextPanX -= vx + limX;
  if (vy > limY) nextPanY -= vy - limY;
  else if (vy < -limY) nextPanY -= vy + limY;
  return clampViewportTransform({ zoom: clamped.zoom, panX: nextPanX, panY: nextPanY }, bounds);
}

export function cursorToScreenPoint(cursor, state, bounds = {}) {
  const stageW = Math.max(1, Number.isFinite(bounds.stageWidth) ? bounds.stageWidth : 1);
  const stageH = Math.max(1, Number.isFinite(bounds.stageHeight) ? bounds.stageHeight : 1);
  const contentW = Number.isFinite(bounds.contentWidth) && bounds.contentWidth > 0 ? bounds.contentWidth : stageW;
  const contentH = Number.isFinite(bounds.contentHeight) && bounds.contentHeight > 0 ? bounds.contentHeight : stageH;
  const zoom = clamp(Number.isFinite(state?.zoom) ? state.zoom : MIN_ZOOM, MIN_ZOOM, MAX_ZOOM);
  const panX = Number.isFinite(state?.panX) ? state.panX : 0;
  const panY = Number.isFinite(state?.panY) ? state.panY : 0;
  const curX = clamp(Number.isFinite(cursor?.x) ? cursor.x : 0.5, 0, 1);
  const curY = clamp(Number.isFinite(cursor?.y) ? cursor.y : 0.5, 0, 1);
  return {
    x: stageW / 2 + panX + (curX - 0.5) * contentW * zoom,
    y: stageH / 2 + panY + (curY - 0.5) * contentH * zoom,
  };
}

export function classifyTwoFingerGesture({
  twoMode = "undecided",
  distDelta = 0,
  totalRatio = 1,
  midMove = 0,
  canControl = true,
  inputMode = "touchpad",
  zoom = 1,
  androidHost = false,
} = {}) {
  if (twoMode === "pinch" || twoMode === "scroll") {
    return twoMode;
  }
  if (distDelta > TWO_FINGER_PINCH_DIST_PX || Math.abs(totalRatio - 1) > TWO_FINGER_PINCH_RATIO_DELTA) {
    return "pinch";
  }
  if (midMove > TWO_FINGER_SCROLL_MOVE_PX) {
    if (!canControl || androidHost) {
      return "pinch";
    }
    if (inputMode === "direct" && zoom > ZOOM_ACTIVE_THRESHOLD) {
      return "pinch";
    }
    return "scroll";
  }
  return "undecided";
}

export function resolveAndroidBackAction({
  dialogOpen = false,
  drawerOpen = false,
  quickKeysOpen = false,
  qualityPopoverOpen = false,
  collapsed = false,
  zoom = 1,
} = {}) {
  if (dialogOpen) return "close-dialog";
  if (drawerOpen) return "close-drawer";
  if (quickKeysOpen) return "close-quick-keys";
  if (qualityPopoverOpen) return "close-quality";
  if (collapsed) return "expand-toolbar";
  if (Number.isFinite(zoom) && zoom > ZOOM_ACTIVE_THRESHOLD) return "reset-zoom";
  return "disconnect";
}

export function formatZoomChipLabel(zoom) {
  const value = clamp(Number.isFinite(zoom) ? zoom : MIN_ZOOM, MIN_ZOOM, MAX_ZOOM);
  return `${value.toFixed(1)}× · 1×`;
}

export function createTouchGestureController({
  getBounds,
  canControl = () => true,
  getInputMode = () => "touchpad",
  isAndroidHost = () => false,
  isRemotePinch = () => false,
  onMove = () => {},
  onButton = () => {},
  onWheel = () => {},
  onReleaseDirect = () => {},
  onViewportChange = () => {},
  onCursorChange = () => {},
  onClickFeedback = () => {},
  clock = globalThis,
} = {}) {
  let viewport = { zoom: 1, panX: 0, panY: 0 };
  let cursor = { x: 0.5, y: 0.5 };
  let gesture = null;
  let pendingTapTimer = 0;
  let dragging = false;

  const now = () => (typeof clock.now === "function" ? clock.now() : Date.now());

  function readBounds() {
    return typeof getBounds === "function" ? (getBounds() || {}) : {};
  }

  function emitViewport() {
    onViewportChange({ ...viewport });
  }

  function emitCursor() {
    onCursorChange({ ...cursor, dragging });
  }

  function clearPendingTap() {
    if (pendingTapTimer) {
      clock.clearTimeout(pendingTapTimer);
      pendingTapTimer = 0;
    }
  }

  function clearGestureTimers() {
    if (gesture?.holdTimer) {
      clock.clearTimeout(gesture.holdTimer);
      gesture.holdTimer = 0;
    }
  }

  function emitClick(button) {
    onButton(button, true, cursor.x, cursor.y);
    onButton(button, false, cursor.x, cursor.y);
    onClickFeedback(button);
  }

  function beginDrag(state) {
    if (state.dragging || !canControl()) return;
    state.dragging = true;
    state.moved = true;
    dragging = true;
    onButton(0, true, cursor.x, cursor.y);
    emitCursor();
  }

  function endActiveDrag() {
    if (gesture?.dragging) {
      gesture.dragging = false;
      dragging = false;
      onButton(0, false, cursor.x, cursor.y);
      emitCursor();
    } else if (dragging) {
      dragging = false;
      onButton(0, false, cursor.x, cursor.y);
      emitCursor();
    }
  }

  function cancelGestures() {
    clearPendingTap();
    clearGestureTimers();
    endActiveDrag();
    gesture = null;
  }

  function resetZoom() {
    const changed = viewport.zoom !== 1 || viewport.panX !== 0 || viewport.panY !== 0;
    viewport = { zoom: 1, panX: 0, panY: 0 };
    if (changed) {
      emitViewport();
      emitCursor();
    }
    return changed;
  }

  function syncBounds() {
    viewport = clampViewportTransform(viewport, readBounds());
    emitViewport();
    emitCursor();
  }

  function resetAll({ resetCursor = true } = {}) {
    cancelGestures();
    viewport = { zoom: 1, panX: 0, panY: 0 };
    if (resetCursor) {
      cursor = { x: 0.5, y: 0.5 };
    }
    emitViewport();
    emitCursor();
  }

  function startTwoFinger(touches) {
    const androidHost = Boolean(isAndroidHost());
    const hadDirect = (getInputMode() === "direct" || androidHost) && canControl();
    cancelGestures();
    if (hadDirect) {
      onReleaseDirect();
    }
    const t0 = touches[0];
    const t1 = touches[1];
    const midX = (t0.clientX + t1.clientX) / 2;
    const midY = (t0.clientY + t1.clientY) / 2;
    const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
    const startAsPinch = androidHost || ((getInputMode() === "direct" || !canControl()) && viewport.zoom > ZOOM_ACTIVE_THRESHOLD);
    gesture = {
      mode: "two",
      twoMode: startAsPinch ? "pinch" : "undecided",
      startTime: now(),
      midX0: midX,
      midY0: midY,
      prevMidX: midX,
      prevMidY: midY,
      dist0: dist,
      prevDist: dist,
      maxMidMove: 0,
      maxDistDelta: 0,
      scrollAccX: 0,
      scrollAccY: 0,
    };
  }

  function handleTouchStart(touches) {
    if (!Array.isArray(touches) || touches.length === 0) {
      return false;
    }
    if (touches.length === 2) {
      if (isAndroidHost() && isRemotePinch() && canControl()) {
        return false;
      }
      startTwoFinger(touches);
      return true;
    }
    if (touches.length > 2) {
      return Boolean(gesture);
    }

    const t = touches[0];
    const control = canControl();
    const inputMode = getInputMode();

    if (!control) {
      if (viewport.zoom > ZOOM_ACTIVE_THRESHOLD) {
        gesture = { mode: "view-pan", prevX: t.clientX, prevY: t.clientY };
        return true;
      }
      gesture = null;
      return false;
    }

    if (isAndroidHost() || inputMode !== "touchpad") {
      // Direct Touch and Android-host 1-finger gestures belong to app.js pointer handlers.
      gesture = null;
      return false;
    }

    const fromPendingTap = Boolean(pendingTapTimer);
    clearPendingTap();
    const state = {
      mode: "tp-single",
      startX: t.clientX,
      startY: t.clientY,
      prevX: t.clientX,
      prevY: t.clientY,
      startTime: now(),
      prevTime: now(),
      moved: false,
      dragging: false,
      fromPendingTap,
      holdTimer: 0,
    };
    if (fromPendingTap) {
      state.holdTimer = clock.setTimeout(() => {
        if (gesture === state && !state.dragging) {
          beginDrag(state);
        }
      }, TOUCHPAD_DOUBLE_TAP_HOLD_MS);
    }
    gesture = state;
    return true;
  }

  function handleTouchMove(touches) {
    if (!gesture) {
      return false;
    }
    if (gesture.mode === "two-ending") {
      if (touches.length === 1 && Number.isFinite(gesture.endX) && Number.isFinite(gesture.endY)) {
        const drift = Math.hypot(touches[0].clientX - gesture.endX, touches[0].clientY - gesture.endY);
        if (drift > 8) {
          gesture.fireRightClick = false;
        }
      } else {
        gesture.fireRightClick = false;
      }
      return true;
    }

    if (gesture.mode === "two" && touches.length === 2) {
      const t0 = touches[0];
      const t1 = touches[1];
      const midX = (t0.clientX + t1.clientX) / 2;
      const midY = (t0.clientY + t1.clientY) / 2;
      const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
      const midMove = Math.hypot(midX - gesture.midX0, midY - gesture.midY0);
      const distDelta = Math.abs(dist - gesture.dist0);
      const totalRatio = gesture.dist0 > 10 ? dist / gesture.dist0 : 1;
      gesture.maxMidMove = Math.max(gesture.maxMidMove, midMove);
      gesture.maxDistDelta = Math.max(gesture.maxDistDelta, distDelta);

      gesture.twoMode = classifyTwoFingerGesture({
        twoMode: gesture.twoMode,
        distDelta,
        totalRatio,
        midMove,
        canControl: canControl(),
        inputMode: getInputMode(),
        zoom: viewport.zoom,
        androidHost: Boolean(isAndroidHost()),
      });

      if (gesture.twoMode === "pinch") {
        const stepRatio = gesture.prevDist > 10 ? dist / gesture.prevDist : 1;
        viewport = applyPinchZoom(
          viewport,
          {
            prevMidX: gesture.prevMidX,
            prevMidY: gesture.prevMidY,
            midX,
            midY,
            scaleRatio: stepRatio,
          },
          readBounds(),
        );
        emitViewport();
        emitCursor();
      } else if (gesture.twoMode === "scroll" && canControl()) {
        gesture.scrollAccX += -(midX - gesture.prevMidX) * TWO_FINGER_SCROLL_GAIN;
        gesture.scrollAccY += -(midY - gesture.prevMidY) * TWO_FINGER_SCROLL_GAIN;
        const sendX = Math.abs(gesture.scrollAccX) >= 1 ? gesture.scrollAccX : 0;
        const sendY = Math.abs(gesture.scrollAccY) >= 1 ? gesture.scrollAccY : 0;
        if (sendX || sendY) {
          gesture.scrollAccX -= sendX;
          gesture.scrollAccY -= sendY;
          onWheel(cursor.x, cursor.y, sendX, sendY);
        }
      }

      gesture.prevMidX = midX;
      gesture.prevMidY = midY;
      gesture.prevDist = dist;
      return true;
    }

    if (gesture.mode === "view-pan" && touches.length === 1) {
      const t = touches[0];
      const dx = t.clientX - gesture.prevX;
      const dy = t.clientY - gesture.prevY;
      gesture.prevX = t.clientX;
      gesture.prevY = t.clientY;
      viewport = panViewport(viewport, dx, dy, readBounds());
      emitViewport();
      return true;
    }

    if (gesture.mode === "tp-single" && touches.length === 1 && canControl()) {
      const t = touches[0];
      const totalDist = Math.hypot(t.clientX - gesture.startX, t.clientY - gesture.startY);
      if (!gesture.moved && totalDist > TOUCHPAD_MOVE_SLOP_PX) {
        gesture.moved = true;
        clearGestureTimers();
        if (gesture.fromPendingTap && !gesture.dragging) {
          beginDrag(gesture);
        }
      }
      if (gesture.moved || gesture.dragging) {
        const current = now();
        const dt = Math.max(4, current - gesture.prevTime);
        const dx = t.clientX - gesture.prevX;
        const dy = t.clientY - gesture.prevY;
        const bounds = readBounds();
        const next = stepTouchpadCursor(cursor, dx, dy, dt, {
          width: bounds.contentWidth || bounds.stageWidth,
          height: bounds.contentHeight || bounds.stageHeight,
          zoom: viewport.zoom,
        });
        cursor = { x: next.x, y: next.y };
        if (viewport.zoom > ZOOM_ACTIVE_THRESHOLD) {
          viewport = followCursorInViewport(viewport, cursor, bounds);
          emitViewport();
        }
        emitCursor();
        onMove(cursor.x, cursor.y, gesture.dragging);
        gesture.prevTime = current;
      }
      gesture.prevX = t.clientX;
      gesture.prevY = t.clientY;
      return true;
    }

    return true;
  }

  function handleTouchEnd(touches, canceled = false) {
    if (!gesture) {
      return false;
    }
    const st = gesture;
    const remaining = Array.isArray(touches) ? touches.length : 0;

    if (st.mode === "two-ending") {
      if (remaining === 0) {
        if (!canceled && st.fireRightClick && canControl()) {
          emitClick(2);
        }
        gesture = null;
      }
      return true;
    }

    if (st.mode === "two") {
      const isShortTwoTap = !canceled
        && st.twoMode === "undecided"
        && !isAndroidHost()
        && getInputMode() === "touchpad"
        && canControl()
        && now() - st.startTime < TWO_FINGER_TAP_MAX_MS
        && st.maxMidMove < TWO_FINGER_SCROLL_MOVE_PX
        && st.maxDistDelta < TWO_FINGER_PINCH_DIST_PX;
      if (remaining === 0) {
        if (isShortTwoTap) {
          emitClick(2);
        }
        gesture = null;
      } else {
        gesture = {
          mode: "two-ending",
          fireRightClick: isShortTwoTap,
          endX: touches[0]?.clientX,
          endY: touches[0]?.clientY,
        };
      }
      return true;
    }

    clearGestureTimers();

    if (st.mode === "tp-single" && remaining === 0) {
      if (st.dragging) {
        endActiveDrag();
      } else if (!canceled && !st.moved && canControl() && now() - st.startTime < TOUCHPAD_TAP_MAX_MS) {
        if (st.fromPendingTap) {
          emitClick(0);
          emitClick(0);
        } else {
          pendingTapTimer = clock.setTimeout(() => {
            pendingTapTimer = 0;
            if (canControl()) {
              emitClick(0);
            }
          }, TOUCHPAD_DOUBLE_TAP_WINDOW_MS);
        }
      }
      gesture = null;
      return true;
    }

    if (remaining === 0) {
      gesture = null;
    }
    return true;
  }

  return {
    handleTouchStart,
    handleTouchMove,
    handleTouchEnd,
    cancelGestures,
    resetZoom,
    resetAll,
    syncBounds,
    getState() {
      return {
        viewport: { ...viewport },
        cursor: { ...cursor },
        dragging,
        zoomed: viewport.zoom > ZOOM_ACTIVE_THRESHOLD,
      };
    },
  };
}

function isViewerUIElement(target) {
  return target instanceof Element && Boolean(target.closest("[data-viewer-ui]"));
}

function snapshotTouches(touchList) {
  const out = [];
  for (let i = 0; i < touchList.length; i++) {
    out.push({ clientX: touchList[i].clientX, clientY: touchList[i].clientY });
  }
  return out;
}

export function attachAndroidTouchpad({
  remote,
  screen,
  screenStage,
  canControl,
  getInputMode,
  isAndroidHost = () => false,
  isRemotePinch = () => false,
  sendPointer,
  releaseDirectInput,
  onZoomChange = () => {},
} = {}) {
  const cursorEl = document.createElement("div");
  cursorEl.className = "phone-vcursor";
  cursorEl.setAttribute("aria-hidden", "true");
  cursorEl.hidden = true;
  cursorEl.innerHTML = `<svg viewBox="0 0 24 24" width="24" height="24" fill="none"><path d="M4 2.5L4 19.5L8.6 15.2L12.1 21.8L14.9 20.4L11.4 13.8L17.6 13.8Z" fill="#ffffff" stroke="#0b0d12" stroke-width="1.8" stroke-linejoin="round"/></svg>`;
  screen.append(cursorEl);

  const zoomChip = document.createElement("button");
  zoomChip.type = "button";
  zoomChip.id = "android-zoom-reset";
  zoomChip.className = "phone-zoom-chip";
  zoomChip.dataset.viewerUi = "";
  zoomChip.setAttribute("aria-label", "重置缩放为 1×");
  zoomChip.hidden = true;
  screen.append(zoomChip);

  let pressTimer = 0;
  let pipActive = document.body.dataset.pip === "true";

  function activePicture() {
    return screenStage.querySelector(".picture:not([hidden])") || screenStage.querySelector(".picture");
  }

  function readBounds() {
    const scrRect = screen.getBoundingClientRect();
    const stageWidth = scrRect.width || screen.clientWidth || 1;
    const stageHeight = scrRect.height || screen.clientHeight || 1;
    const pic = activePicture();
    const rawW = pic ? (pic.offsetWidth || parseFloat(pic.style.width) || 0) : 0;
    const rawH = pic ? (pic.offsetHeight || parseFloat(pic.style.height) || 0) : 0;
    return {
      stageWidth,
      stageHeight,
      centerX: scrRect.left + stageWidth / 2,
      centerY: scrRect.top + stageHeight / 2,
      contentWidth: rawW > 0 ? rawW : stageWidth,
      contentHeight: rawH > 0 ? rawH : stageHeight,
    };
  }

  function applyViewport(vp) {
    if (vp.zoom <= 1.001 && vp.panX === 0 && vp.panY === 0) {
      screenStage.style.transform = "";
    } else {
      screenStage.style.transform = `translate3d(${vp.panX.toFixed(2)}px, ${vp.panY.toFixed(2)}px, 0) scale(${vp.zoom.toFixed(4)})`;
    }
    const zoomed = !remote.hidden && !pipActive && vp.zoom > ZOOM_ACTIVE_THRESHOLD;
    zoomChip.hidden = !zoomed;
    if (zoomed) {
      zoomChip.textContent = formatZoomChipLabel(vp.zoom);
    }
    onZoomChange(vp.zoom);
  }

  function applyCursor(cur) {
    const visible = !remote.hidden && !pipActive && !isAndroidHost() && getInputMode() === "touchpad" && canControl();
    cursorEl.hidden = !visible;
    cursorEl.classList.toggle("is-dragging", Boolean(visible && cur.dragging));
    if (!visible) return;
    const bounds = readBounds();
    const vp = engine.getState().viewport;
    const pt = cursorToScreenPoint(cur, vp, bounds);
    cursorEl.style.transform = `translate3d(${pt.x.toFixed(2)}px, ${pt.y.toFixed(2)}px, 0)`;
  }

  const engine = createTouchGestureController({
    getBounds: readBounds,
    canControl: () => !remote.hidden && !pipActive && canControl(),
    getInputMode,
    isAndroidHost,
    isRemotePinch,
    onMove: (x, y, reliable) => {
      sendPointer({ type: "move", x, y, reliable });
    },
    onButton: (button, down, x, y) => {
      sendPointer({ type: "button", button, down, x, y });
    },
    onWheel: (x, y, deltaX, deltaY) => {
      sendPointer({ type: "wheel", x, y, deltaX, deltaY });
    },
    onReleaseDirect: () => {
      releaseDirectInput?.();
    },
    onViewportChange: applyViewport,
    onCursorChange: applyCursor,
    onClickFeedback: () => {
      if (cursorEl.hidden) return;
      cursorEl.classList.add("is-pressed");
      clearTimeout(pressTimer);
      pressTimer = setTimeout(() => cursorEl.classList.remove("is-pressed"), 140);
    },
  });

  zoomChip.addEventListener("pointerdown", (ev) => {
    ev.stopPropagation();
    ev.preventDefault();
  });
  zoomChip.addEventListener("click", (ev) => {
    ev.stopPropagation();
    engine.resetZoom();
  });

  screen.addEventListener("touchstart", (ev) => {
    if (remote.hidden || pipActive || isViewerUIElement(ev.target)) return;
    if (engine.handleTouchStart(snapshotTouches(ev.touches))) {
      ev.preventDefault();
    }
  }, { passive: false });

  screen.addEventListener("touchmove", (ev) => {
    if (remote.hidden || pipActive) return;
    if (engine.handleTouchMove(snapshotTouches(ev.touches))) {
      ev.preventDefault();
    }
  }, { passive: false });

  screen.addEventListener("touchend", (ev) => {
    if (engine.handleTouchEnd(snapshotTouches(ev.touches), false)) {
      ev.preventDefault();
    }
  }, { passive: false });

  screen.addEventListener("touchcancel", (ev) => {
    if (engine.handleTouchEnd(snapshotTouches(ev.touches), true)) {
      ev.preventDefault();
    }
  }, { passive: false });

  const resizeObserver = typeof ResizeObserver === "function"
    ? new ResizeObserver(() => engine.syncBounds())
    : null;
  resizeObserver?.observe(screen);
  resizeObserver?.observe(screenStage);

  const stageObserver = typeof MutationObserver === "function"
    ? new MutationObserver(() => engine.syncBounds())
    : null;
  stageObserver?.observe(screenStage, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: ["style", "hidden", "data-waiting"],
  });
  stageObserver?.observe(screen, {
    attributes: true,
    attributeFilter: ["data-captured"],
  });

  window.addEventListener("blur", () => engine.cancelGestures());
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) engine.cancelGestures();
  });

  return {
    refresh() {
      const state = engine.getState();
      applyViewport(state.viewport);
      applyCursor({ ...state.cursor, dragging: state.dragging });
    },
    setPipActive(active) {
      pipActive = Boolean(active);
      if (pipActive) {
        engine.resetAll({ resetCursor: false });
      } else {
        engine.syncBounds();
      }
    },
    resetZoom() {
      return engine.resetZoom();
    },
    resetSession() {
      engine.resetAll({ resetCursor: true });
    },
    cancelGestures() {
      engine.cancelGestures();
    },
    getZoom() {
      return engine.getState().viewport.zoom;
    },
    cursorElement: cursorEl,
    zoomChipElement: zoomChip,
  };
}
