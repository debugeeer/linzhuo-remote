import { hasOwn, randomUUID, timeoutSignal } from "./compat.js";
import { appendResultChunk, sendChunkedPaste, sizeLimit } from "./clipboard-chunks.js";
import { logClient } from "./logs.js";

const encoder = new TextEncoder();

export function clamp01(value) {
  const n = Number(value);
  if (!Number.isFinite(n)) return 0;
  return Math.min(1, Math.max(0, n));
}

export function buildSmoothPointerPath(from, to, { minSteps = 8, maxSteps = 26, curveSign = 1 } = {}) {
  const startX = clamp01(from?.x ?? 0.5);
  const startY = clamp01(from?.y ?? 0.5);
  const endX = clamp01(to?.x ?? startX);
  const endY = clamp01(to?.y ?? startY);

  const dx = endX - startX;
  const dy = endY - startY;
  const dist = Math.hypot(dx, dy);
  if (dist < 0.002) {
    return [{ x: endX, y: endY }];
  }

  const steps = Math.max(minSteps, Math.min(maxSteps, Math.round(dist * 26)));
  // Subtle perpendicular offset for natural easing (capped at 1.8% of viewport).
  const arcMag = Math.min(0.018, dist * 0.08) * (curveSign >= 0 ? 1 : -1);
  const perpX = (-dy / dist) * arcMag;
  const perpY = (dx / dist) * arcMag;
  const ctrlX = clamp01((startX + endX) * 0.5 + perpX);
  const ctrlY = clamp01((startY + endY) * 0.5 + perpY);

  const points = [];
  for (let i = 1; i <= steps; i++) {
    const rawT = i / steps;
    // Cubic ease-in-out so velocity ramps up smoothly and decelerates onto the target.
    const t = rawT < 0.5
      ? 4 * rawT * rawT * rawT
      : 1 - Math.pow(-2 * rawT + 2, 3) / 2;
    const inv = 1 - t;
    const x = i === steps ? endX : clamp01(inv * inv * startX + 2 * inv * t * ctrlX + t * t * endX);
    const y = i === steps ? endY : clamp01(inv * inv * startY + 2 * inv * t * ctrlY + t * t * endY);
    points.push({ x, y });
  }
  return points;
}

export function computeCaptureSize(videoWidth, videoHeight, maxWidth = 1280) {
  const vw = Math.max(0, Math.round(Number(videoWidth) || 0));
  const vh = Math.max(0, Math.round(Number(videoHeight) || 0));
  if (!vw || !vh) return null;
  const limit = Number(maxWidth);
  if (Number.isFinite(limit) && limit > 0 && vw > limit) {
    const scale = limit / vw;
    return {
      width: Math.max(1, Math.round(vw * scale)),
      height: Math.max(1, Math.round(vh * scale)),
    };
  }
  return { width: vw, height: vh };
}

export function resolveCaptureRegion(region, videoWidth, videoHeight) {
  const vw = Math.max(0, Math.round(Number(videoWidth) || 0));
  const vh = Math.max(0, Math.round(Number(videoHeight) || 0));
  if (!vw || !vh || !region || typeof region !== "object") return null;

  const rx = Number(region.x);
  const ry = Number(region.y);
  const rw = Number(region.width);
  const rh = Number(region.height);
  if (![rx, ry, rw, rh].every(Number.isFinite) || rw <= 0 || rh <= 0) return null;

  const space = String(region.coordinateSpace || region.coordinate_space || "auto").toLowerCase();
  const isNorm = space === "normalized" || (space !== "pixels" && rx >= 0 && ry >= 0 && rx <= 1 && ry <= 1 && rw <= 1 && rh <= 1);

  let sx = isNorm ? Math.round(rx * vw) : Math.round(rx);
  let sy = isNorm ? Math.round(ry * vh) : Math.round(ry);
  let sw = isNorm ? Math.round(rw * vw) : Math.round(rw);
  let sh = isNorm ? Math.round(rh * vh) : Math.round(rh);

  sx = Math.max(0, Math.min(vw - 1, sx));
  sy = Math.max(0, Math.min(vh - 1, sy));
  sw = Math.max(1, Math.min(vw - sx, sw));
  sh = Math.max(1, Math.min(vh - sy, sh));
  return {
    x: sx,
    y: sy,
    width: sw,
    height: sh,
    normX: sx / vw,
    normY: sy / vh,
    normW: sw / vw,
    normH: sh / vh,
  };
}

export function computeFrameDiffRatio(bufA, bufB) {
  if (!bufA || !bufB || bufA.length !== bufB.length || bufA.length < 4) return 0;
  let sum = 0;
  const pixels = Math.floor(bufA.length / 4);
  for (let i = 0; i < bufA.length; i += 4) {
    sum += (Math.abs(bufA[i] - bufB[i]) + Math.abs(bufA[i + 1] - bufB[i + 1]) + Math.abs(bufA[i + 2] - bufB[i + 2])) / (3 * 255);
  }
  return pixels > 0 ? sum / pixels : 0;
}

export function normalizeMouseButton(raw, fallback = 0) {
  if (raw === 1 || raw === "1" || String(raw || "").toLowerCase() === "middle") return 1;
  if (raw === 2 || raw === "2" || String(raw || "").toLowerCase() === "right") return 2;
  if (raw === 0 || raw === "0" || String(raw || "").toLowerCase() === "left") return 0;
  return fallback;
}

export function mapPointerCoordinates(params, videoWidth, videoHeight) {
  if (!params || typeof params !== "object") return null;
  const vw = Math.max(0, Number(videoWidth) || 0);
  const vh = Math.max(0, Number(videoHeight) || 0);
  const refW = Number(params.frameWidth) > 0 ? Number(params.frameWidth) : vw;
  const refH = Number(params.frameHeight) > 0 ? Number(params.frameHeight) : vh;
  const normalized = params.normalized === true;

  const mapAxis = (raw, ref) => {
    const n = Number(raw);
    if (!Number.isFinite(n)) return null;
    if (normalized) return clamp01(n);
    if (!ref || ref <= 0) return null;
    return clamp01(n / ref);
  };

  const x = mapAxis(params.x, refW);
  const y = mapAxis(params.y, refH);
  if (x === null || y === null) return null;

  const out = {
    x,
    y,
    pixelX: Math.round(x * (refW || vw || 1)),
    pixelY: Math.round(y * (refH || vh || 1)),
  };

  if (params.toX !== undefined && params.toY !== undefined) {
    const toX = mapAxis(params.toX, refW);
    const toY = mapAxis(params.toY, refH);
    if (toX !== null && toY !== null) {
      out.toX = toX;
      out.toY = toY;
      out.toPixelX = Math.round(toX * (refW || vw || 1));
      out.toPixelY = Math.round(toY * (refH || vh || 1));
    }
  }
  return out;
}

const NAMED_KEY_CODES = Object.freeze({
  enter: "Enter",
  return: "Enter",
  tab: "Tab",
  space: "Space",
  spacebar: "Space",
  backspace: "Backspace",
  bs: "Backspace",
  esc: "Escape",
  escape: "Escape",
  del: "Delete",
  delete: "Delete",
  ins: "Insert",
  insert: "Insert",
  home: "Home",
  end: "End",
  pageup: "PageUp",
  pgup: "PageUp",
  pagedown: "PageDown",
  pgdn: "PageDown",
  up: "ArrowUp",
  arrowup: "ArrowUp",
  down: "ArrowDown",
  arrowdown: "ArrowDown",
  left: "ArrowLeft",
  arrowleft: "ArrowLeft",
  right: "ArrowRight",
  arrowright: "ArrowRight",
  ctrl: "ControlLeft",
  control: "ControlLeft",
  ctrlleft: "ControlLeft",
  controlleft: "ControlLeft",
  ctrlright: "ControlRight",
  controlright: "ControlRight",
  alt: "AltLeft",
  option: "AltLeft",
  altleft: "AltLeft",
  altright: "AltRight",
  shift: "ShiftLeft",
  shiftleft: "ShiftLeft",
  shiftright: "ShiftRight",
  meta: "MetaLeft",
  cmd: "MetaLeft",
  command: "MetaLeft",
  win: "MetaLeft",
  windows: "MetaLeft",
  super: "MetaLeft",
  metaleft: "MetaLeft",
  metaright: "MetaRight",
  capslock: "CapsLock",
  contextmenu: "ContextMenu",
  menu: "ContextMenu",
});

const ASCII_SYMBOL_CODES = Object.freeze({
  " ": { code: "Space", shift: false },
  "\n": { code: "Enter", shift: false },
  "\r": { code: "Enter", shift: false },
  "\t": { code: "Tab", shift: false },
  "-": { code: "Minus", shift: false },
  "_": { code: "Minus", shift: true },
  "=": { code: "Equal", shift: false },
  "+": { code: "Equal", shift: true },
  "[": { code: "BracketLeft", shift: false },
  "{": { code: "BracketLeft", shift: true },
  "]": { code: "BracketRight", shift: false },
  "}": { code: "BracketRight", shift: true },
  "\\": { code: "Backslash", shift: false },
  "|": { code: "Backslash", shift: true },
  ";": { code: "Semicolon", shift: false },
  ":": { code: "Semicolon", shift: true },
  "'": { code: "Quote", shift: false },
  "\"": { code: "Quote", shift: true },
  "`": { code: "Backquote", shift: false },
  "~": { code: "Backquote", shift: true },
  ",": { code: "Comma", shift: false },
  "<": { code: "Comma", shift: true },
  ".": { code: "Period", shift: false },
  ">": { code: "Period", shift: true },
  "/": { code: "Slash", shift: false },
  "?": { code: "Slash", shift: true },
  "!": { code: "Digit1", shift: true },
  "@": { code: "Digit2", shift: true },
  "#": { code: "Digit3", shift: true },
  "$": { code: "Digit4", shift: true },
  "%": { code: "Digit5", shift: true },
  "^": { code: "Digit6", shift: true },
  "&": { code: "Digit7", shift: true },
  "*": { code: "Digit8", shift: true },
  "(": { code: "Digit9", shift: true },
  ")": { code: "Digit0", shift: true },
});

const DIRECT_DOM_CODE_RE = /^(Key[A-Z]|Digit[0-9]|F([1-9]|1[0-9]|2[0-4])|Numpad(Enter|Divide|Multiply|Subtract|Add|Decimal|[0-9])|Arrow(Up|Down|Left|Right)|(Control|Shift|Alt|Meta)(Left|Right)|Enter|Tab|Space|Backspace|Escape|Delete|Insert|Home|End|PageUp|PageDown|Minus|Equal|BracketLeft|BracketRight|Backslash|Semicolon|Quote|Backquote|Comma|Period|Slash|CapsLock|ScrollLock|ContextMenu|IntlBackslash|IntlRo|IntlYen)$/;

