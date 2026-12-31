// Display scaling modes (fit / 1:1 native pixel with smooth edge panning / fill)
// and opt-in auto-match host resolution on connect.

export const DISPLAY_SCALE_KEY = "linzhuo.display.scaleMode.v1";
export const AUTO_MATCH_RES_KEY = "linzhuo.display.autoMatchRes.v1";

export const DISPLAY_SCALE_MODES = Object.freeze(["fit", "native", "fill"]);

export const SCALE_MODE_PILL = Object.freeze({
  fit: "适应",
  native: "1:1",
  fill: "撑满",
});

export const SCALE_MODE_LABEL = Object.freeze({
  fit: "适应窗口",
  native: "1:1 原始像素",
  fill: "撑满画面",
});

const MIN_AUTO_MATCH_WIDTH = 1024;
const MIN_AUTO_MATCH_HEIGHT = 600;
const MAX_AUTO_MATCH_WIDTH = 4096;
const MAX_AUTO_MATCH_HEIGHT = 2160;
const CLOSE_MATCH_PX = 40;
const STRICT_ASPECT_DELTA = 0.03;
const FALLBACK_ASPECT_DELTA = 0.15;
const OVERFLOW_EPSILON_PX = 0.5;
const DEFAULT_EDGE_RATIO = 0.14;
const DEFAULT_FRAME_DT_MS = 1000 / 60;
const DEFAULT_EDGE_MAX_SPEED = 1080; // CSS px per second at outer border

function clamp(value, min, max) {
  if (!Number.isFinite(value)) return min;
  if (value < min) return min;
  if (value > max) return max;
  return value;
}

function normalizeZero(n) {
  return Object.is(n, -0) || Math.abs(n) < 1e-9 ? 0 : n;
}

export function normalizeScaleMode(value) {
  const raw = typeof value === "string" ? value.trim().toLowerCase() : "";
  if (raw === "native" || raw === "fill") {
    return raw;
  }
  return "fit";
}

export function loadScaleMode(storage = globalThis.localStorage) {
  if (!storage) return "fit";
  try {
    return normalizeScaleMode(storage.getItem(DISPLAY_SCALE_KEY));
  } catch {
    return "fit";
  }
}

export function saveScaleMode(mode, storage = globalThis.localStorage) {
  const next = normalizeScaleMode(mode);
  if (!storage) return next;
  try {
    storage.setItem(DISPLAY_SCALE_KEY, next);
  } catch {
    // Ignore storage write errors.
  }
  return next;
}

export function loadAutoMatchRes(storage = globalThis.localStorage) {
  if (!storage) return false;
  try {
    const val = storage.getItem(AUTO_MATCH_RES_KEY);
    return val === "1" || val === "true";
  } catch {
    return false;
  }
}

export function saveAutoMatchRes(enabled, storage = globalThis.localStorage) {
  const next = Boolean(enabled);
  if (!storage) return next;
  try {
    storage.setItem(AUTO_MATCH_RES_KEY, next ? "1" : "0");
  } catch {
    // Ignore storage write errors.
  }
  return next;
}

/**
 * Pure geometry solver for the remote video frame inside #screen-stage.
 *
 * Sign convention for panX / panY (applied via translate3d(panX, panY, 0) on a centered .picture):
 *   panX = +maxPanX reveals the far LEFT edge of the remote desktop;
 *   panX = -maxPanX reveals the far RIGHT edge;
 *   panY = +maxPanY reveals the TOP edge;
 *   panY = -maxPanY reveals the BOTTOM edge.
 */