export function resolveKeySpec(rawKey) {
  if (typeof rawKey !== "string" || !rawKey) return null;
  if (rawKey.length === 1) {
    if (rawKey >= "a" && rawKey <= "z") {
      return { code: "Key" + rawKey.toUpperCase(), shift: false };
    }
    if (rawKey >= "A" && rawKey <= "Z") {
      return { code: "Key" + rawKey, shift: true };
    }
    if (rawKey >= "0" && rawKey <= "9") {
      return { code: "Digit" + rawKey, shift: false };
    }
    if (hasOwn(ASCII_SYMBOL_CODES, rawKey)) {
      return { ...ASCII_SYMBOL_CODES[rawKey] };
    }
    return null;
  }
  const trimmed = rawKey.trim();
  if (!trimmed) return null;
  if (DIRECT_DOM_CODE_RE.test(trimmed)) {
    return { code: trimmed, shift: false };
  }
  const lower = trimmed.toLowerCase();
  if (hasOwn(NAMED_KEY_CODES, lower)) {
    return { code: NAMED_KEY_CODES[lower], shift: false };
  }
  if (/^f([1-9]|1[0-9]|2[0-4])$/.test(lower)) {
    return { code: lower.toUpperCase(), shift: false };
  }
  return null;
}

export function buildTypeKeySteps(text) {
  if (typeof text !== "string" || !text || text.length > 200) return null;
  const steps = [];
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch.charCodeAt(0) > 127) return null;
    const spec = resolveKeySpec(ch);
    if (!spec) return null;
    steps.push(spec);
  }
  return steps;
}

export function needsClipboardPasteForText(text) {
  if (typeof text !== "string" || !text) return false;
  return buildTypeKeySteps(text) === null;
}

const MODIFIER_CODES = new Set([
  "ControlLeft", "ControlRight",
  "AltLeft", "AltRight",
  "ShiftLeft", "ShiftRight",
  "MetaLeft", "MetaRight",
]);

export function isModifierOnlyCode(code) {
  return MODIFIER_CODES.has(code);
}

export function createDoubleEscDetector(windowMs = 600) {
  let lastEscAt = 0;
  return {
    record(event, now = Date.now()) {
      const code = event?.code || (event?.key === "Escape" ? "Escape" : "");
      if (code !== "Escape" || event?.ctrlKey || event?.altKey || event?.metaKey || event?.shiftKey) {
        lastEscAt = 0;
        return false;
      }
      if (event?.repeat) {
        return false;
      }
      if (lastEscAt > 0 && now - lastEscAt <= windowMs) {
        lastEscAt = 0;
        return true;
      }
      lastEscAt = now;
      return false;
    },
    reset() {
      lastEscAt = 0;
    },
  };
}

export function evaluateHumanInputDuringAI({ delegation, inputKind, event }) {
  if (!delegation || delegation.paused) {
    return { mode: "passthrough", pauseAI: false, blockForwarding: false, reason: "" };
  }
  if (inputKind === "pointermove" || inputKind === "wheel") {
    return { mode: "ignore", pauseAI: false, blockForwarding: true, reason: "" };
  }
  if (inputKind === "pointerdown") {
    return { mode: "takeover", pauseAI: true, blockForwarding: true, reason: "机主点击画面接管控制" };
  }
  if (inputKind === "keydown") {
    const code = event?.code || "";
    if (!code || isModifierOnlyCode(code)) {
      return { mode: "ignore", pauseAI: false, blockForwarding: true, reason: "" };
    }
    if (code === "Escape" && !event?.ctrlKey && !event?.altKey && !event?.metaKey && !event?.shiftKey) {
      return { mode: "esc-check", pauseAI: false, blockForwarding: true, reason: "" };
    }
    return { mode: "takeover", pauseAI: true, blockForwarding: true, reason: "机主按键接管控制" };
  }
  return { mode: "ignore", pauseAI: false, blockForwarding: true, reason: "" };
}

export function shortDeviceId(deviceId, fingerprint, key) {
  const pickHex = (raw) => {
    const s = String(raw || "").trim().toLowerCase();
    return /^[0-9a-f]{12,}$/.test(s) ? s.slice(0, 12) : "";
  };
  return pickHex(fingerprint) || pickHex(deviceId) || pickHex(key) || String(deviceId || key || "");
}

export function matchSessionDelegation(session, delegations) {
  if (!session || !delegations) return null;
  const list = Array.isArray(delegations)
    ? delegations
    : delegations instanceof Map
      ? [...delegations.values()]
      : Object.values(delegations);
  if (!list.length) return null;
  const sid = shortDeviceId(session.deviceId, session.fingerprint, session.key);
  const fullId = String(session.deviceId || session.fingerprint || "").toLowerCase();
  const key = String(session.key || "");
  for (const d of list) {
    if (!d) continue;
    const did = String(d.deviceId || "").toLowerCase();
    if (!did) continue;
    if (did === sid.toLowerCase() || (fullId && fullId.startsWith(did)) || (key && key.toLowerCase().startsWith(did))) {
      return d;
    }
  }
  return null;
}