export function computePictureLayout({
  stageWidth,
  stageHeight,
  videoWidth,
  videoHeight,
  mode = "fit",
  panX = 0,
  panY = 0,
  dpr = 1,
} = {}) {
  const normalizedMode = normalizeScaleMode(mode);
  const sw = Number(stageWidth);
  const sh = Number(stageHeight);
  const vw = Number(videoWidth);
  const vh = Number(videoHeight);

  if (
    !Number.isFinite(sw) || !Number.isFinite(sh) || sw <= 0 || sh <= 0 ||
    !Number.isFinite(vw) || !Number.isFinite(vh) || vw <= 0 || vh <= 0
  ) {
    return {
      valid: false,
      mode: normalizedMode,
      width: 0,
      height: 0,
      scale: 1,
      panX: 0,
      panY: 0,
      maxPanX: 0,
      maxPanY: 0,
      offsetX: 0,
      offsetY: 0,
      overflowX: false,
      overflowY: false,
      canPan: false,
    };
  }

  const rawDpr = Number(dpr);
  const effectiveDpr = Number.isFinite(rawDpr) && rawDpr >= 1 ? rawDpr : 1;

  let scale;
  if (normalizedMode === "native") {
    // Exact 1 physical screen pixel = 1 remote video pixel on HiDPI/Retina,
    // and exact 1:1 CSS pixels on 1x displays.
    scale = 1 / effectiveDpr;
  } else if (normalizedMode === "fill") {
    scale = Math.max(sw / vw, sh / vh);
  } else {
    // "fit" (default): exact existing letterbox/pillarbox fit.
    scale = Math.min(sw / vw, sh / vh);
  }

  const width = vw * scale;
  const height = vh * scale;

  const maxPanX = normalizedMode === "fit" || width - sw <= OVERFLOW_EPSILON_PX
    ? 0
    : (width - sw) / 2;
  const maxPanY = normalizedMode === "fit" || height - sh <= OVERFLOW_EPSILON_PX
    ? 0
    : (height - sh) / 2;

  const clampedPanX = maxPanX > 0 ? normalizeZero(clamp(Number(panX) || 0, -maxPanX, maxPanX)) : 0;
  const clampedPanY = maxPanY > 0 ? normalizeZero(clamp(Number(panY) || 0, -maxPanY, maxPanY)) : 0;

  const overflowX = maxPanX > 0;
  const overflowY = maxPanY > 0;

  return {
    valid: true,
    mode: normalizedMode,
    width,
    height,
    scale,
    panX: clampedPanX,
    panY: clampedPanY,
    maxPanX,
    maxPanY,
    offsetX: (sw - width) / 2 + clampedPanX,
    offsetY: (sh - height) / 2 + clampedPanY,
    overflowX,
    overflowY,
    canPan: overflowX || overflowY,
  };
}

function edgeAxisVelocity(coord, size, maxPan, edgeRatio) {
  if (maxPan <= 0 || !Number.isFinite(coord) || !Number.isFinite(size) || size <= 0) {
    return { active: false, factor: 0 };
  }
  const ratio = coord / size;
  if (ratio < edgeRatio) {
    const t = clamp((edgeRatio - ratio) / edgeRatio, 0, 1);
    const strength = 0.2 * t + 0.8 * t * t;
    // Near left/top edge -> increase pan toward +maxPan to reveal left/top area.
    return { active: t > 0, factor: strength };
  }
  if (ratio > 1 - edgeRatio) {
    const t = clamp((ratio - (1 - edgeRatio)) / edgeRatio, 0, 1);
    const strength = 0.2 * t + 0.8 * t * t;
    // Near right/bottom edge -> decrease pan toward -maxPan to reveal right/bottom area.
    return { active: t > 0, factor: -strength };
  }
  return { active: false, factor: 0 };
}

/**
 * Computes one smooth frame step of edge-panning when the cursor enters the outer
 * `edgeRatio` border of the viewport while the remote picture overflows the stage.
 */
export function computeEdgePan({
  pointerX,
  pointerY,
  stageWidth,
  stageHeight,
  currentPanX = 0,
  currentPanY = 0,
  maxPanX = 0,
  maxPanY = 0,
  edgeRatio = DEFAULT_EDGE_RATIO,
  dtMs = DEFAULT_FRAME_DT_MS,
  maxSpeed = DEFAULT_EDGE_MAX_SPEED,
} = {}) {
  const safeMaxX = Number.isFinite(Number(maxPanX)) && Number(maxPanX) > 0 ? Number(maxPanX) : 0;
  const safeMaxY = Number.isFinite(Number(maxPanY)) && Number(maxPanY) > 0 ? Number(maxPanY) : 0;
  const curX = safeMaxX > 0 ? normalizeZero(clamp(Number(currentPanX) || 0, -safeMaxX, safeMaxX)) : 0;
  const curY = safeMaxY > 0 ? normalizeZero(clamp(Number(currentPanY) || 0, -safeMaxY, safeMaxY)) : 0;

  const sw = Number(stageWidth);
  const sh = Number(stageHeight);
  const px = Number(pointerX);
  const py = Number(pointerY);
  if (
    (safeMaxX <= 0 && safeMaxY <= 0) ||
    !Number.isFinite(sw) || !Number.isFinite(sh) || sw <= 0 || sh <= 0 ||
    !Number.isFinite(px) || !Number.isFinite(py)
  ) {
    return { panX: curX, panY: curY, deltaX: 0, deltaY: 0, inEdgeZone: false, changed: false };
  }

  const clampedEdge = clamp(Number(edgeRatio) || DEFAULT_EDGE_RATIO, 0.02, 0.45);
  const safeDt = clamp(Number.isFinite(Number(dtMs)) ? Number(dtMs) : DEFAULT_FRAME_DT_MS, 1, 100);
  const safeSpeed = Number.isFinite(Number(maxSpeed)) && Number(maxSpeed) > 0 ? Number(maxSpeed) : DEFAULT_EDGE_MAX_SPEED;
  const stepPx = (safeSpeed * safeDt) / 1000;

  const vx = edgeAxisVelocity(px, sw, safeMaxX, clampedEdge);
  const vy = edgeAxisVelocity(py, sh, safeMaxY, clampedEdge);

  const nextX = safeMaxX > 0 ? normalizeZero(clamp(curX + vx.factor * stepPx, -safeMaxX, safeMaxX)) : 0;
  const nextY = safeMaxY > 0 ? normalizeZero(clamp(curY + vy.factor * stepPx, -safeMaxY, safeMaxY)) : 0;

  const deltaX = normalizeZero(nextX - curX);
  const deltaY = normalizeZero(nextY - curY);
  const inEdgeZone = vx.active || vy.active;
  const changed = Math.abs(deltaX) > 1e-6 || Math.abs(deltaY) > 1e-6;

  return { panX: nextX, panY: nextY, deltaX, deltaY, inEdgeZone, changed };
}

function normalizeAutoMatchCandidate(raw) {
  if (!raw || typeof raw !== "object") return null;
  const width = Math.trunc(Number(raw.width ?? raw.Width) || 0);
  const height = Math.trunc(Number(raw.height ?? raw.Height) || 0);
  if (
    width < MIN_AUTO_MATCH_WIDTH || height < MIN_AUTO_MATCH_HEIGHT ||
    width > MAX_AUTO_MATCH_WIDTH || height > MAX_AUTO_MATCH_HEIGHT ||
    width % 2 !== 0 || height % 2 !== 0
  ) {
    return null;
  }
  const rawHz = Number(raw.refresh ?? raw.Refresh ?? raw.hz ?? raw.Hz);
  const hz = Number.isFinite(rawHz) && rawHz >= 24 && rawHz <= 360 ? Math.trunc(rawHz) : 60;
  return { width, height, hz, refresh: hz };
}

function isWithinPxTolerance(a, b, tol = CLOSE_MATCH_PX) {
  if (!a || !b) return false;
  return Math.abs(a.width - b.width) <= tol && Math.abs(a.height - b.height) <= tol;
}

/**
 * Picks the best host resolution mode to match the controller's physical viewport dimensions.
 *
 * Priority:
 *  1. Exact (width, height) match (highest refresh rate).
 *  2. Closest aspect ratio within 3% delta, then nearest resolution within [1024x600, 4096x2160].
 *  3. Fallback within 15% aspect delta (e.g. MacBook 16:10 connecting to a 16:9-only host).
 *  4. Returns null if no sensible match exists or if currentMode already matches within 40px on both axes.
 */