export function shouldAllowBackgroundPause(session, delegations) {
  return !matchSessionDelegation(session, delegations);
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function formatOverlayActionLabel(action, params) {
  if (action === "mouse_action") {
    const op = params?.op || "click";
    const px = Number.isFinite(params?.pixelX) ? Math.round(params.pixelX) : null;
    const py = Number.isFinite(params?.pixelY) ? Math.round(params.pixelY) : null;
    const coord = px !== null && py !== null ? ` (${px}, ${py})` : "";
    switch (op) {
      case "move": return `移动${coord}`;
      case "double_click": return `双击${coord}`;
      case "right_click": return `右键${coord}`;
      case "drag": return `拖拽${coord}`;
      case "scroll": return "滚动画面";
      default: return `点击${coord}`;
    }
  }
  if (action === "keyboard_action") {
    const op = params?.op || "";
    if (op === "type_text") {
      const len = typeof params?.text === "string" ? [...params.text].length : 0;
      return `输入文本 (${len} 字符)`;
    }
    if (op === "press_key") {
      return `按键 ${String(params?.key || "").slice(0, 20)}`;
    }
    if (op === "hotkey" && Array.isArray(params?.keys)) {
      return `快捷键 ${params.keys.slice(0, 5).join("+")}`;
    }
    return "键盘操作";
  }
  if (action === "clipboard_read") return "读取剪贴板";
  if (action === "clipboard_write") return "写入剪贴板";
  if (action === "send_file") return "发送文件到远端";
  if (action === "fetch_file") return "获取远端文件";
  if (action === "list_files") return "查询远端目录";
  if (action === "list_displays") return "查询显示器列表";
  if (action === "switch_display") return "切换远端显示器";
  if (action === "list_windows") return "查询可见窗口";
  if (action === "focus_window") return "切换窗口焦点";
  if (action === "wait_for_change") return "等待画面变化";
  return "";
}

export function createHubAgent(deps) {
  const {
    authKey,
    getSessions,
    getActive,
    getDevices,
    getDeviceGroup,
    getKnownGroups,
    isRemoteHidden,
    sendChannel,
    activateSession,
    connectBackground,
    syncVisibility,
    renderTabs,
    captureInput,
    releaseInput,
    showToast,
  } = deps;

  const banner = document.querySelector("#ai-hub-banner");
  const bannerDot = document.querySelector("#ai-hub-banner-dot");
  const bannerTitle = document.querySelector("#ai-hub-banner-title");
  const bannerAction = document.querySelector("#ai-hub-banner-action");
  const bannerHint = document.querySelector("#ai-hub-banner-hint");
  const pauseBtn = document.querySelector("#ai-hub-pause");
  const resumeBtn = document.querySelector("#ai-hub-resume");
  const terminateBtn = document.querySelector("#ai-hub-terminate");

  const overlay = document.querySelector("#ai-agent-overlay");
  const overlayCursor = document.querySelector("#ai-agent-cursor");
  const overlayRipples = document.querySelector("#ai-agent-ripples");
  const overlayPill = document.querySelector("#ai-agent-pill");
  const screenEl = document.querySelector("#screen");

  const delegations = new Map(); // 12-hex deviceId -> delegation snapshot
  const deviceQueues = new Map(); // session.key -> Promise tail
  const pendingClipboardJobs = new Map(); // clipboard request id -> { resolve, reject, timer, resultChunk }
  const pendingHubTrustJobs = new Map(); // hub-trust request id -> { resolve, reject, timer }
  const pendingForegroundJobs = new Map(); // foreground-check request id -> { resolve, reject, timer }
  const pendingFetchJobs = new Map(); // mcp-fetch-file request id -> { resolve, reject, timer, chunks, expectedSeq, total, bytes }
  const pendingListFilesJobs = new Map(); // mcp-list-files request id -> { resolve, reject, timer }
  const pendingWindowsJobs = new Map(); // mcp-list-windows / mcp-focus-window id -> { resolve, reject, timer }
  const pendingDisplayWaiters = new Map(); // session.key -> Set<{ resolve, timer }>
  const bgVideoMirrors = new Map(); // session.key -> HTMLVideoElement
  const doubleEsc = createDoubleEscDetector(600);

  let sseAbort = null;
  let sseReconnectTimer = 0;
  let stateReportTimer = 0;
  let cursorHideTimer = 0;
  let pillHideTimer = 0;
  let stopped = false;

  function apiHeaders(json = false) {
    const headers = {};
    if (authKey) headers["X-LanRemote-Desktop"] = authKey;
    if (json) headers["Content-Type"] = "application/json";
    return headers;
  }

  function findSessionForTarget(target) {
    if (!target) return null;
    const sessionsMap = getSessions();
    if (target.viewerKey && sessionsMap.has(target.viewerKey)) {
      return sessionsMap.get(target.viewerKey);
    }
    const wantId = String(target.id || "").toLowerCase();
    const wantRaw = String(target.rawId || "").toLowerCase();
    for (const s of sessionsMap.values()) {
      const sid = shortDeviceId(s.deviceId, s.fingerprint, s.key).toLowerCase();
      if (wantId && sid === wantId) return s;
      if (wantRaw && (String(s.deviceId || "").toLowerCase() === wantRaw || String(s.fingerprint || "").toLowerCase() === wantRaw)) {
        return s;
      }
    }
    return null;
  }

  function ensureBackgroundMirror(session, needed) {
    if (!session) return;
    const existing = bgVideoMirrors.get(session.key);
    if (!needed) {
      if (existing) {
        existing.srcObject = null;
        existing.remove();
        bgVideoMirrors.delete(session.key);
      }
      return;
    }
    const visibleOnScreen = session === getActive() && !isRemoteHidden();
    if (visibleOnScreen) {
      if (existing) {
        existing.srcObject = null;
        existing.remove();
        bgVideoMirrors.delete(session.key);
      }
      return;
    }
    if (!session.stream) return;
    let mirror = existing;
    if (!mirror) {
      mirror = document.createElement("video");
      mirror.className = "ai-bg-video";
      mirror.setAttribute("aria-hidden", "true");
      mirror.autoplay = true;
      mirror.muted = true;
      mirror.playsInline = true;
      mirror.disablePictureInPicture = true;
      document.body.append(mirror);
      bgVideoMirrors.set(session.key, mirror);
    }
    if (mirror.srcObject !== session.stream) {
      mirror.srcObject = session.stream;
    }
    if (mirror.paused) {
      void mirror.play().catch(() => {});
    }
  }

  function syncBackgroundMirrors() {
    const sessionsMap = getSessions();
    const activeKeys = new Set();
    for (const session of sessionsMap.values()) {
      const delegated = Boolean(matchSessionDelegation(session, delegations));
      if (delegated) {
        activeKeys.add(session.key);
      }
      ensureBackgroundMirror(session, delegated);
    }
    for (const [key, mirror] of bgVideoMirrors.entries()) {
      if (!activeKeys.has(key) || !sessionsMap.has(key)) {
        mirror.srcObject = null;
        mirror.remove();
        bgVideoMirrors.delete(key);
      }
    }
  }

  function getDelegation(session) {
    return matchSessionDelegation(session, delegations);
  }

  function isSessionDelegated(session) {
    return Boolean(getDelegation(session));
  }

  function isAIRunningOnSession(session) {
    const d = getDelegation(session);
    return Boolean(d && !d.paused);
  }

  function clearOverlay() {
    clearTimeout(cursorHideTimer);
    clearTimeout(pillHideTimer);
    cursorHideTimer = 0;
    pillHideTimer = 0;
    if (overlayCursor) overlayCursor.hidden = true;
    if (overlayPill) overlayPill.hidden = true;
    if (overlayRipples) overlayRipples.replaceChildren();
  }

  function renderBanner() {
    if (!banner) return;
    const activeSession = getActive();
    const deleg = activeSession ? getDelegation(activeSession) : null;
    if (!deleg || isRemoteHidden()) {
      banner.hidden = true;
      if (overlay) overlay.hidden = true;
      clearOverlay();
      return;
    }
    banner.hidden = false;
    banner.dataset.paused = String(Boolean(deleg.paused));
    if (overlay) overlay.hidden = false;
    if (bannerDot) bannerDot.dataset.paused = String(Boolean(deleg.paused));
    const caller = deleg.caller || "AI";
    if (bannerTitle) {
      bannerTitle.textContent = deleg.paused
        ? `AI 已暂停 · 机主接管中`
        : `AI 操控中 · ${caller}`;
    }
    if (bannerAction) {
      const detail = deleg.paused
        ? (deleg.pausedReason || "处理完可点击「继续 AI」")
        : (deleg.lastAction || "");
      bannerAction.textContent = detail;
      bannerAction.hidden = !detail;
    }
    if (bannerHint) {
      bannerHint.hidden = Boolean(deleg.paused);
    }
    if (pauseBtn) pauseBtn.hidden = Boolean(deleg.paused);
    if (resumeBtn) resumeBtn.hidden = !deleg.paused;
    if (terminateBtn) terminateBtn.hidden = false;
  }

  function positionToScreenCoords(session, normX, normY) {
    if (!screenEl || !session?.picture) return null;
    const screenRect = screenEl.getBoundingClientRect();
    const picRect = session.picture.getBoundingClientRect();
    if (!picRect.width || !picRect.height) return null;
    return {
      left: picRect.left - screenRect.left + clamp01(normX) * picRect.width,
      top: picRect.top - screenRect.top + clamp01(normY) * picRect.height,
      width: screenRect.width,
      height: screenRect.height,
    };
  }

  function showVisualOverlay(session, { normX, normY, rippleKind = "", label = "" }) {
    if (!overlay || session !== getActive() || isRemoteHidden()) return;
    overlay.hidden = false;

    let pt = null;
    if (normX !== undefined && normY !== undefined) {
      pt = positionToScreenCoords(session, normX, normY);
    }
    if (pt && overlayCursor) {
      overlayCursor.hidden = false;
      overlayCursor.style.transform = `translate3d(${Math.round(pt.left)}px, ${Math.round(pt.top)}px, 0)`;
      clearTimeout(cursorHideTimer);
      cursorHideTimer = setTimeout(() => {
        if (overlayCursor) overlayCursor.hidden = true;
      }, 4200);
    }
    if (pt && rippleKind && overlayRipples) {
      const spawnRipple = (delayMs = 0) => {
        const ring = document.createElement("span");
        ring.className = "ai-click-ripple";
        ring.dataset.kind = rippleKind;
        ring.style.left = `${Math.round(pt.left)}px`;
        ring.style.top = `${Math.round(pt.top)}px`;
        if (delayMs > 0) ring.style.animationDelay = `${delayMs}ms`;
        const cleanup = () => ring.remove();
        ring.addEventListener("animationend", cleanup, { once: true });
        setTimeout(cleanup, 900 + delayMs);
        overlayRipples.append(ring);
      };
      spawnRipple(0);
      if (rippleKind === "double_click") {
        spawnRipple(120);
      }
    }
    if (label && overlayPill) {
      overlayPill.textContent = label;
      overlayPill.hidden = false;
      if (pt) {
        const clampedLeft = Math.min(Math.max(14, pt.left + 18), Math.max(14, pt.width - 180));
        const clampedTop = Math.min(Math.max(56, pt.top + 18), Math.max(56, pt.height - 44));
        overlayPill.style.transform = `translate3d(${Math.round(clampedLeft)}px, ${Math.round(clampedTop)}px, 0)`;
      } else {
        overlayPill.style.transform = "translate3d(20px, 64px, 0)";
      }
      clearTimeout(pillHideTimer);
      pillHideTimer = setTimeout(() => {
        if (overlayPill) overlayPill.hidden = true;
      }, 2200);
    }
  }

  function applyDelegationsSnapshot(list) {
    delegations.clear();
    if (Array.isArray(list)) {
      for (const item of list) {
        if (item && item.deviceId) {
          delegations.set(String(item.deviceId).toLowerCase(), item);
        }
      }
    }
    // If active session is now running AI, release local pointer/keyboard capture to prevent cursor fighting.
    const activeSession = getActive();
    if (activeSession && isAIRunningOnSession(activeSession)) {
      releaseInput();
    }
    syncBackgroundMirrors();
    syncVisibility();
    renderTabs();
    renderBanner();
    window.dispatchEvent(new CustomEvent("linzhuo:hub-delegations", {
      detail: { sessions: [...delegations.values()] },
    }));
  }

  async function postReply(reqId, ok, data = null, error = "") {
    if (!authKey || !reqId) return;
    try {
      await fetch("/api/hub/reply", {
        method: "POST",
        headers: apiHeaders(true),
        signal: timeoutSignal(8000),
        body: JSON.stringify({ reqId, ok, ...(data !== null ? { data } : {}), ...(error ? { error } : {}) }),
      });
    } catch (err) {
      logClient("hub", `postReply failed: ${err?.message || err}`, "", "warn");
    }
  }

  async function intervene(deviceId, action, reason = "") {
    if (!authKey || !deviceId) return;
    const key = String(deviceId).toLowerCase();
    const cur = delegations.get(key);
    const activeSession = getActive();
    const session = findSessionForTarget({ id: key });

    // Optimistically update local state immediately so human control has 0ms latency.
    if (action === "pause" && cur) {
      delegations.set(key, { ...cur, paused: true, pausedReason: reason || "机主已暂停 AI 控制" });
      if (session?.control?.readyState === "open") {
        sendChannel(session.control, { type: "release" });
      }
    } else if (action === "resume" && cur) {
      delegations.set(key, { ...cur, paused: false, pausedReason: "" });
      if (session && session === activeSession) {
        releaseInput();
      }
    } else if (action === "terminate") {
      delegations.delete(key);
      if (session?.control?.readyState === "open") {
        sendChannel(session.control, { type: "release" });
      }
    }
    syncBackgroundMirrors();
    syncVisibility();
    renderTabs();
    renderBanner();

    try {
      const resp = await fetch("/api/hub/intervene", {
        method: "POST",
        headers: apiHeaders(true),
        signal: timeoutSignal(6000),
        body: JSON.stringify({ deviceId: key, action, reason }),
      });
      if (resp.ok) {
        const result = await resp.json();
        if (Array.isArray(result?.sessions)) {
          applyDelegationsSnapshot(result.sessions);
        }
      }
    } catch (err) {
      logClient("hub", `intervene ${action} failed: ${err?.message || err}`, "", "warn");
    }
  }

  function triggerHumanTakeover(session, reason) {
    const deleg = getDelegation(session);
    if (!deleg || deleg.paused) return false;
    doubleEsc.reset();
    void intervene(deleg.deviceId, "pause", reason);
    showToast("已暂停 AI 并接管控制，处理完可点击「继续 AI」", false, 4000);
    if (session === getActive() && document.hasFocus()) {
      captureInput({ deferCursorHide: true });
    }
    return true;
  }

  function handleCanvasPointerDown(session, event) {
    const deleg = getDelegation(session);
    const decision = evaluateHumanInputDuringAI({ delegation: deleg, inputKind: "pointerdown", event });
    if (decision.pauseAI) {
      triggerHumanTakeover(session, decision.reason);
      return true;
    }
    return false;
  }

  function handleWindowKeyDown(session, event, code) {
    const deleg = getDelegation(session);
    if (!deleg || deleg.paused) return false;
    const decision = evaluateHumanInputDuringAI({
      delegation: deleg,
      inputKind: "keydown",
      event: { code, ctrlKey: event.ctrlKey, altKey: event.altKey, metaKey: event.metaKey, shiftKey: event.shiftKey, repeat: event.repeat },
    });
    if (decision.mode === "esc-check") {
      if (doubleEsc.record({ code, ctrlKey: event.ctrlKey, altKey: event.altKey, metaKey: event.metaKey, shiftKey: event.shiftKey, repeat: event.repeat })) {
        event.preventDefault();
        triggerHumanTakeover(session, "机主双击 Esc 接管控制");
      }
      return true;
    }
    if (decision.mode === "takeover") {
      event.preventDefault();
      triggerHumanTakeover(session, decision.reason);
      return true;
    }
    if (decision.mode === "ignore") {
      return true;
    }
    return false;
  }

  function handleControlMessage(session, message, rawData) {
    if (!message || typeof message !== "object") {
      return false;
    }
    if ((message.type === "displays" || message.type === "display-result") && pendingDisplayWaiters.has(session.key)) {
      const waiters = pendingDisplayWaiters.get(session.key);
      if (waiters && waiters.size) {
        for (const w of [...waiters]) {
          if (!w.wantType || w.wantType === message.type) {
            clearTimeout(w.timer);
            waiters.delete(w);
            w.resolve(message);
          }
        }
        if (waiters.size === 0) pendingDisplayWaiters.delete(session.key);
      }
      // Return false so displays.js also processes the message and updates session.displays.
      return false;
    }
    if (typeof message.id !== "string") {
      return false;
    }
    if (message.type === "mcp-list-files-result" && pendingListFilesJobs.has(message.id)) {
      const job = pendingListFilesJobs.get(message.id);
      clearTimeout(job.timer);
      pendingListFilesJobs.delete(message.id);
      if (message.ok) {
        job.resolve({
          dir: typeof message.dir === "string" ? message.dir : "",
          entries: Array.isArray(message.entries) ? message.entries : [],
          truncated: Boolean(message.truncated),
        });
      } else {
        job.reject(new Error(typeof message.error === "string" && message.error ? message.error : "读取远端目录失败"));
      }
      return true;
    }
    if ((message.type === "mcp-list-windows-result" || message.type === "mcp-focus-window-result") && pendingWindowsJobs.has(message.id)) {
      const job = pendingWindowsJobs.get(message.id);
      clearTimeout(job.timer);
      pendingWindowsJobs.delete(message.id);
      if (message.ok) {
        job.resolve(message);
      } else {
        job.reject(new Error(typeof message.error === "string" && message.error ? message.error : "窗口操作失败"));
      }
      return true;
    }
    if (message.type === "hub-trust-result" && pendingHubTrustJobs.has(message.id)) {
      const job = pendingHubTrustJobs.get(message.id);
      clearTimeout(job.timer);
      pendingHubTrustJobs.delete(message.id);
      if (message.ok) {
        job.resolve(message);
      } else {
        job.reject(new Error(typeof message.error === "string" && message.error ? message.error : "同步 AI 枢纽凭据失败"));
      }
      return true;
    }
    if (message.type === "foreground-check-result" && pendingForegroundJobs.has(message.id)) {
      const job = pendingForegroundJobs.get(message.id);
      clearTimeout(job.timer);
      pendingForegroundJobs.delete(message.id);
      job.resolve({
        supported: true,
        sensitive: Boolean(message.sensitive),
        app: typeof message.app === "string" ? message.app : "",
        category: typeof message.category === "string" ? message.category : "",
      });
      return true;
    }
    if ((message.type === "mcp-fetch-file-chunk" || message.type === "mcp-fetch-file-done") && pendingFetchJobs.has(message.id)) {
      const job = pendingFetchJobs.get(message.id);
      if (message.type === "mcp-fetch-file-chunk") {
        clearTimeout(job.timer);
        job.timer = setTimeout(() => {
          if (pendingFetchJobs.get(message.id) === job) {
            pendingFetchJobs.delete(message.id);
            job.reject(new Error("接收远端文件分片超时"));
          }
        }, 15000);
        const seq = Number(message.seq);
        const total = Number(message.total);
        if (!Number.isInteger(seq) || seq !== job.expectedSeq || !Number.isInteger(total) || total <= 0 || total > 1024 || (job.total && job.total !== total)) {
          clearTimeout(job.timer);
          pendingFetchJobs.delete(message.id);
          job.reject(new Error("远端文件分片顺序异常"));
          return true;
        }
        job.total = total;
        job.expectedSeq = seq + 1;
        let bytes;
        try {
          const binStr = atob(String(message.data || ""));
          bytes = new Uint8Array(binStr.length);
          for (let i = 0; i < binStr.length; i++) {
            bytes[i] = binStr.charCodeAt(i);
          }
        } catch {
          clearTimeout(job.timer);
          pendingFetchJobs.delete(message.id);
          job.reject(new Error("远端文件分片解码失败"));
          return true;
        }
        job.bytes += bytes.byteLength;
        if (job.bytes > 32 * 1024 * 1024) {
          clearTimeout(job.timer);
          pendingFetchJobs.delete(message.id);
          job.reject(new Error("远端文件超过 32 MiB 限制"));
          return true;
        }
        job.chunks.push(bytes);
        return true;
      }
      clearTimeout(job.timer);
      pendingFetchJobs.delete(message.id);
      if (!message.ok) {
        job.reject(new Error(typeof message.error === "string" && message.error ? message.error : "读取远端文件失败"));
        return true;
      }
      if (job.total > 0 && job.expectedSeq !== job.total) {
        job.reject(new Error("远端文件分片不完整"));
        return true;
      }
      job.resolve({
        blob: new Blob(job.chunks, { type: "application/octet-stream" }),
        filename: typeof message.filename === "string" && message.filename ? message.filename : "fetched-file",
        size: Number(message.size) || job.bytes,
        sha256: typeof message.sha256 === "string" ? message.sha256 : "",
        mimeType: typeof message.mimeType === "string" && message.mimeType ? message.mimeType : "application/octet-stream",
      });
      return true;
    }
    if (!pendingClipboardJobs.has(message.id)) {
      return false;
    }
    const job = pendingClipboardJobs.get(message.id);
    if (message.type === "clipboard-result-chunk") {
      const assembled = appendResultChunk(job, message, rawData);
      if (!assembled) return true;
      message = assembled;
    }
    if (message.type !== "clipboard-result") {
      return false;
    }
    clearTimeout(job.timer);
    pendingClipboardJobs.delete(message.id);
    if (typeof message.error === "string" && message.error) {
      job.reject(new Error(message.error));
    } else {
      job.resolve(message);
    }
    return true;
  }

  function sendForegroundCheckOverSession(session, params = null) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.resolve({ supported: false, sensitive: false });
    }
    if (session.capabilitiesReceived && !session.foregroundGuardSupported) {
      return Promise.resolve({ supported: false, sensitive: false });
    }
    const id = "fg-" + randomUUID();
    return new Promise((resolve) => {
      const job = { resolve, reject: () => resolve({ supported: false, sensitive: false }), timer: 0 };
      job.timer = setTimeout(() => {
        if (pendingForegroundJobs.get(id) === job) {
          pendingForegroundJobs.delete(id);
          resolve({ supported: false, sensitive: false });
        }
      }, 1800);
      pendingForegroundJobs.set(id, job);
      try {
        const wire = { type: "foreground-check", id };
        if (Array.isArray(params?.extraKeywords) && params.extraKeywords.length) {
          wire.extraKeywords = params.extraKeywords;
        }
        if (Array.isArray(params?.allowKeywords) && params.allowKeywords.length) {
          wire.allowKeywords = params.allowKeywords;
        }
        session.control.send(JSON.stringify(wire));
      } catch {
        clearTimeout(job.timer);
        pendingForegroundJobs.delete(id);
        resolve({ supported: false, sensitive: false });
      }
    });
  }

  async function execSendFileOverSession(session, params) {
    if (!session?.id || !session?.invite) {
      throw new Error("目标设备远控会话缺少文件上传凭据");
    }
    if (session.capabilitiesReceived && session.filesSupported === false) {
      throw new Error("被控端已关闭文件传输功能");
    }
    const transferId = String(params?.transferId || "").trim();
    const filename = String(params?.filename || "").trim();
    if (!transferId || !filename) {
      throw new Error("缺少待发送文件参数");
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("send_file", {}) });

    const stagedResp = await fetch(`/api/hub/staged-file?id=${encodeURIComponent(transferId)}`, {
      method: "GET",
      headers: apiHeaders(false),
      signal: timeoutSignal(60000),
    });
    if (!stagedResp.ok) {
      let errMsg = "无法读取 Hub 暂存文件";
      try {
        const j = await stagedResp.json();
        if (j?.error) errMsg = j.error;
      } catch {
        // Ignore parse error.
      }
      throw new Error(errMsg);
    }
    const blob = await stagedResp.blob();
    const uploadHeaders = {
      "X-LanRemote-Invite": session.invite,
      "X-LanRemote-Session": session.id,
      "X-LanRemote-Filename": encodeURIComponent(filename),
      "Content-Type": "application/octet-stream",
    };
    if (session.fileStream) {
      uploadHeaders["X-LanRemote-File-Stream"] = "1";
    }
    const uploadResp = await fetch("/api/files/upload", {
      method: "POST",
      headers: uploadHeaders,
      body: blob,
      signal: timeoutSignal(85000),
    });
    let uploadData = null;
    try {
      uploadData = await uploadResp.json();
    } catch {
      uploadData = null;
    }
    if (!uploadResp.ok || typeof uploadData?.name !== "string") {
      throw new Error(uploadData?.error || `上传文件到远端失败 (HTTP ${uploadResp.status})`);
    }
    return {
      savedName: uploadData.name,
      size: Number(uploadData.size) || blob.size,
      remoteDir: "Downloads/Linzhuo",
    };
  }

  function execFetchFileOverSession(session, params) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.reject(new Error("目标设备控制通道未就绪"));
    }
    if (session.capabilitiesReceived && !session.mcpFilesSupported) {
      return Promise.reject(new Error("对方设备的邻桌版本过旧或已关闭文件传输，无法获取远端文件"));
    }
    const remotePath = String(params?.path || "").trim();
    if (!remotePath) {
      return Promise.reject(new Error("缺少远程文件路径"));
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("fetch_file", {}) });
    const id = "fetch-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = {
        resolve,
        reject,
        timer: 0,
        chunks: [],
        expectedSeq: 0,
        total: 0,
        bytes: 0,
      };
      job.timer = setTimeout(() => {
        if (pendingFetchJobs.get(id) === job) {
          pendingFetchJobs.delete(id);
          reject(new Error("等待远端文件响应超时"));
        }
      }, 20000);
      pendingFetchJobs.set(id, job);
      try {
        session.control.send(JSON.stringify({ type: "mcp-fetch-file", id, path: remotePath }));
      } catch (err) {
        clearTimeout(job.timer);
        pendingFetchJobs.delete(id);
        reject(new Error(err?.message || "发送远端文件读取请求失败"));
      }
    });
  }

  function sendHubTrustOverSession(session, payload) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.reject(new Error("目标设备当前未建立连接，请先在首页连接后再授权"));
    }
    if (session.capabilitiesReceived && !session.hubTrustSupported) {
      return Promise.reject(new Error("对方设备的邻桌版本过旧，请先更新后再一键授权"));
    }
    const id = "hub-trust-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0 };
      job.timer = setTimeout(() => {
        if (pendingHubTrustJobs.get(id) === job) {
          pendingHubTrustJobs.delete(id);
          reject(new Error("等待对方保存 AI 枢纽凭据超时，请确认对方邻桌已更新到最新版本"));
        }
      }, 7000);
      pendingHubTrustJobs.set(id, job);
      try {
        const wire = {
          type: "hub-trust",
          id,
          ...(payload?.revoke
            ? { revoke: true }
            : {
              address: String(payload?.address || ""),
              fingerprint: String(payload?.fingerprint || ""),
              token: String(payload?.token || ""),
              name: String(payload?.name || ""),
              promptSetup: Boolean(payload?.promptSetup),
            }),
        };
        session.control.send(JSON.stringify(wire));
      } catch (err) {
        clearTimeout(job.timer);
        pendingHubTrustJobs.delete(id);
        reject(new Error(err?.message || "发送 AI 枢纽凭据请求失败"));
      }
    });
  }

  function sendHubClipboardRead(session) {
    if (session.control?.readyState !== "open") {
      return Promise.reject(new Error("远程控制通道尚未就绪"));
    }
    const id = "hub-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0, resultChunk: null };
      job.timer = setTimeout(() => {
        if (pendingClipboardJobs.get(id) === job) {
          pendingClipboardJobs.delete(id);
          reject(new Error("读取远端剪贴板超时"));
        }
      }, 8000);
      pendingClipboardJobs.set(id, job);
      try {
        session.control.send(JSON.stringify({ type: "clipboard-read", id }));
      } catch (err) {
        clearTimeout(job.timer);
        pendingClipboardJobs.delete(id);
        reject(new Error(err?.message || "发送剪贴板读取请求失败"));
      }
    }).then((msg) => {
      const raw = typeof msg?.text === "string" ? msg.text : "";
      const maxLen = 256 * 1024;
      return { text: raw.length > maxLen ? raw.slice(0, maxLen) : raw };
    });
  }

  function sendHubClipboardPaste(session, text, { writeOnly = false } = {}) {
    if (session.control?.readyState !== "open") {
      return Promise.reject(new Error("远程控制通道尚未就绪"));
    }
    const str = String(text ?? "");
    const id = "hub-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0, resultChunk: null };
      job.timer = setTimeout(() => {
        if (pendingClipboardJobs.get(id) === job) {
          pendingClipboardJobs.delete(id);
          reject(new Error("写入远端剪贴板超时"));
        }
      }, 8000);
      pendingClipboardJobs.set(id, job);
      try {
        const request = { type: "clipboard-paste", id, text: str, ...(writeOnly ? { writeOnly: true } : {}) };
        const encoded = str.length > sizeLimit ? null : JSON.stringify(request);
        if (!encoded || encoder.encode(encoded).length > sizeLimit) {
          sendChunkedPaste(session.control, request);
        } else {
          session.control.send(encoded);
        }
      } catch (err) {
        clearTimeout(job.timer);
        pendingClipboardJobs.delete(id);
        reject(new Error(err?.message || "发送剪贴板写入请求失败"));
      }
    }).then(() => ({ bytes: encoder.encode(str).length, writeOnly: Boolean(writeOnly) }));
  }

  function sendReliablePos(session, type, x, y, fields = {}) {
    if (!session?.control || session.control.readyState !== "open") {
      return false;
    }
    const seq = ++session.sequence;
    session.lastControlSequence = seq;
    return sendChannel(session.control, { type, x, y, ...fields, seq });
  }

  function getCaptureVideoElement(session) {
    const visible = session === getActive() && !isRemoteHidden();
    if (visible && session.video) {
      return session.video;
    }
    ensureBackgroundMirror(session, true);
    return bgVideoMirrors.get(session.key) || session.video;
  }

  async function waitForFreshFrame(session, video, maxWaitMs = 1500) {
    if (!video) return false;
    if (video.paused && session.stream) {
      void video.play().catch(() => {});
    }
    if (typeof video.requestVideoFrameCallback === "function") {
      return await new Promise((resolve) => {
        let done = false;
        const finish = (ok) => {
          if (done) return;
          done = true;
          clearTimeout(timer);
          resolve(ok);
        };
        const timer = setTimeout(() => finish(video.readyState >= 2 && video.videoWidth > 0), maxWaitMs);
        video.requestVideoFrameCallback(() => finish(video.videoWidth > 0 && video.videoHeight > 0));
      });
    }
    const deadline = Date.now() + maxWaitMs;
    while (Date.now() < deadline) {
      if (video.readyState >= 2 && video.videoWidth > 0 && video.videoHeight > 0) {
        return true;
      }
      await sleep(50);
    }
    return video.readyState >= 2 && video.videoWidth > 0 && video.videoHeight > 0;
  }

  async function execCaptureScreen(session, params) {
    const wasPaused = Boolean(session.bgPaused || session.bgStandby);
    if (wasPaused && session.control?.readyState === "open") {
      clearTimeout(session.bgStandbyTimer);
      clearTimeout(session.bgPauseTimer);
      session.bgStandbyTimer = session.bgPauseTimer = 0;
      sendChannel(session.control, { type: "visibility", hidden: false });
      session.bgPaused = session.bgStandby = false;
    }
    const video = getCaptureVideoElement(session);
    if (wasPaused || !video || video.readyState < 2 || !video.videoWidth) {
      await waitForFreshFrame(session, video, 1500);
    }
    if (!video || !video.videoWidth || !video.videoHeight) {
      throw new Error("远程视频帧尚未就绪，请稍后重试");
    }
    const maxWidth = Number(params?.max_width) > 0 ? Number(params.max_width) : 1280;
    const crop = params?.region ? resolveCaptureRegion(params.region, video.videoWidth, video.videoHeight) : null;
    if (params?.region && !crop) {
      throw new Error("无效的局部截图区域 region 参数");
    }
    const srcX = crop ? crop.x : 0;
    const srcY = crop ? crop.y : 0;
    const srcW = crop ? crop.width : video.videoWidth;
    const srcH = crop ? crop.height : video.videoHeight;

    const size = computeCaptureSize(srcW, srcH, maxWidth);
    if (!size) {
      throw new Error("无法计算截图尺寸");
    }
    const format = String(params?.format || "jpeg").toLowerCase() === "png" ? "png" : "jpeg";
    const mime = format === "png" ? "image/png" : "image/jpeg";
    const canvas = document.createElement("canvas");
    canvas.width = size.width;
    canvas.height = size.height;
    const ctx = canvas.getContext("2d");
    if (!ctx) {
      throw new Error("浏览器 Canvas 上下文不可用");
    }
    ctx.drawImage(video, srcX, srcY, srcW, srcH, 0, 0, size.width, size.height);
    const dataUrl = format === "png" ? canvas.toDataURL(mime) : canvas.toDataURL(mime, 0.85);
    const comma = dataUrl.indexOf(",");
    const imageBase64 = comma >= 0 ? dataUrl.slice(comma + 1) : "";
    return {
      mime,
      imageBase64,
      width: size.width,
      height: size.height,
      frameWidth: video.videoWidth,
      frameHeight: video.videoHeight,
      ...(crop ? { crop } : {}),
    };
  }

  async function execWaitForChange(session, params) {
    const timeoutMs = Math.max(200, Math.min(30000, Number(params?.timeout_ms) || 5000));
    const pollMs = Math.max(80, Math.min(1000, Number(params?.poll_interval_ms) || 200));
    const threshold = Math.max(0.002, Math.min(0.5, Number(params?.threshold) || 0.015));

    const video = getCaptureVideoElement(session);
    if (!video || video.readyState < 2 || !video.videoWidth) {
      await waitForFreshFrame(session, video, 1500);
    }
    if (!video || !video.videoWidth || !video.videoHeight) {
      throw new Error("远程视频帧尚未就绪，请稍后重试");
    }
    const crop = params?.region ? resolveCaptureRegion(params.region, video.videoWidth, video.videoHeight) : null;
    if (params?.region && !crop) {
      throw new Error("无效的等待监测区域 region 参数");
    }
    const srcX = crop ? crop.x : 0;
    const srcY = crop ? crop.y : 0;
    const srcW = crop ? crop.width : video.videoWidth;
    const srcH = crop ? crop.height : video.videoHeight;

    const sampleW = 160;
    const sampleH = Math.max(16, Math.min(160, Math.round((srcH / Math.max(1, srcW)) * sampleW)));
    const sampleCanvas = document.createElement("canvas");
    sampleCanvas.width = sampleW;
    sampleCanvas.height = sampleH;
    const sampleCtx = sampleCanvas.getContext("2d", { willReadFrequently: true });
    if (!sampleCtx) {
      throw new Error("浏览器 Canvas 上下文不可用");
    }
    const samplePixels = () => {
      sampleCtx.drawImage(video, srcX, srcY, srcW, srcH, 0, 0, sampleW, sampleH);
      return new Uint8ClampedArray(sampleCtx.getImageData(0, 0, sampleW, sampleH).data);
    };

    const startedAt = Date.now();
    const baseline = samplePixels();
    let changed = false;
    let diffRatio = 0;

    while (Date.now() - startedAt < timeoutMs) {
      await sleep(Math.min(pollMs, Math.max(50, timeoutMs - (Date.now() - startedAt))));
      if (!getSessions().has(session.key)) {
        throw new Error("目标设备远控会话已断开");
      }
      const current = samplePixels();
      diffRatio = computeFrameDiffRatio(baseline, current);
      if (diffRatio >= threshold) {
        changed = true;
        break;
      }
    }

    const captured = await execCaptureScreen(session, {
      max_width: params?.max_width,
      format: params?.format,
      ...(params?.region ? { region: params.region } : {}),
    });
    return {
      ...captured,
      changed,
      elapsedMs: Date.now() - startedAt,
      diffRatio: Number(diffRatio.toFixed(4)),
    };
  }

  function waitDisplayMessage(session, wantType, timeoutMs = 4000) {
    return new Promise((resolve, reject) => {
      let set = pendingDisplayWaiters.get(session.key);
      if (!set) {
        set = new Set();
        pendingDisplayWaiters.set(session.key, set);
      }
      const entry = { wantType, resolve, timer: 0 };
      entry.timer = setTimeout(() => {
        set.delete(entry);
        if (set.size === 0) pendingDisplayWaiters.delete(session.key);
        reject(new Error("等待显示器列表响应超时"));
      }, timeoutMs);
      set.add(entry);
    });
  }

  async function execListDisplays(session) {
    if (!session?.control || session.control.readyState !== "open") {
      throw new Error("目标设备控制通道未就绪");
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("list_displays", {}) });
    const waiter = waitDisplayMessage(session, "displays", 3500).catch(() => null);
    sendChannel(session.control, { type: "display-list" });
    const msg = await waiter;
    if (msg && Array.isArray(msg.displays)) {
      return {
        active: msg.active || "",
        canSwitchDisplay: Boolean(msg.canSwitchDisplay && msg.displays.length > 1),
        displays: msg.displays,
      };
    }
    if (session.displays && Array.isArray(session.displays.displays)) {
      return {
        active: session.displays.active || "",
        canSwitchDisplay: Boolean(session.displays.canSwitchDisplay),
        displays: session.displays.displays,
      };
    }
    throw new Error("被控端未返回显示器信息或版本过旧");
  }

  async function execSwitchDisplay(session, params) {
    if (!session?.control || session.control.readyState !== "open") {
      throw new Error("目标设备控制通道未就绪");
    }
    const displayId = String(params?.display || "").trim();
    if (!displayId) {
      throw new Error("switch_display 需要提供 display ID");
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("switch_display", {}) });
    const resWaiter = waitDisplayMessage(session, "display-result", 5000);
    const listWaiter = waitDisplayMessage(session, "displays", 5000).catch(() => null);
    sendChannel(session.control, { type: "display-set", display: displayId });
    const res = await resWaiter;
    if (!res?.ok) {
      throw new Error(typeof res?.message === "string" && res.message ? res.message : "切换显示器失败");
    }
    const updated = await listWaiter;
    const video = getCaptureVideoElement(session);
    await waitForFreshFrame(session, video, 1500);
    return {
      ok: true,
      display: res.display || displayId,
      message: res.message || "",
      active: updated?.active || res.display || displayId,
      displays: Array.isArray(updated?.displays) ? updated.displays : (session.displays?.displays || []),
    };
  }

  function execListWindows(session, params) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.reject(new Error("目标设备控制通道未就绪"));
    }
    if (session.capabilitiesReceived && !session.mcpWindowsSupported) {
      return Promise.reject(new Error("对方设备的邻桌版本过旧或不支持窗口列表查询"));
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("list_windows", {}) });
    const id = "win-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0 };
      job.timer = setTimeout(() => {
        if (pendingWindowsJobs.get(id) === job) {
          pendingWindowsJobs.delete(id);
          reject(new Error("查询远端窗口列表超时"));
        }
      }, 6000);
      pendingWindowsJobs.set(id, job);
      try {
        const wire = { type: "mcp-list-windows", id };
        if (Array.isArray(params?.extraKeywords) && params.extraKeywords.length) wire.extraKeywords = params.extraKeywords;
        if (Array.isArray(params?.allowKeywords) && params.allowKeywords.length) wire.allowKeywords = params.allowKeywords;
        session.control.send(JSON.stringify(wire));
      } catch (err) {
        clearTimeout(job.timer);
        pendingWindowsJobs.delete(id);
        reject(new Error(err?.message || "发送窗口列表请求失败"));
      }
    }).then((msg) => ({
      windows: Array.isArray(msg?.windows) ? msg.windows : [],
    }));
  }

  function execFocusWindow(session, params) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.reject(new Error("目标设备控制通道未就绪"));
    }
    if (session.inputSupported === false) {
      return Promise.reject(new Error("被控端当前限制为仅观看，无法切换窗口"));
    }
    if (session.capabilitiesReceived && !session.mcpWindowsSupported) {
      return Promise.reject(new Error("对方设备的邻桌版本过旧或不支持窗口切换"));
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("focus_window", {}) });
    const id = "fwin-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0 };
      job.timer = setTimeout(() => {
        if (pendingWindowsJobs.get(id) === job) {
          pendingWindowsJobs.delete(id);
          reject(new Error("切换远端窗口超时"));
        }
      }, 6000);
      pendingWindowsJobs.set(id, job);
      try {
        const wire = {
          type: "mcp-focus-window",
          id,
          ...(params?.windowId ? { windowId: String(params.windowId) } : {}),
          ...(params?.app ? { app: String(params.app) } : {}),
          ...(params?.titleContains ? { titleContains: String(params.titleContains) } : {}),
        };
        if (Array.isArray(params?.extraKeywords) && params.extraKeywords.length) wire.extraKeywords = params.extraKeywords;
        if (Array.isArray(params?.allowKeywords) && params.allowKeywords.length) wire.allowKeywords = params.allowKeywords;
        session.control.send(JSON.stringify(wire));
      } catch (err) {
        clearTimeout(job.timer);
        pendingWindowsJobs.delete(id);
        reject(new Error(err?.message || "发送切换窗口请求失败"));
      }
    }).then((msg) => ({
      window: msg?.window || null,
    }));
  }

  function execListFiles(session, params) {
    if (!session?.control || session.control.readyState !== "open") {
      return Promise.reject(new Error("目标设备控制通道未就绪"));
    }
    if (session.capabilitiesReceived && !session.mcpFilesSupported) {
      return Promise.reject(new Error("对方设备的邻桌版本过旧或已关闭文件传输，无法列举远端目录"));
    }
    showVisualOverlay(session, { label: formatOverlayActionLabel("list_files", {}) });
    const id = "ls-" + randomUUID();
    return new Promise((resolve, reject) => {
      const job = { resolve, reject, timer: 0 };
      job.timer = setTimeout(() => {
        if (pendingListFilesJobs.get(id) === job) {
          pendingListFilesJobs.delete(id);
          reject(new Error("查询远端目录超时"));
        }
      }, 8000);
      pendingListFilesJobs.set(id, job);
      try {
        session.control.send(JSON.stringify({
          type: "mcp-list-files",
          id,
          dir: typeof params?.dir === "string" ? params.dir : "",
          limit: Number(params?.limit) || 100,
        }));
      } catch (err) {
        clearTimeout(job.timer);
        pendingListFilesJobs.delete(id);
        reject(new Error(err?.message || "发送目录查询请求失败"));
      }
    });
  }

  function jitterMs(base, spread) {
    return Math.max(8, Math.round(base + (Math.random() - 0.5) * 2 * spread));
  }

  async function smoothGlideTo(session, targetX, targetY, { label = "", minSteps = 8, maxSteps = 26 } = {}) {
    const from = session.aiPointerPos || { x: 0.5, y: 0.5 };
    const curveSign = Math.random() < 0.5 ? -1 : 1;
    const points = buildSmoothPointerPath(from, { x: targetX, y: targetY }, { minSteps, maxSteps, curveSign });
    for (let i = 0; i < points.length; i++) {
      if (!getSessions().has(session.key) || session.control?.readyState !== "open") {
        throw new Error("目标设备控制通道已断开");
      }
      if (!isAIRunningOnSession(session)) {
        throw new Error("AI 控制已暂停或终止");
      }
      const pt = points[i];
      sendReliablePos(session, "move", pt.x, pt.y);
      session.aiPointerPos = { x: pt.x, y: pt.y };
      showVisualOverlay(session, { normX: pt.x, normY: pt.y, label: i === points.length - 1 ? label : "" });
      if (i < points.length - 1) {
        await sleep(jitterMs(13, 3));
      }
    }
  }

  async function execMouseAction(session, params) {
    if (session.inputSupported === false) {
      throw new Error("被控端当前限制为仅观看，无法执行鼠标操作");
    }
    const op = String(params?.op || "click").toLowerCase();
    const video = getCaptureVideoElement(session);
    const vw = video?.videoWidth || session.video?.videoWidth || 0;
    const vh = video?.videoHeight || session.video?.videoHeight || 0;

    if (op === "scroll") {
      const hasCoords = params?.x !== undefined && params?.y !== undefined;
      const mapped = hasCoords ? mapPointerCoordinates(params, vw, vh) : { x: 0.5, y: 0.5, pixelX: Math.round(vw / 2), pixelY: Math.round(vh / 2) };
      if (!mapped) throw new Error("无效的滚动坐标");
      const deltaX = Number(params?.deltaX) || 0;
      const deltaY = Number(params?.deltaY) || 0;
      if (hasCoords) {
        await smoothGlideTo(session, mapped.x, mapped.y, { minSteps: 6, maxSteps: 18 });
        await sleep(jitterMs(30, 10));
      }
      if (session.positionedWheel) {
        sendReliablePos(session, "wheel", mapped.x, mapped.y, { deltaX, deltaY });
      } else {
        sendReliablePos(session, "move", mapped.x, mapped.y);
        sendChannel(session.control, { type: "wheel", deltaX, deltaY });
      }
      session.aiPointerPos = { x: mapped.x, y: mapped.y };
      showVisualOverlay(session, {
        normX: mapped.x,
        normY: mapped.y,
        rippleKind: "scroll",
        label: formatOverlayActionLabel("mouse_action", { op: "scroll" }),
      });
      return { summary: `scroll (${Math.round(deltaX)}, ${Math.round(deltaY)})` };
    }

    const mapped = mapPointerCoordinates(params, vw, vh);
    if (!mapped) {
      throw new Error("无效的鼠标坐标参数");
    }
    const label = formatOverlayActionLabel("mouse_action", { op, pixelX: mapped.pixelX, pixelY: mapped.pixelY });
    const clickButton = normalizeMouseButton(params?.button, op === "right_click" ? 2 : 0);
    switch (op) {
      case "move":
        await smoothGlideTo(session, mapped.x, mapped.y, { label });
        return { summary: `move (${mapped.pixelX}, ${mapped.pixelY})` };
      case "click":
        await smoothGlideTo(session, mapped.x, mapped.y, { label });
        await sleep(jitterMs(45, 15));
        if (!isAIRunningOnSession(session)) throw new Error("AI 控制已暂停或终止");
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: true });
        await sleep(jitterMs(58, 16));
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: false });
        showVisualOverlay(session, { normX: mapped.x, normY: mapped.y, rippleKind: clickButton === 2 ? "right_click" : "click", label });
        return { summary: `click btn=${clickButton} (${mapped.pixelX}, ${mapped.pixelY})` };
      case "double_click":
        await smoothGlideTo(session, mapped.x, mapped.y, { label });
        await sleep(jitterMs(45, 15));
        if (!isAIRunningOnSession(session)) throw new Error("AI 控制已暂停或终止");
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: true });
        await sleep(jitterMs(46, 12));
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: false });
        await sleep(jitterMs(85, 18));
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: true });
        await sleep(jitterMs(46, 12));
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: false });
        showVisualOverlay(session, { normX: mapped.x, normY: mapped.y, rippleKind: "double_click", label });
        return { summary: `double_click btn=${clickButton} (${mapped.pixelX}, ${mapped.pixelY})` };
      case "right_click":
        await smoothGlideTo(session, mapped.x, mapped.y, { label });
        await sleep(jitterMs(45, 15));
        if (!isAIRunningOnSession(session)) throw new Error("AI 控制已暂停或终止");
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: 2, down: true });
        await sleep(jitterMs(58, 16));
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: 2, down: false });
        showVisualOverlay(session, { normX: mapped.x, normY: mapped.y, rippleKind: "right_click", label });
        return { summary: `right_click (${mapped.pixelX}, ${mapped.pixelY})` };
      case "drag": {
        if (mapped.toX === undefined || mapped.toY === undefined) {
          throw new Error("drag 操作需要提供 toX 和 toY");
        }
        await smoothGlideTo(session, mapped.x, mapped.y, { label });
        await sleep(jitterMs(45, 15));
        if (!isAIRunningOnSession(session)) throw new Error("AI 控制已暂停或终止");
        sendReliablePos(session, "button", mapped.x, mapped.y, { button: clickButton, down: true });
        showVisualOverlay(session, { normX: mapped.x, normY: mapped.y, rippleKind: "click", label });
        await sleep(jitterMs(40, 10));
        try {
          await smoothGlideTo(session, mapped.toX, mapped.toY, { label, minSteps: 10, maxSteps: 28 });
          await sleep(jitterMs(35, 10));
        } finally {
          sendReliablePos(session, "button", mapped.toX, mapped.toY, { button: clickButton, down: false });
        }
        showVisualOverlay(session, { normX: mapped.toX, normY: mapped.toY, rippleKind: "click", label });
        return { summary: `drag btn=${clickButton} (${mapped.pixelX}, ${mapped.pixelY})->(${mapped.toPixelX}, ${mapped.toPixelY})` };
      }
      default:
        throw new Error(`不支持的鼠标操作: ${op}`);
    }
  }

  async function execKeyboardAction(session, params) {
    if (session.inputSupported === false) {
      throw new Error("被控端当前限制为仅观看，无法执行键盘操作");
    }
    const op = String(params?.op || "").toLowerCase();
    if (op === "type_text") {
      const text = String(params?.text ?? "");
      const charCount = [...text].length;
      if (!text) return { summary: "type_text (0 chars)" };
      showVisualOverlay(session, { label: formatOverlayActionLabel("keyboard_action", { op: "type_text", text }) });
      if (params?.useClipboard === true || needsClipboardPasteForText(text)) {
        if (!session.clipboardSupported) {
          throw new Error("被控端不支持剪贴板粘贴，无法输入非 ASCII/Unicode 文本");
        }
        await sendHubClipboardPaste(session, text, { writeOnly: false });
        return { summary: `type_text (${charCount} chars, clipboard)` };
      }
      const steps = buildTypeKeySteps(text);
      for (const step of steps) {
        if (step.shift) sendChannel(session.control, { type: "key", code: "ShiftLeft", down: true });
        sendChannel(session.control, { type: "key", code: step.code, down: true });
        await sleep(10);
        sendChannel(session.control, { type: "key", code: step.code, down: false });
        if (step.shift) sendChannel(session.control, { type: "key", code: "ShiftLeft", down: false });
        await sleep(8);
      }
      return { summary: `type_text (${charCount} chars)` };
    }
    if (op === "press_key") {
      const rawKey = String(params?.key || "");
      const spec = resolveKeySpec(rawKey);
      if (!spec) throw new Error(`无法识别的按键: ${rawKey}`);
      showVisualOverlay(session, { label: formatOverlayActionLabel("keyboard_action", { op: "press_key", key: rawKey }) });
      if (spec.shift) sendChannel(session.control, { type: "key", code: "ShiftLeft", down: true });
      try {
        sendChannel(session.control, { type: "key", code: spec.code, down: true });
        await sleep(20);
        sendChannel(session.control, { type: "key", code: spec.code, down: false });
      } finally {
        if (spec.shift) sendChannel(session.control, { type: "key", code: "ShiftLeft", down: false });
      }
      return { summary: `press_key ${spec.code}` };
    }
    if (op === "hotkey") {
      const rawKeys = Array.isArray(params?.keys) ? params.keys : [];
      if (!rawKeys.length || rawKeys.length > 6) {
        throw new Error("hotkey 需要提供 1 到 6 个有效按键");
      }
      const specs = rawKeys.map((k) => resolveKeySpec(String(k || "")));
      if (specs.some((s) => !s)) {
        throw new Error("hotkey 包含无法识别的按键");
      }
      showVisualOverlay(session, { label: formatOverlayActionLabel("keyboard_action", { op: "hotkey", keys: rawKeys }) });
      const pressed = [];
      try {
        for (const spec of specs) {
          sendChannel(session.control, { type: "key", code: spec.code, down: true });
          pressed.push(spec.code);
          await sleep(12);
        }
        await sleep(25);
      } finally {
        for (let i = pressed.length - 1; i >= 0; i--) {
          sendChannel(session.control, { type: "key", code: pressed[i], down: false });
        }
      }
      return { summary: `hotkey ${specs.map((s) => s.code).join("+")}` };
    }
    throw new Error(`不支持的键盘操作: ${op}`);
  }

  function enqueueForDevice(key, fn) {
    const prev = deviceQueues.get(key) || Promise.resolve();
    const next = prev.catch(() => {}).then(fn);
    deviceQueues.set(key, next);
    void next.finally(() => {
      if (deviceQueues.get(key) === next) {
        deviceQueues.delete(key);
      }
    });
    return next;
  }

  async function waitSessionReady(session, timeoutMs = 20000) {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (!getSessions().has(session.key)) {
        throw new Error("目标设备连接已断开");
      }
      ensureBackgroundMirror(session, true);
      const mirror = bgVideoMirrors.get(session.key);
      if (mirror && mirror.videoWidth > 0 && mirror.videoHeight > 0 && !session.hasFrame) {
        session.hasFrame = true;
      }
      if (session.control?.readyState === "open" && (session.hasFrame || (mirror && mirror.videoWidth > 0))) {
        return true;
      }
      await sleep(120);
    }
    if (session.control?.readyState === "open") {
      return true;
    }
    throw new Error("等待目标设备远控通道就绪超时");
  }

  async function handleConnectEvent(ev) {
    try {
      let session = findSessionForTarget(ev.device);
      if (session) {
        // Reuse existing live session without switching tabs or kicking the user off.
        if (session.bgPaused || session.bgStandby) {
          clearTimeout(session.bgStandbyTimer);
          clearTimeout(session.bgPauseTimer);
          session.bgStandbyTimer = session.bgPauseTimer = 0;
          sendChannel(session.control, { type: "visibility", hidden: false });
          session.bgPaused = session.bgStandby = false;
        }
        ensureBackgroundMirror(session, true);
        await waitForFreshFrame(session, getCaptureVideoElement(session), 1500);
        await waitSessionReady(session, 8000);
      } else {
        session = await connectBackground(ev.device);
        if (!session) {
          throw new Error("无法在后台建立与目标设备的远控连接");
        }
        ensureBackgroundMirror(session, true);
        await waitSessionReady(session, 24000);
      }
      reportStateNow();
      await postReply(ev.reqId, true, {
        viewerKey: session.key,
        deviceName: session.name,
        os: session.hostOS || "",
        address: session.address || session.endpoint || "",
        activeTab: session === getActive(),
        capabilities: {
          clipboard: session.clipboardSupported === true,
          clipboardWriteOnly: session.clipboardWriteOnlySupported === true,
          input: session.inputSupported !== false,
          foregroundGuard: session.foregroundGuardSupported === true,
          mcpFiles: session.mcpFilesSupported === true,
          mcpFileStream: session.mcpFileStreamSupported === true,
          mcpWindows: session.mcpWindowsSupported === true,
          multiDisplay: session.multiDisplaySupported === true,
        },
      });
    } catch (err) {
      await postReply(ev.reqId, false, null, err instanceof Error ? err.message : String(err || "连接目标设备失败"));
    }
  }

  async function handleDisconnectEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (session) {
      if (session.control?.readyState === "open") {
        sendChannel(session.control, { type: "release" });
      }
      const sid = shortDeviceId(session.deviceId, session.fingerprint, session.key).toLowerCase();
      delegations.delete(sid);
      ensureBackgroundMirror(session, false);
      syncVisibility();
      renderTabs();
      renderBanner();
    }
    await postReply(ev.reqId, true, {});
  }

  async function handleCommandEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (!session) {
      await postReply(ev.reqId, false, null, "目标设备尚未在 Host 上建立远控会话");
      return;
    }
    await enqueueForDevice(session.key, async () => {
      try {
        if (!getSessions().has(session.key) || session.control?.readyState !== "open") {
          throw new Error("目标设备控制通道未就绪");
        }
        let data;
        switch (ev.action) {
          case "capture_screen":
            data = await execCaptureScreen(session, ev.params || {});
            break;
          case "wait_for_change":
            data = await execWaitForChange(session, ev.params || {});
            break;
          case "mouse_action":
            data = await execMouseAction(session, ev.params || {});
            break;
          case "keyboard_action":
            data = await execKeyboardAction(session, ev.params || {});
            break;
          case "clipboard_read":
            showVisualOverlay(session, { label: formatOverlayActionLabel("clipboard_read", {}) });
            data = await sendHubClipboardRead(session);
            break;
          case "clipboard_write":
            showVisualOverlay(session, { label: formatOverlayActionLabel("clipboard_write", {}) });
            data = await sendHubClipboardPaste(session, ev.params?.text ?? "", { writeOnly: ev.params?.paste === false });
            break;
          case "list_displays":
            data = await execListDisplays(session);
            break;
          case "switch_display":
            data = await execSwitchDisplay(session, ev.params || {});
            break;
          case "list_windows":
            data = await execListWindows(session, ev.params || {});
            break;
          case "focus_window":
            data = await execFocusWindow(session, ev.params || {});
            break;
          case "list_files":
            data = await execListFiles(session, ev.params || {});
            break;
          default:
            throw new Error(`不支持的命令: ${ev.action}`);
        }
        await postReply(ev.reqId, true, data);
      } catch (err) {
        await postReply(ev.reqId, false, null, err instanceof Error ? err.message : String(err || "执行命令失败"));
      }
    });
  }

  async function handleHubTrustEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (!session) {
      await postReply(ev.reqId, false, null, "目标设备当前未建立连接，请先在首页连接后再授权");
      return;
    }
    try {
      const res = await sendHubTrustOverSession(session, ev.params || {});
      await postReply(ev.reqId, true, {
        revoked: Boolean(res?.revoked),
        fingerprint: String(res?.fingerprint || ""),
      });
    } catch (err) {
      await postReply(ev.reqId, false, null, err instanceof Error ? err.message : String(err || "同步 AI 枢纽凭据失败"));
    }
  }

  async function handleForegroundCheckEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (!session) {
      await postReply(ev.reqId, true, { supported: false, sensitive: false });
      return;
    }
    try {
      const res = await sendForegroundCheckOverSession(session, ev.params || null);
      await postReply(ev.reqId, true, res);
    } catch {
      await postReply(ev.reqId, true, { supported: false, sensitive: false });
    }
  }

  async function handleSendFileEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (!session) {
      await postReply(ev.reqId, false, null, "目标设备尚未在 Host 上建立远控会话");
      return;
    }
    try {
      const data = await execSendFileOverSession(session, ev.params || {});
      await postReply(ev.reqId, true, data);
    } catch (err) {
      await postReply(ev.reqId, false, null, err instanceof Error ? err.message : String(err || "发送文件失败"));
    }
  }

  async function handleFetchFileEvent(ev) {
    const session = findSessionForTarget(ev.device);
    if (!session) {
      await postReply(ev.reqId, false, null, "目标设备尚未在 Host 上建立远控会话");
      return;
    }
    if (session.mcpFileStreamSupported && session.invite && session.id) {
      showVisualOverlay(session, { label: formatOverlayActionLabel("fetch_file", {}) });
      await postReply(ev.reqId, true, {
        stream: true,
        invite: session.invite,
        sessionId: session.id,
      });
      return;
    }
    try {
      const fetched = await execFetchFileOverSession(session, ev.params || {});
      const headers = {
        ...apiHeaders(false),
        "Content-Type": "application/octet-stream",
        "X-Hub-Req-Id": ev.reqId,
        "X-Hub-Filename": encodeURIComponent(fetched.filename),
        "X-Hub-Mime-Type": fetched.mimeType || "application/octet-stream",
        ...(fetched.sha256 ? { "X-Hub-Sha256": fetched.sha256 } : {}),
      };
      const resp = await fetch("/api/hub/reply-file", {
        method: "POST",
        headers,
        body: fetched.blob,
        signal: timeoutSignal(85000),
      });
      if (!resp.ok) {
        let errMsg = `回传远端文件失败 (HTTP ${resp.status})`;
        try {
          const j = await resp.json();
          if (j?.error) errMsg = j.error;
        } catch {
          // Ignore parse error.
        }
        await postReply(ev.reqId, false, null, errMsg);
      }
    } catch (err) {
      await postReply(ev.reqId, false, null, err instanceof Error ? err.message : String(err || "获取远端文件失败"));
    }
  }

  function handleSSEEvent(ev) {
    if (!ev || typeof ev !== "object") return;
    switch (ev.type) {
      case "delegations":
        applyDelegationsSnapshot(ev.sessions || []);
        break;
      case "release": {
        const session = findSessionForTarget(ev.device);
        if (session?.control?.readyState === "open") {
          sendChannel(session.control, { type: "release" });
        }
        if (session && session === getActive()) {
          clearOverlay();
        }
        break;
      }
      case "connect":
        void handleConnectEvent(ev);
        break;
      case "disconnect":
        void handleDisconnectEvent(ev);
        break;
      case "command":
        void handleCommandEvent(ev);
        break;
      case "foreground-check":
        void handleForegroundCheckEvent(ev);
        break;
      case "send-file":
        void handleSendFileEvent(ev);
        break;
      case "fetch-file":
        void handleFetchFileEvent(ev);
        break;
      case "hub-trust":
        void handleHubTrustEvent(ev);
        break;
      case "setup-prompt":
        if (ev.setupPrompt) {
          window.dispatchEvent(new CustomEvent("linzhuo:hub-setup-prompt", { detail: ev.setupPrompt }));
        }
        break;
    }
  }

  function buildStatePayload() {
    const resolveGroup = (...ids) => {
      if (typeof getDeviceGroup !== "function") return "";
      for (const candidate of ids) {
        if (typeof candidate !== "string" || !candidate.trim()) continue;
        const g = getDeviceGroup(candidate);
        if (typeof g === "string" && g.trim()) return g.trim();
      }
      return "";
    };
    const activeSession = getActive();
    const sessionsList = [];
    for (const s of getSessions().values()) {
      sessionsList.push({
        key: s.key,
        deviceId: s.deviceId || "",
        fingerprint: s.fingerprint || "",
        name: s.name || "",
        rawName: s.rawName || s.name || "",
        os: s.hostOS || "",
        address: s.address || s.endpoint || "",
        group: resolveGroup(s.deviceId, s.fingerprint, s.key),
        connected: s.peer?.connectionState === "connected" || s.setupStage === "ready" || s.control?.readyState === "open",
        hasFrame: Boolean(s.hasFrame),
        activeTab: s === activeSession && !isRemoteHidden(),
        inputSupported: s.inputSupported !== false,
        clipboardSupported: s.clipboardSupported === true,
        clipboardWriteOnlySupported: s.clipboardWriteOnlySupported === true,
        foregroundGuardSupported: s.foregroundGuardSupported === true,
        mcpFilesSupported: s.mcpFilesSupported === true,
        mcpFileStreamSupported: s.mcpFileStreamSupported === true,
        mcpWindowsSupported: s.mcpWindowsSupported === true,
        multiDisplaySupported: s.multiDisplaySupported === true,
      });
    }
    const devicesList = (getDevices() || []).map((d) => ({
      id: d.id || "",
      name: d.displayName || d.name || "",
      rawName: d.name || "",
      os: d.os || "",
      address: d.address || "",
      group: resolveGroup(d.id),
      paired: Boolean(d.paired),
    }));
    const groups = typeof getKnownGroups === "function"
      ? (getKnownGroups() || []).filter((g) => typeof g === "string" && g.trim()).map((g) => g.trim())
      : [];
    return { sessions: sessionsList, devices: devicesList, groups };
  }

  async function reportStateNow() {
    clearTimeout(stateReportTimer);
    stateReportTimer = 0;
    if (!authKey || stopped) return;
    try {
      await fetch("/api/hub/state", {
        method: "POST",
        headers: apiHeaders(true),
        signal: timeoutSignal(4000),
        body: JSON.stringify(buildStatePayload()),
      });
    } catch {
      // Ignore transient loopback errors during startup/shutdown.
    }
  }

  function scheduleReportState() {
    if (!authKey || stopped) return;
    clearTimeout(stateReportTimer);
    stateReportTimer = setTimeout(() => void reportStateNow(), 120);
  }

  async function runEventStream(attempt = 0) {
    if (!authKey || stopped) return;
    const controller = new AbortController();
    sseAbort = controller;
    try {
      const response = await fetch("/api/hub/events", {
        method: "GET",
        headers: { ...apiHeaders(false), Accept: "text/event-stream" },
        signal: controller.signal,
      });
      if (!response.ok || !response.body) {
        throw new Error(`SSE HTTP ${response.status}`);
      }
      attempt = 0;
      void reportStateNow();
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buf = "";
      while (!stopped) {
        const chunk = await reader.read();
        if (chunk.done) break;
        buf += decoder.decode(chunk.value, { stream: true });
        let boundary;
        while ((boundary = buf.indexOf("\n\n")) !== -1) {
          const block = buf.slice(0, boundary);
          buf = buf.slice(boundary + 2);
          const dataLines = [];
          for (const rawLine of block.split(/\r?\n/)) {
            if (rawLine.startsWith("data:")) {
              dataLines.push(rawLine.slice(5).trimStart());
            }
          }
          if (dataLines.length > 0) {
            try {
              handleSSEEvent(JSON.parse(dataLines.join("\n")));
            } catch {
              // Ignore malformed SSE payload.
            }
          }
        }
      }
    } catch (err) {
      if (stopped || controller.signal.aborted) return;
      logClient("hub", `SSE reconnecting: ${err?.message || err}`, "", "info");
    } finally {
      if (sseAbort === controller) sseAbort = null;
    }
    if (!stopped) {
      const backoff = Math.min(8000, 1000 * Math.pow(1.6, Math.min(attempt, 6)));
      sseReconnectTimer = setTimeout(() => void runEventStream(attempt + 1), backoff);
    }
  }

  pauseBtn?.addEventListener("click", (event) => {
    event.stopPropagation();
    const deleg = getDelegation(getActive());
    if (deleg) {
      void intervene(deleg.deviceId, "pause", "机主手动暂停 AI");
      showToast("已暂停 AI 并接管控制，处理完可点击「继续 AI」", false, 4000);
      if (document.hasFocus()) {
        captureInput({ deferCursorHide: true });
      }
    }
  });

  resumeBtn?.addEventListener("click", (event) => {
    event.stopPropagation();
    const deleg = getDelegation(getActive());
    if (deleg) {
      releaseInput();
      void intervene(deleg.deviceId, "resume", "");
      showToast("已恢复 AI 委派操控");
    }
  });

  terminateBtn?.addEventListener("click", (event) => {
    event.stopPropagation();
    const deleg = getDelegation(getActive());
    if (deleg) {
      void intervene(deleg.deviceId, "terminate", "机主手动终止 AI 委派");
      showToast("已终止该设备的 AI 委派");
    }
  });

  window.addEventListener("linzhuo:hub-focus-device", (event) => {
    const targetId = event?.detail?.deviceId;
    if (!targetId) return;
    const session = findSessionForTarget({ id: targetId });
    if (session) {
      const backdrop = document.querySelector("#settings-backdrop");
      if (backdrop && !backdrop.hidden) {
        document.querySelector("#close-settings")?.click();
      }
      activateSession(session);
    }
  });

  window.addEventListener("pagehide", () => {
    stopped = true;
    clearTimeout(sseReconnectTimer);
    clearTimeout(stateReportTimer);
    sseAbort?.abort();
    for (const job of pendingHubTrustJobs.values()) {
      clearTimeout(job.timer);
      job.reject(new Error("页面正在关闭"));
    }
    pendingHubTrustJobs.clear();
    for (const job of pendingForegroundJobs.values()) {
      clearTimeout(job.timer);
      job.resolve({ supported: false, sensitive: false });
    }
    pendingForegroundJobs.clear();
    for (const job of pendingFetchJobs.values()) {
      clearTimeout(job.timer);
      job.reject(new Error("页面正在关闭"));
    }
    pendingFetchJobs.clear();
    for (const job of pendingListFilesJobs.values()) {
      clearTimeout(job.timer);
      job.reject(new Error("页面正在关闭"));
    }
    pendingListFilesJobs.clear();
    for (const job of pendingWindowsJobs.values()) {
      clearTimeout(job.timer);
      job.reject(new Error("页面正在关闭"));
    }
    pendingWindowsJobs.clear();
    for (const set of pendingDisplayWaiters.values()) {
      for (const w of set) clearTimeout(w.timer);
    }
    pendingDisplayWaiters.clear();
    for (const mirror of bgVideoMirrors.values()) {
      mirror.srcObject = null;
      mirror.remove();
    }
    bgVideoMirrors.clear();
  });

  if (authKey) {
    void runEventStream(0);
  }

  return {
    getDelegation,
    isSessionDelegated,
    isAIRunningOnSession,
    shouldAllowBackgroundPause: (session) => shouldAllowBackgroundPause(session, delegations),
    handleCanvasPointerDown,
    handleWindowKeyDown,
    handleControlMessage,
    onSessionsChanged: () => {
      syncBackgroundMirrors();
      renderBanner();
      scheduleReportState();
    },
    onActiveChanged: () => {
      doubleEsc.reset();
      clearOverlay();
      syncBackgroundMirrors();
      renderBanner();
      scheduleReportState();
    },
    onDevicesChanged: () => {
      scheduleReportState();
    },
    renderBanner,
    intervene,
  };
}