export function pickBestAutoMatchMode(supportedModes, targetWidth, targetHeight, currentMode = null) {
  if (!Array.isArray(supportedModes) || supportedModes.length === 0) {
    return null;
  }
  const tw = Math.round(Number(targetWidth) || 0);
  const th = Math.round(Number(targetHeight) || 0);
  if (tw < 640 || th < 480) {
    return null;
  }

  const rawCurrent = currentMode && typeof currentMode === "object"
    ? (currentMode.currentMode || currentMode)
    : null;
  const curW = Math.round(Number(rawCurrent?.width ?? rawCurrent?.Width) || 0);
  const curH = Math.round(Number(rawCurrent?.height ?? rawCurrent?.Height) || 0);
  const currentDims = curW > 0 && curH > 0 ? { width: curW, height: curH } : null;

  if (currentDims && isWithinPxTolerance(currentDims, { width: tw, height: th })) {
    return null;
  }

  // Deduplicate by (width, height), keeping the highest refresh rate for each resolution.
  const byResolution = new Map();
  for (const raw of supportedModes) {
    const mode = normalizeAutoMatchCandidate(raw);
    if (!mode) continue;
    const key = `${mode.width}x${mode.height}`;
    const existing = byResolution.get(key);
    if (!existing || mode.hz > existing.hz) {
      byResolution.set(key, mode);
    }
  }
  if (byResolution.size === 0) {
    return null;
  }

  const candidates = [...byResolution.values()];
  const exact = byResolution.get(`${tw}x${th}`);
  if (exact) {
    if (currentDims && isWithinPxTolerance(exact, currentDims)) {
      return null;
    }
    return exact;
  }

  const targetRatio = tw / th;
  const strict = [];
  const fallback = [];
  for (const mode of candidates) {
    const aspectDelta = Math.abs(mode.width / mode.height - targetRatio) / targetRatio;
    if (aspectDelta <= STRICT_ASPECT_DELTA) {
      strict.push({ mode, aspectDelta });
    } else if (aspectDelta <= FALLBACK_ASPECT_DELTA) {
      fallback.push({ mode, aspectDelta });
    }
  }

  const pool = strict.length > 0 ? strict : fallback;
  if (pool.length === 0) {
    return null;
  }

  const aspectWeight = strict.length > 0 ? 2 : 4;
  let best = null;
  let bestScore = Infinity;

  for (const { mode, aspectDelta } of pool) {
    const wErr = Math.abs(mode.width - tw) / tw;
    const hErr = Math.abs(mode.height - th) / th;
    const resScore = (wErr + hErr) * 0.5;
    const overPenalty = mode.width > tw * 1.05 || mode.height > th * 1.05 ? 0.04 : 0;
    const hzTieBreak = -mode.hz * 1e-5;
    const score = aspectDelta * aspectWeight + resScore + overPenalty + hzTieBreak;
    if (score < bestScore) {
      bestScore = score;
      best = mode;
    }
  }

  if (!best) {
    return null;
  }
  if (currentDims && isWithinPxTolerance(best, currentDims)) {
    return null;
  }
  return best;
}

export function mountAutoMatchResSetting(
  doc = globalThis.document,
  storage = globalThis.localStorage,
  { onChange } = {},
) {
  const toggle = doc?.getElementById?.("auto-match-res-toggle") || null;
  function sync() {
    const enabled = loadAutoMatchRes(storage);
    if (toggle) {
      toggle.checked = enabled;
    }
    return enabled;
  }
  sync();
  if (toggle) {
    toggle.addEventListener("change", () => {
      const enabled = saveAutoMatchRes(toggle.checked, storage);
      onChange?.(enabled);
    });
  }
  return {
    sync,
    getEnabled: () => loadAutoMatchRes(storage),
    setEnabled(enabled) {
      const next = saveAutoMatchRes(enabled, storage);
      if (toggle) {
        toggle.checked = next;
      }
      onChange?.(next);
      return next;
    },
  };
}

export function makeDisplayScale({
  current = () => null,
  screen = null,
  onLayoutChange = null,
  onPanUpdate = null,
  onMenuToggle = null,
  toast = null,
  log = null,
  isPointerBlocked = () => false,
  canEdgePan = () => false,
  storage = globalThis.localStorage,
  doc = globalThis.document,
  win = globalThis.window,
  requestFrame = (cb) => (typeof globalThis.requestAnimationFrame === "function"
    ? globalThis.requestAnimationFrame(cb)
    : setTimeout(() => cb(Date.now()), 16)),
  cancelFrame = (id) => (typeof globalThis.cancelAnimationFrame === "function"
    ? globalThis.cancelAnimationFrame(id)
    : clearTimeout(id)),
} = {}) {
  const btn = doc?.getElementById?.("hud-scale-btn") || null;
  const label = doc?.getElementById?.("hud-scale-label") || null;
  const popover = doc?.getElementById?.("hud-scale-popover") || null;
  const options = popover ? [...popover.querySelectorAll(".hud-scale-opt[data-scale-mode]")] : [];

  let mode = loadScaleMode(storage);
  let panX = 0;
  let panY = 0;
  let lastLayout = null;
  let edgeRaf = 0;
  let lastTickTs = 0;
  let pointerState = { active: false, clientX: 0, clientY: 0 };

  function renderHud() {
    if (label) {
      label.textContent = SCALE_MODE_PILL[mode] || SCALE_MODE_PILL.fit;
      label.classList.toggle("is-accent", mode !== "fit");
    }
    if (btn) {
      btn.dataset.scaleMode = mode;
    }
    for (const opt of options) {
      opt.setAttribute("aria-checked", String(opt.dataset.scaleMode === mode));
    }
  }

  function isMenuOpen() {
    return Boolean(popover && !popover.hidden);
  }

  function closeMenu() {
    if (!popover || !btn) return;
    const wasOpen = !popover.hidden;
    popover.hidden = true;
    btn.setAttribute("aria-expanded", "false");
    if (wasOpen && typeof onMenuToggle === "function") {
      onMenuToggle(false);
    }
  }

  function openMenu() {
    if (!popover || !btn) return;
    renderHud();
    popover.hidden = false;
    btn.setAttribute("aria-expanded", "true");
    if (typeof onMenuToggle === "function") {
      onMenuToggle(true);
    }
    requestFrame(() => {
      if (!popover.hidden && typeof popover.scrollIntoView === "function") {
        popover.scrollIntoView({ block: "nearest", behavior: "smooth" });
      }
    });
  }

  function stopEdgePan() {
    if (edgeRaf) {
      cancelFrame(edgeRaf);
      edgeRaf = 0;
    }
    lastTickTs = 0;
    pointerState.active = false;
  }

  function resetPan() {
    panX = 0;
    panY = 0;
    stopEdgePan();
  }

  function applyTransform(picture, layout) {
    if (!picture) return;
    if (layout.canPan) {
      picture.dataset.scalePannable = "true";
      if (layout.panX !== 0 || layout.panY !== 0) {
        picture.style.transform = `translate3d(${layout.panX}px, ${layout.panY}px, 0)`;
      } else {
        picture.style.transform = "";
      }
    } else {
      delete picture.dataset.scalePannable;
      picture.style.transform = "";
    }
  }

  function applyLayout(picture, { stageWidth, stageHeight, videoWidth, videoHeight, dpr = win?.devicePixelRatio || 1 } = {}) {
    const layout = computePictureLayout({
      stageWidth,
      stageHeight,
      videoWidth,
      videoHeight,
      mode,
      panX,
      panY,
      dpr,
    });
    lastLayout = layout;
    if (!picture || !layout.valid) {
      stopEdgePan();
      return layout;
    }
    panX = layout.panX;
    panY = layout.panY;
    picture.style.width = `${layout.width}px`;
    picture.style.height = `${layout.height}px`;
    picture.dataset.scaleMode = layout.mode;
    applyTransform(picture, layout);
    if (!layout.canPan) {
      stopEdgePan();
    }
    return layout;
  }

  function clearPicture(picture) {
    resetPan();
    lastLayout = null;
    if (!picture) return;
    delete picture.dataset.scaleMode;
    delete picture.dataset.scalePannable;
    picture.style.transform = "";
  }

  function setMode(nextMode, { persist = true, silent = false } = {}) {
    const normalized = normalizeScaleMode(nextMode);
    const changed = normalized !== mode;
    mode = normalized;
    if (persist) {
      saveScaleMode(mode, storage);
    }
    panX = 0;
    panY = 0;
    stopEdgePan();
    closeMenu();
    renderHud();
    onLayoutChange?.(mode);
    if (changed) {
      log?.("display", `scale mode=${mode}`, current()?.name || "");
      if (!silent) {
        const suffix = mode === "native" ? "（移至画面边缘可平滑平移）" : "";
        toast?.(`显示缩放：${SCALE_MODE_LABEL[mode]}${suffix}`, false, 2400);
      }
    }
    return mode;
  }

  function stepEdgePan(ts) {
    edgeRaf = 0;
    if (!pointerState.active || !lastLayout?.valid || !lastLayout.canPan || mode === "fit" || !canEdgePan()) {
      stopEdgePan();
      return;
    }
    const session = current();
    const picture = session?.picture;
    if (!picture || !screen?.getBoundingClientRect) {
      stopEdgePan();
      return;
    }
    const rect = screen.getBoundingClientRect();
    if (!rect || rect.width <= 0 || rect.height <= 0) {
      stopEdgePan();
      return;
    }
    const nowTs = Number.isFinite(ts) ? ts : Date.now();
    const dtMs = lastTickTs > 0 ? nowTs - lastTickTs : DEFAULT_FRAME_DT_MS;
    lastTickTs = nowTs;

    const next = computeEdgePan({
      pointerX: pointerState.clientX - rect.left,
      pointerY: pointerState.clientY - rect.top,
      stageWidth: rect.width,
      stageHeight: rect.height,
      currentPanX: panX,
      currentPanY: panY,
      maxPanX: lastLayout.maxPanX,
      maxPanY: lastLayout.maxPanY,
      dtMs,
    });

    if (next.changed) {
      panX = next.panX;
      panY = next.panY;
      lastLayout = {
        ...lastLayout,
        panX,
        panY,
      };
      applyTransform(picture, lastLayout);
      onPanUpdate?.({
        panX,
        panY,
        clientX: pointerState.clientX,
        clientY: pointerState.clientY,
      });
      edgeRaf = requestFrame(stepEdgePan);
      return;
    }

    // Either back inside the center deadzone or already resting at the max pan limit:
    // pause the rAF loop so idle CPU stays at zero until the next pointermove.
    lastTickTs = 0;
  }

  function updatePointer(clientX, clientY, target, pointerType = "mouse") {
    if (
      pointerType !== "mouse" ||
      mode === "fit" ||
      !lastLayout?.valid ||
      !lastLayout.canPan ||
      !canEdgePan() ||
      isPointerBlocked(target) ||
      !screen?.getBoundingClientRect
    ) {
      stopEdgePan();
      return;
    }
    const rect = screen.getBoundingClientRect();
    if (!rect || rect.width <= 0 || rect.height <= 0) {
      stopEdgePan();
      return;
    }
    const relX = clientX - rect.left;
    const relY = clientY - rect.top;
    if (relX < 0 || relX > rect.width || relY < 0 || relY > rect.height) {
      stopEdgePan();
      return;
    }

    pointerState.active = true;
    pointerState.clientX = clientX;
    pointerState.clientY = clientY;

    const probe = computeEdgePan({
      pointerX: relX,
      pointerY: relY,
      stageWidth: rect.width,
      stageHeight: rect.height,
      currentPanX: panX,
      currentPanY: panY,
      maxPanX: lastLayout.maxPanX,
      maxPanY: lastLayout.maxPanY,
      dtMs: DEFAULT_FRAME_DT_MS,
    });
    if (probe.inEdgeZone && probe.changed) {
      if (!edgeRaf) {
        lastTickTs = 0;
        edgeRaf = requestFrame(stepEdgePan);
      }
    } else if (edgeRaf) {
      cancelFrame(edgeRaf);
      edgeRaf = 0;
      lastTickTs = 0;
    }
  }

  if (btn) {
    btn.addEventListener("click", (event) => {
      event.stopPropagation();
      if (isMenuOpen()) {
        closeMenu();
      } else {
        openMenu();
        if (event.detail === 0) {
          popover?.querySelector('[aria-checked="true"]')?.focus();
        }
      }
    });
  }

  if (popover) {
    popover.addEventListener("click", (event) => event.stopPropagation());
    popover.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        closeMenu();
        btn?.focus();
        return;
      }
      const index = options.indexOf(event.target);
      if (index < 0 || event.altKey || event.metaKey || event.ctrlKey) return;
      const count = options.length;
      const next = {
        ArrowUp: (index + count - 1) % count,
        ArrowDown: (index + 1) % count,
        Home: 0,
        End: count - 1,
      }[event.key];
      if (next === undefined) return;
      event.preventDefault();
      event.stopPropagation();
      options[next].focus();
    });
  }

  for (const opt of options) {
    opt.addEventListener("click", (event) => {
      event.stopPropagation();
      setMode(opt.dataset.scaleMode || "fit");
      if (event.detail === 0) {
        btn?.focus();
      }
    });
  }

  renderHud();

  return {
    getMode: () => mode,
    setMode,
    getPan: () => ({ panX, panY }),
    resetPan,
    applyLayout,
    clearPicture,
    updatePointer,
    stopEdgePan,
    isMenuOpen,
    closeMenu,
    handleEscape() {
      if (!isMenuOpen()) return false;
      closeMenu();
      btn?.focus();
      return true;
    },
    render: renderHud,
    dispose() {
      closeMenu();
      resetPan();
      lastLayout = null;
    },
  };
}
