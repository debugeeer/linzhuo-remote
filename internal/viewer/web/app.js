import { getDeviceGroup, getKnownGroups, qualityForDevice } from "./device-library.js";
import { streamHealth } from "./stream-health.js";
import { hasOwn, timeoutSignal } from "./compat.js";
import { AndroidTouch } from "./android-touch.js";
import {
  connectionProblem, manualReconnectTarget, offerManualReconnect, pairingEndpoint, pairingFingerprint,
  reconnectDevice, retryUpdateReconnect, startRecovery, stopRecovery, updateReconnectAttempt, waitForIce,
} from "./connection-status.js";
import { displayDeviceName, onAliasesChange } from "./aliases.js";
import {
  connectDiscoveredDevice, desktopKey, initializeDesktop, reconnectNearby,
  rememberOwnerLink, setViewerActive, syncVideoCodecSettings,
} from "./host.js";
import { logClient } from "./logs.js";
import {
  attachClipboard, clipboardFocusGained, clipboardFocusLost, clipboardMessage,
  clipboardReading, clipboardShortcut, clipboardTransfers, detachClipboard, noteClipboardInput, noteRemoteClipboardWrite,
  pauseClipboardForViewOnly, performClipboard, readyClipboard,
} from "./clipboard.js";
import { prepareClipboard } from "./clipboard-channel.js";
import { attachFiles, isFileTransferBusy, sendDroppedFiles, sendFileQueue, updateFiles } from "./files.js";
import {
  describeViewOnlyButton, isEffectiveViewOnly, isHostViewOnly, isLocalViewOnly, toggleLocalViewOnly,
} from "./view-only.js";
import {
  createDragDepthTracker, evaluateDropCapability, extractDroppedFiles, hasDraggedFiles, snapshotDataTransfer,
} from "./drag-drop.js";
import { attachInbox, updateInbox, fileInboxChanged } from "./file-inbox.js";
import {
  attachAudio, audioError, detachAudio, getActiveAudioTrack, isMicActive, micError, onAudioStateChange,
  prepareAudio, receiveAudio, refreshAudioLabels, retryActiveAudio, toggleVoiceInput, updateAudio, voiceInputEnabled,
} from "./audio.js";
import { makeCaptureTools } from "./capture-tools.js";
import { makeTelemetryHud } from "./telemetry-hud.js";
import { makeFullscreen } from "./fullscreen.js";
import { makeCurtain } from "./curtain.js";
import { makeDisplays } from "./displays.js";
import { makeDisplayScale } from "./display-scale.js";
import { makeSystemActions } from "./system-actions.js";
import {
  formatShortcutPair, isFullscreenToggleEvent, isMicToggleEvent, isReleaseInputEvent,
  isSendSasEvent, isShortcutRecording, loadShortcuts, matchesShortcut,
  onShortcutsChange, platformShortcuts, syncNativeSwitchShortcuts,
} from "./shortcuts.js";
import {
  clipboardModifier, isMacPCPair, loadCrossOSKeymap, loadCrossOSWheelInvert,
  mapCrossOSKeyCode, metaKeyLabel, onKeymapChange, shouldSwapAltTab, viewerPlatform,
} from "./keymap.js";
import { createHubAgent } from "./hub-agent.js";
import { createDeskWall } from "./desk-wall.js";
import { createFileManager } from "./file-manager.js";
import { matchKvmRemoteConflict } from "./kvm-settings.js";
import {
  CHROMA444_WATCHDOG_MS, HEVC_WATCHDOG_MS, answerSupportsH265, clear444FallbackNote, create444Watchdog,
  createH265Watchdog, evaluateCodecHudState, formatCodecBadge, loadPrefer444, normalizeChromaMode,
  normalizeCodecName, prioritizeOfferCodec, remember444FallbackNote, shouldRequest444, shouldRequestH265,
  trip444Fallback, tripH265Fallback,
} from "./video-codec.js";

const workspace = document.querySelector("#workspace");
const form = document.querySelector("#connection-form");
const inviteField = document.querySelector("#invite");
const presetField = document.querySelector("#preset");
const presetPicker = document.querySelector("#preset-picker");
const presetTrigger = document.querySelector("#preset-trigger");
const presetTriggerText = document.querySelector("#preset-trigger-text");
const presetMenu = document.querySelector("#preset-menu");
const presetOptions = [...document.querySelectorAll(".quality-opt[data-value]")];
const connectButton = document.querySelector("#connect");
const sessionBar = document.querySelector("#session-bar");
const viewSwitcher = document.querySelector("#view-switcher");
const navHomeBtn = document.querySelector("#nav-home-btn");
const topbarSessionDivider = document.querySelector("#topbar-session-divider");
const sessionTabs = document.querySelector("#session-tabs");
const hudSwitcherSection = document.querySelector("#hud-switcher-section");
const hudSwitcher = document.querySelector("#hud-switcher");
const hudDeviceName = document.querySelector("#hud-device-name");
const hudHostOs = document.querySelector("#hud-host-os");
const hudStatusDot = document.querySelector("#hud-status-dot");
const hudHotzone = document.querySelector("#hud-hotzone");
const errorMessage = document.querySelector("#error");
const status = document.querySelector("#status");
const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const screenStage = document.querySelector("#screen-stage");
const loading = document.querySelector("#loading");
const inputHint = document.querySelector("#input-hint");
const shortcutSwitch = document.querySelector("#shortcut-switch");
const shortcutSwitchKeys = document.querySelector("#shortcut-switch-keys");
const shortcutSwitchKeysPanel = document.querySelector("#shortcut-switch-keys-panel");
const switchFeedback = document.querySelector("#switch-feedback");
const shortcutMic = document.querySelector("#shortcut-mic");
const quickMic = document.querySelector("#session-mic");
const shortcutMicRow = document.querySelector("#hud-sc-row-mic");
const shortcutMicKeys = document.querySelector("#shortcut-mic-keys");
const shortcutMicLabel = document.querySelector("#shortcut-mic-label");
const shortcutReleaseRow = document.querySelector("#hud-sc-row-release");
const shortcutReleaseKeys = document.querySelector("#shortcut-release-keys");
const shortcutSasRow = document.querySelector("#hud-sc-row-sas");
const shortcutSasKeys = document.querySelector("#shortcut-sas-keys");
const shortcutClipRow = document.querySelector("#shortcut-clip");
const shortcutClipKeys = document.querySelector("#shortcut-clip-keys");
const shortcutClipLabel = document.querySelector("#shortcut-clip-label");
const shortcutFullscreen = document.querySelector("#shortcut-fullscreen");
const shortcutFullscreenKeys = document.querySelector("#shortcut-fullscreen-keys");
const hudShortcutsToggle = document.querySelector("#hud-shortcuts-toggle");
const hudShortcutsPanel = document.querySelector("#hud-shortcuts-panel");
const hudOpenShortcutSettings = document.querySelector("#hud-open-shortcut-settings");
const hudHomeBtn = document.querySelector("#hud-home-btn");
const hudDisconnectBtn = document.querySelector("#hud-disconnect-btn");
const hudCodecPill = document.querySelector("#hud-codec-pill");
const stats = document.querySelector("#stats");
const streamTelemetry = document.querySelector("#stream-telemetry");
const remoteHud = document.querySelector("#remote-hud");
const hudQualityBtn = document.querySelector("#hud-quality-btn");
const hudQualityLabel = document.querySelector("#hud-quality-label");
const hudQualityPopover = document.querySelector("#hud-quality-popover");
const hudQualityOptions = [...document.querySelectorAll(".hud-quality-opt[data-preset]")];
const hudSendSas = document.querySelector("#hud-send-sas");
const hudViewOnlyBtn = document.querySelector("#hud-viewonly-btn");
const hudViewOnlyState = document.querySelector("#hud-viewonly-state");
const fileDropOverlay = document.querySelector("#file-drop-overlay");
const fileDropTitle = document.querySelector("#file-drop-title");
const dropTracker = createDragDepthTracker();

const PRESET_NAMES = {
  auto: "自动（推荐）",
  quality: "原画优先",
  qhd: "超清 2.5K",
  wired: "高清流畅",
  smooth120: "高刷 120 FPS",
  balanced: "均衡",
  wifi: "流畅省资源",
};
const PRESET_SHORT = {
  auto: "自动",
  quality: "原画",
  qhd: "2.5K",
  wired: "高清",
  smooth120: "120 FPS",
  balanced: "均衡",
  wifi: "省流",
};

const RECONNECT_KEY = "linzhuo.autoReconnect.v1";
const launchHash = new URLSearchParams(location.hash.slice(1));
const hubAuthKey = desktopKey || launchHash.get("share") || "";
let hubAgent = null;
let deskWall = null;
let fileManager = null;
const sessions = new Map(); // key -> session
let active = null; // currently visible remote session (null = home device list)
let pendingReconnects = loadSavedReconnects();
let lastDiscoveredDevices = [];
let reconnectRetryTimer = 0;
let pageClosing = false;
let viewerShortcuts = loadShortcuts();
let switchToastTimer = 0;
let captured = false;
let cursorHidden = false;
let fullscreenFocusGuardUntil = 0;
let focusGuardTimer = 0;
const MOVE_INTERVAL_MS = 2;
let telemetryVisible = false;
let moveTimer = 0;
let moveFrame = 0;
let lastMoveSent = 0;
let pendingMove = null;
let dragPointer = null;
let touchMode = "left";
let touchButtons = 1;
let scrollGesture = null;
let pointerStyle = "touch";
const activeTouches = new Map();
let androidTouch = null;
const stickyModifiers = new Map(); // code -> "once" | "locked"
let heldTouchStickyMods = [];
const pressedKeys = new Set();
const mappedKeys = new Map(); // physical DOM code -> sent remote code
const pressedButtons = new Set();
const physicalControls = new Set();
const physicalMetas = new Set();
const physicalAlts = new Set();
const physicalShifts = new Set();
const controlKeys = new Set(["ControlLeft", "ControlRight"]);
const metaKeys = new Set(["MetaLeft", "MetaRight"]);
const altKeys = new Set(["AltLeft", "AltRight"]);
const shiftKeys = new Set(["ShiftLeft", "ShiftRight"]);
const remoteModifierCodes = ["ControlLeft", "ControlRight", "MetaLeft", "MetaRight"];
let synthShift = false;
let lastFallbackCode = "";

const KEY_TO_CODE_FALLBACK = Object.freeze({
  "/": "Slash", "?": "Slash", "？": "Slash", "、": "Slash",
  ",": "Comma", "<": "Comma", "，": "Comma", "《": "Comma",
  ".": "Period", ">": "Period", "。": "Period", "》": "Period",
  ";": "Semicolon", ":": "Semicolon", "；": "Semicolon", "：": "Semicolon",
  "'": "Quote", "\"": "Quote", "‘": "Quote", "’": "Quote", "“": "Quote", "”": "Quote",
  "[": "BracketLeft", "{": "BracketLeft", "【": "BracketLeft", "｛": "BracketLeft",
  "]": "BracketRight", "}": "BracketRight", "】": "BracketRight", "｝": "BracketRight",
  "\\": "Backslash", "|": "Backslash", "｜": "Backslash",
  "-": "Minus", "_": "Minus", "——": "Minus",
  "=": "Equal", "+": "Equal",
  "`": "Backquote", "~": "Backquote", "～": "Backquote",
  "!": "Digit1", "！": "Digit1", "@": "Digit2", "#": "Digit3",
  "$": "Digit4", "￥": "Digit4", "%": "Digit5", "^": "Digit6", "……": "Digit6",
  "&": "Digit7", "*": "Digit8", "(": "Digit9", "（": "Digit9", ")": "Digit0", "）": "Digit0",
  " ": "Space", Enter: "Enter", Tab: "Tab", Backspace: "Backspace", Escape: "Escape",
});

const KEYCODE_TO_CODE_FALLBACK = Object.freeze({
  8: "Backspace", 9: "Tab", 13: "Enter", 16: "ShiftLeft", 17: "ControlLeft", 18: "AltLeft",
  27: "Escape", 32: "Space", 37: "ArrowLeft", 38: "ArrowUp", 39: "ArrowRight", 40: "ArrowDown",
  186: "Semicolon", 187: "Equal", 188: "Comma", 189: "Minus", 190: "Period",
  191: "Slash", 192: "Backquote", 219: "BracketLeft", 220: "Backslash", 221: "BracketRight", 222: "Quote",
});

const SHIFTED_SYMBOL_KEYS = new Set([
  "~", "!", "@", "#", "$", "%", "^", "&", "*", "(", ")", "_", "+", "{", "}", "|", ":", "\"", "<", ">", "?",
  "～", "！", "￥", "……", "（", "）", "——", "｛", "｝", "｜", "：", "“", "”", "《", "》", "？",
]);

function resolveEventCode(event) {
  if (event?.code && event.code !== "Unidentified") {
    return event.code;
  }
  const key = event?.key;
  if (typeof key === "string" && key) {
    if (hasOwn(KEY_TO_CODE_FALLBACK, key)) {
      return KEY_TO_CODE_FALLBACK[key];
    }
    if (/^[a-zA-Z]$/.test(key)) {
      return "Key" + key.toUpperCase();
    }
    if (/^[0-9]$/.test(key)) {
      return "Digit" + key;
    }
  }
  const kc = event?.keyCode;
  if (Number.isInteger(kc)) {
    if (hasOwn(KEYCODE_TO_CODE_FALLBACK, kc)) {
      return KEYCODE_TO_CODE_FALLBACK[kc];
    }
    if (kc >= 65 && kc <= 90) {
      return "Key" + String.fromCharCode(kc);
    }
    if (kc >= 48 && kc <= 57) {
      return "Digit" + String.fromCharCode(kc);
    }
  }
  return "";
}
let crossOSKeymap = loadCrossOSKeymap();
let crossOSWheelInvert = loadCrossOSWheelInvert();
let altTabSwitched = false;
onKeymapChange(({ mode, wheelInvert }) => {
  crossOSKeymap = mode;
  crossOSWheelInvert = wheelInvert;
  if (active) {
    renderCapabilityHints(active);
  }
});
const mouseButtons = [[0, 1], [1, 4], [2, 2]];
const localOS = viewerPlatform();
window.addEventListener("error", (ev) => {
  const detail = ev?.error?.stack || ev?.message || "unknown script error";
  logClient("js-error", String(detail).slice(0, 400), "", "error");
});
window.addEventListener("unhandledrejection", (ev) => {
  const reason = ev?.reason;
  const detail = reason instanceof Error ? (reason.stack || reason.message) : String(reason || "unhandled rejection");
  logClient("js-error", String(detail).slice(0, 400), "", "error");
});

const fullscreen = makeFullscreen({
  canCapture: canView,
  capture: captureInput,
  release: releaseInput,
  onError: (message) => showStatus(message, Boolean(active?.hasFrame)),
  onLog: (message) => logClient("fullscreen", message, active?.name || ""),
});

const curtain = makeCurtain({
  current: () => active,
  ready: session => session === active && session.setupStage === "ready" &&
    !session.updating && !pageClosing && canView(),
  send, release: releaseInput,
  forget: suppressCurtainReconnect,
  disconnect: session => endSession(session, session.name + " 保密会话已结束，请核对被控端的锁屏状态。"),
  changed: renderSessionTabs,
});

const displays = makeDisplays({
  current: () => active,
  ready: session => session === active && session.setupStage === "ready" &&
    !session.updating && !pageClosing && canView(),
  send,
  release: releaseInput,
  toast: (message, failed = false) => showSwitchToast(message, failed, 4500),
  getVideo: session => session?.video || null,
  getAutoMatchTarget: () => {
    const dpr = Math.max(1, Number(window.devicePixelRatio) || 1);
    const rect = screen?.getBoundingClientRect?.();
    if (rect && rect.width >= 320 && rect.height >= 240) {
      return { width: Math.round(rect.width * dpr), height: Math.round(rect.height * dpr) };
    }
    const sw = window.innerWidth || window.screen?.width || 0;
    const sh = window.innerHeight || window.screen?.height || 0;
    return { width: Math.round(sw * dpr), height: Math.round(sh * dpr) };
  },
  onMenuToggle: (open) => {
    if (open) {
      setQualityMenuOpen(false);
      setShortcutsPanelOpen(false);
      displayScale.closeMenu();
      systemActions.closeMenu();
    }
    syncHudMenuOpenState();
  },
});

const displayScale = makeDisplayScale({
  current: () => active,
  screen,
  onLayoutChange: () => sizePicture(),
  onPanUpdate: ({ clientX, clientY }) => {
    captureTools.syncOverlayRect();
    if (captured && !hubAgent?.isAIRunningOnSession(active) && !clipboardReading() &&
        Number.isFinite(clientX) && Number.isFinite(clientY)) {
      const pos = getPosition({ clientX, clientY }, dragPointer !== null);
      if (pos) {
        sendPosition("move", pos, {}, Boolean(pressedButtons.size));
      }
    }
  },
  onMenuToggle: (open) => {
    if (open) {
      setQualityMenuOpen(false);
      setShortcutsPanelOpen(false);
      displays.closeMenu();
      systemActions.closeMenu();
      if (captured) {
        releaseInput();
      }
    }
    syncHudMenuOpenState();
  },
  toast: (message, failed = false, durationMs = 0) => showSwitchToast(message, failed, durationMs),
  log: logClient,
  isPointerBlocked: (target) => Boolean(viewerControl(target) || document.querySelector(".modal-backdrop:not([hidden])")),
  canEdgePan: () => Boolean(
    canView() &&
    !remote.hidden &&
    !document.hidden &&
    document.hasFocus() &&
    !captureTools.isAnnotating() &&
    !hubAgent?.isAIRunningOnSession(active) &&
    !scrollGesture &&
    !displayScale.isMenuOpen() &&
    !displays.isMenuOpen() &&
    !systemActions.isMenuOpen() &&
    hudQualityPopover?.hidden !== false &&
    hudShortcutsPanel?.hidden !== false
  ),
});

const systemActions = makeSystemActions({
  current: () => active,
  ready: session => session === active && session.setupStage === "ready" &&
    !session.updating && !pageClosing && canView(),
  send,
  release: releaseInput,
  toast: (message, failed = false, durationMs = 0) => showSwitchToast(message, failed, durationMs),
  showBanner: (message) => showError(message),
  log: logClient,
  isCurtainProtecting: (session) => Boolean(session && curtain.protecting(session)),
  armRebootReconnect: (session, plan) => armHostRebootReconnect(session, plan),
  forgetReconnect,
  getDefaultPreset: () => presetField?.value || "auto",
  onMenuToggle: (open) => {
    if (open) {
      setQualityMenuOpen(false);
      setShortcutsPanelOpen(false);
      displays.closeMenu();
      displayScale.closeMenu();
    }
    syncHudMenuOpenState();
  },
});

const captureTools = makeCaptureTools({
  current: () => active,
  getAudioTrack: (session) => getActiveAudioTrack(session),
  releaseInput,
  onAnnotationChange: (isAnnotating) => {
    if (isAnnotating) {
      displayScale.stopEdgePan();
    } else if (canCapture() && document.hasFocus()) {
      screen.focus({ preventScroll: true });
    }
  },
  toast: (message, failed = false, durationMs = 0) => showSwitchToast(message, failed, durationMs),
  log: logClient,
});

const telemetryHud = makeTelemetryHud({
  container: streamTelemetry,
  onVisibilityChange: (visible) => {
    telemetryVisible = visible;
    if (stats) {
      stats.setAttribute("aria-pressed", String(visible));
    }
  },
});

function loadSavedReconnects() {
  try {
    const raw = localStorage.getItem(RECONNECT_KEY);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw);
    const now = Date.now();
    const list = Array.isArray(parsed) ? parsed.filter((item) => item && item.expiresAt > now) : [];
    if (list.length === 0) {
      localStorage.removeItem(RECONNECT_KEY);
    }
    return list.map((item) => ({ ...item, fingerprint: item.fingerprint || item.oldDeviceId, attempt: null }));
  } catch {
    return [];
  }
}

function persistPendingReconnects() {
  try {
    const now = Date.now();
    const list = pendingReconnects
      .filter((item) => item.expiresAt > now)
      .map(({ name, fingerprint, preset, wasActive, expiresAt }) => ({ name, fingerprint, preset, wasActive, expiresAt }));
    if (list.length === 0) {
      localStorage.removeItem(RECONNECT_KEY);
    } else {
      localStorage.setItem(RECONNECT_KEY, JSON.stringify(list));
    }
    return true;
  } catch {
    return pendingReconnects.length === 0;
  }
}

function forgetReconnect(fingerprint) {
  const index = pendingReconnects.findIndex(entry => entry.fingerprint === fingerprint);
  if (index < 0) return;
  const [entry] = pendingReconnects.splice(index, 1);
  entry.attempt?.finish("stop");
  persistPendingReconnects();
}

// A controller update could already have staged this session before the
// request. Withdraw every matching entry, leaving other sessions untouched.
function suppressCurtainReconnect(session) {
  session.reconnect?.finish("stop");
  if (!session.fingerprint) return true;
  const matches = entry => entry.fingerprint === session.fingerprint;
  for (const entry of pendingReconnects.filter(matches)) entry.attempt?.finish("stop");
  pendingReconnects = pendingReconnects.filter(entry => !matches(entry));
  if (!persistPendingReconnects()) return false;
  try {
    // An empty pending list normally tolerates disabled storage. Here we
    // must confirm a previously saved record was actually removed.
    const saved = JSON.parse(localStorage.getItem(RECONNECT_KEY) || "[]");
    return Array.isArray(saved) && !saved.some(entry =>
      (entry?.fingerprint || entry?.oldDeviceId) === session.fingerprint);
  } catch {
    return false;
  }
}

function saveSessionsForAutoReconnect() {
  const now = Date.now();
  const expiresAt = now + 180_000;
  for (const session of sessions.values()) {
    if (curtain.protecting(session) || !session.fingerprint || session.setupStage !== "ready" ||
        [session.viewerLink, session.hostLink].some(link => link === "vpn" || link === "routed") ||
        (session.deviceId && session.deviceId !== session.fingerprint)) continue;
    if (pendingReconnects.some(entry => entry.fingerprint === session.fingerprint)) continue;
    const record = {
      name: session.name,
      fingerprint: session.fingerprint,
      preset: session.preset || presetField.value,
      wasActive: active === session,
      expiresAt,
      staged: true,
    };
    pendingReconnects.push(record);
  }
  if (!persistPendingReconnects()) {
    pendingReconnects = pendingReconnects.filter(entry => !entry.staged);
    return false;
  }
  if (pendingReconnects.length > 0) {
    logClient("reconnect", `saved ${pendingReconnects.length} session(s) for auto-reconnect after update`);
  }
  return true;
}

function prepareForUpdateRestart(acknowledgeMac = false) {
  if (!saveSessionsForAutoReconnect()) {
    if (acknowledgeMac) void window.linzhuoUpdate("sessions-failed", desktopKey);
    return false;
  }
  // Saving only stages the next launch. Until the installer really starts,
  // live sessions continue, and a failed hand-off cannot disconnect them.
  if (acknowledgeMac) void window.linzhuoUpdate("sessions-saved", desktopKey);
  return true;
}

window.addEventListener("linzhuo:update-cancelled", () => {
  if (!pendingReconnects.some(entry => entry.staged)) return;
  pendingReconnects = pendingReconnects.filter(entry => !entry.staged);
  persistPendingReconnects();
});

function armHostRebootReconnect(session, plan) {
  if (!session || !plan?.canReconnect || !plan.record) {
    return;
  }
  const existing = pendingReconnects.find((r) => (r.fingerprint || r.oldDeviceId) === plan.record.fingerprint);
  if (existing) {
    Object.assign(existing, plan.record);
  } else {
    pendingReconnects.push(plan.record);
  }
  persistPendingReconnects();
  if (!reconnectRetryTimer && plan.record.retryAt > Date.now()) {
    reconnectRetryTimer = setTimeout(() => {
      reconnectRetryTimer = 0;
      processPendingReconnects(lastDiscoveredDevices);
    }, Math.max(0, plan.record.retryAt - Date.now()));
  }
}

function queueHostUpdatingReconnect(session, nextVersion, customMessage) {
  session.updating = true;
  const label = nextVersion ? `v${nextVersion}` : "新版本";
  const routed = [session.viewerLink, session.hostLink].some((link) => link === "vpn" || link === "routed");
  const canReconnect = !curtain.protecting(session) && session.fingerprint && !routed &&
    (!session.deviceId || session.deviceId === session.fingerprint);
  const notice = canReconnect
    ? customMessage || `${session.name} 正在安装 ${label} 并自动重启，重启后将尝试自动重连…`
    : `${session.name} 正在安装 ${label}，请在重启后重新连接。`;
  session.updatingNotice = notice;
  logClient("update", `host-updating received version=${nextVersion || "?"} msg=${customMessage || ""}`, session.name);
  showSwitchToast(notice, false);
  showError(notice);

  if (!canReconnect) return;
  const expiresAt = Date.now() + 120_000;
  const existing = pendingReconnects.find((r) => (r.fingerprint || r.oldDeviceId) === session.fingerprint);
  const record = {
    name: session.name,
    fingerprint: session.fingerprint,
    preset: session.preset || presetField.value,
    wasActive: active === session,
    expiresAt,
    staged: false,
  };
  if (existing) {
    Object.assign(existing, record);
  } else {
    pendingReconnects.push(record);
  }
  persistPendingReconnects();
}

function processPendingReconnects(discovered) {
  if (pageClosing || window.linzhuoPhoneHost?.nearby) return;
  if (Array.isArray(discovered)) {
    lastDiscoveredDevices = discovered;
  }
  if (pendingReconnects.length === 0) {
    clearTimeout(reconnectRetryTimer);
    reconnectRetryTimer = 0;
    return;
  }
  const now = Date.now();
  const before = pendingReconnects.length;
  pendingReconnects = pendingReconnects.filter((entry) => entry.expiresAt > now);
  if (pendingReconnects.length !== before) {
    persistPendingReconnects();
  }
  for (const entry of pendingReconnects) {
    if (entry.staged || entry.attempt || entry.retryAt > now) {
      continue;
    }
    const dev = reconnectDevice(entry, lastDiscoveredDevices);
    if (!dev || sessions.has(dev.id)) {
      continue;
    }
    const attempt = updateReconnectAttempt(entry);
    entry.attempt = attempt;
    logClient("reconnect", `device discovered (${dev.address}), attempting reconnect`, dev.name);
    showSwitchToast(`已发现 ${dev.name}，正在尝试重连…`);
    if (!active) {
      showError(`正在重连 ${dev.name}…`);
      const cancel = document.createElement("button");
      cancel.className = "link-btn";
      cancel.type = "button";
      cancel.textContent = "取消重连";
      cancel.addEventListener("click", () => {
        forgetReconnect(entry.fingerprint);
        showError();
      });
      errorMessage.append(" ", cancel);
    }
    void (async () => {
      // Wait briefly for the newly launched host to finish initializing its listener.
      await new Promise((r) => setTimeout(r, 450));
      if (pageClosing || !pendingReconnects.includes(entry)) return;
      const result = await connectDiscoveredDevice(dev, entry, attempt);
      attempt.finish(result);
      if (pageClosing || !pendingReconnects.includes(entry)) return;
      if (!retryUpdateReconnect(entry, result)) {
        pendingReconnects = pendingReconnects.filter((item) => item !== entry);
        persistPendingReconnects();
        if (result === "ready") logClient("reconnect", "first frame and control ready", dev.name);
        else if (!active) showError(`${dev.name} 自动重连已停止，请核对权限和连接状态。`);
      } else {
        entry.attempt = null;
        if (entry.expiresAt > Date.now() && !reconnectRetryTimer) {
          reconnectRetryTimer = setTimeout(() => {
            reconnectRetryTimer = 0;
            processPendingReconnects(lastDiscoveredDevices);
          }, Math.max(0, entry.retryAt - Date.now()));
        }
      }
    })();
  }
}

function hostOSLabel(os) {
  switch ((os || "").toLowerCase()) {
    case "windows": return "Windows";
    case "darwin": return "macOS";
    case "linux": return "Linux";
    case "android": return "Android";
    case "harmonyos": return "鸿蒙";
    default: return "";
  }
}

function showStatus(label, live = false) {
  status.textContent = label;
  status.dataset.live = String(Boolean(live));
  if (hudStatusDot) {
    hudStatusDot.dataset.live = String(Boolean(live));
  }
}

function renderMicHint() {
  if (!shortcutMicLabel) {
    return;
  }
  const on = voiceInputEnabled();
  const live = Boolean(active && isMicActive(active));
  shortcutMicLabel.textContent = on ? (live ? "通话中" : "待命") : "已关";
  shortcutMic.dataset.on = String(on);
  shortcutMic.dataset.live = String(live);
  shortcutMic.setAttribute("aria-pressed", String(on));
  if (quickMic) {
    quickMic.hidden = shortcutMic.hidden || !active?.micSupported;
    quickMic.setAttribute("aria-pressed", String(on));
    quickMic.dataset.live = String(live);
    quickMic.textContent = live ? "麦克风开" : on ? "麦克风待命" : "麦克风关";
    quickMic.title = (on ? "关闭" : "开启") + "本机麦克风 · " + shortcutMicKeys.textContent;
  }
  if (hudHotzone) {
    if (live) {
      hudHotzone.dataset.micLive = "true";
    } else {
      delete hudHotzone.dataset.micLive;
    }
  }
}

function syncPlatformShortcutHints() {
  const keys = platformShortcuts(localOS, viewerShortcuts);
  if (shortcutFullscreenKeys) {
    shortcutFullscreenKeys.textContent = keys.fullscreen;
  }
  if (shortcutFullscreen) {
    shortcutFullscreen.title = keys.fullscreenTitle;
  }
  if (shortcutReleaseKeys) {
    shortcutReleaseKeys.textContent = keys.release;
  }
  if (shortcutMicKeys) {
    shortcutMicKeys.textContent = keys.mic;
  }
  if (shortcutSasKeys) {
    shortcutSasKeys.textContent = keys.sas;
  }
  const switchPair = formatShortcutPair(viewerShortcuts.prev, viewerShortcuts.next, localOS);
  if (shortcutSwitchKeys) {
    shortcutSwitchKeys.textContent = switchPair;
  }
  if (shortcutSwitchKeysPanel) {
    shortcutSwitchKeysPanel.textContent = switchPair;
  }
}

function renderViewOnlyHud(session) {
  if (!hudViewOnlyBtn || !hudViewOnlyState) {
    return;
  }
  const view = describeViewOnlyButton(session);
  hudViewOnlyBtn.disabled = view.disabled;
  hudViewOnlyBtn.setAttribute("aria-pressed", String(view.pressed));
  hudViewOnlyBtn.dataset.enforced = String(view.enforced);
  hudViewOnlyBtn.title = view.title;
  hudViewOnlyState.textContent = view.pillText;
}

function resetDropOverlay() {
  dropTracker.reset();
  if (fileDropOverlay) {
    fileDropOverlay.hidden = true;
  }
}

function showDropOverlay(session) {
  if (!fileDropOverlay || !session) {
    return;
  }
  if (fileDropTitle) {
    fileDropTitle.textContent = `松开即可发送文件到 ${session.name || "远程设备"}`;
  }
  fileDropOverlay.hidden = false;
}

function syncNativePipState() {
  const setter = window.linzhuoPhoneHost?.setRemotePipState;
  if (typeof setter !== "function") {
    return;
  }
  const streaming = Boolean(
    active
    && !remote.hidden
    && active.hasFrame
    && active.peer?.connectionState === "connected"
    && active.video?.videoWidth > 0
    && active.video?.videoHeight > 0,
  );
  setter(streaming, streaming ? active.video.videoWidth : 0, streaming ? active.video.videoHeight : 0);
}

function applyLocalViewOnlyToggle() {
  if (!active || !sessions.has(active.key)) {
    return;
  }
  const result = toggleLocalViewOnly(active);
  if (!result.changed) {
    renderViewOnlyHud(active);
    return;
  }
  if (result.localViewOnly) {
    if (captured) {
      releaseInput();
    } else if (pressedKeys.size || pressedButtons.size) {
      releaseChannelInput(active.control, true);
      clearInputCapture();
    }
    pauseClipboardForViewOnly(active.control);
    resetDropOverlay();
    renderCapabilityHints(active);
    logClient("input", "local view-only lock enabled", active.name);
    showSwitchToast("已开启仅观看（防误触）");
  } else {
    if (!isHostViewOnly(active)) {
      attachClipboard(active.control, active);
      readyClipboard(
        active.control,
        Boolean(active.hasFrame && active.recoveryTimer == null && active.control.readyState === "open"),
      );
    }
    renderCapabilityHints(active);
    logClient("input", "local view-only lock disabled", active.name);
    showSwitchToast("已恢复键鼠控制");
    if (canCapture() && document.hasFocus()) {
      captureInput({ deferCursorHide: true });
    }
  }
}

function renderCapabilityHints(session) {
  const keys = platformShortcuts(localOS, viewerShortcuts);
  syncPlatformShortcutHints();
  const hostViewOnly = isHostViewOnly(session);
  const viewOnly = isEffectiveViewOnly(session);
  remote.dataset.viewOnly = String(viewOnly);
  remote.dataset.localViewOnly = String(isLocalViewOnly(session));
  remote.dataset.hostOs = session.hostOS || "";
  if (hudDeviceName) {
    hudDeviceName.textContent = session.name || "远程设备";
  }
  if (hudHostOs) {
    const osTag = hostOSLabel(session.hostOS);
    hudHostOs.textContent = osTag;
    hudHostOs.hidden = !osTag;
  }
  const showSas = !viewOnly && Boolean(session.serviceMode);
  hudSendSas.hidden = !showSas;
  hudSendSas.title = keys.sasTitle;
  if (shortcutSasRow) {
    shortcutSasRow.hidden = !showSas;
  }
  if (shortcutReleaseRow) {
    shortcutReleaseRow.hidden = viewOnly;
  }
  const clipboard = !viewOnly && session.clipboardSupported === true;
  remote.dataset.textInput = String(clipboard);
  const copyModifier = clipboardModifier(localOS, session.hostOS, crossOSKeymap);
  if (shortcutClipKeys) {
    shortcutClipKeys.textContent = (copyModifier === "ctrlKey" ? "Ctrl" : metaKeyLabel(localOS)) + "+C/V";
  }
  if (shortcutClipRow) {
    shortcutClipRow.hidden = !clipboard;
  }
  if (shortcutClipLabel) {
    shortcutClipLabel.textContent =
      session.clipboardFilesSupported && desktopKey ? "剪贴板与文件" : "文本剪贴板";
  }
  const micUnavailable = phoneViewer() || ((hostViewOnly || session.hostOS === "linux") && !session.micSupported);
  shortcutMic.hidden = micUnavailable;
  renderMicHint();
  if (shortcutMicRow) {
    shortcutMicRow.hidden = micUnavailable;
  }
  systemActions.render();
  updateInputHint();
  emitSessionChange();
}

function refreshSessionStatus(session) {
  renderMicHint();
  if (!session || !sessions.has(session.key)) {
    return;
  }
  if (session.hasFrame && session.peer.connectionState === "connected" && session.control.readyState === "open") {
    session.statusLabel = isMicActive(session) ? "已连接 · 语音已通" : "已连接";
    session.statusLive = true;
  }
  if (active === session) {
    showStatus(session.statusLabel, session.statusLive);
  }
}

onAudioStateChange(refreshSessionStatus);

function showError(message = "") {
  errorMessage.textContent = message;
  errorMessage.hidden = !message;
}

function setNativeKeyboardHook(enabled) {
  if (typeof window.lanremoteKeyboardHook === "function") {
    void Promise.resolve(window.lanremoteKeyboardHook(Boolean(enabled))).catch(() => {});
  }
}

const REMOTE_CURSOR_SHAPES = new Set([
  "default", "pointer", "text", "wait", "progress", "crosshair", "move",
  "ew-resize", "ns-resize", "nwse-resize", "nesw-resize", "n-resize",
  "not-allowed", "help", "none",
]);

function normalizeRemoteCursor(message) {
  const shape = typeof message?.shape === "string" ? message.shape : "";
  if (shape === "custom") {
    const data = typeof message?.data === "string" ? message.data : "";
    if (/^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(data) && data.length <= 36000) {
      const hotX = Math.min(64, Math.max(0, Math.round(Number(message.hotX) || 0)));
      const hotY = Math.min(64, Math.max(0, Math.round(Number(message.hotY) || 0)));
      return { shape: "custom", data, hotX, hotY };
    }
    return { shape: "default" };
  }
  return { shape: REMOTE_CURSOR_SHAPES.has(shape) ? shape : "default" };
}

function applyRemoteCursor(session) {
  const pic = session?.picture;
  if (!pic) {
    return;
  }
  if (!session.localCursorSupported || session !== active || !captured || session.telemetryWarn) {
    delete pic.dataset.remoteCursor;
    pic.style.cursor = "";
    return;
  }
  const cur = session.remoteCursor || { shape: "default" };
  if (cur.shape === "custom" && cur.data) {
    delete pic.dataset.remoteCursor;
    pic.style.cursor = `url("${cur.data}") ${cur.hotX} ${cur.hotY}, default`;
  } else {
    pic.style.cursor = "";
    pic.dataset.remoteCursor = REMOTE_CURSOR_SHAPES.has(cur.shape) ? cur.shape : "default";
  }
}

function setCursorHidden(hidden) {
  const useLocal = Boolean(active?.localCursorSupported);
  cursorHidden = Boolean(!useLocal && hidden && captured && !active?.telemetryWarn);
  screen.dataset.hideCursor = String(cursorHidden);
  if (active?.picture) {
    active.picture.dataset.hideCursor = String(cursorHidden);
  }
  if (active) {
    applyRemoteCursor(active);
  }
}

function updateInputHint() {
  screen.dataset.captured = String(captured);
  if (active?.picture) {
    active.picture.dataset.captured = String(captured);
  }
  setCursorHidden(cursorHidden);
  renderViewOnlyHud(active);
  if (!inputHint) {
    return;
  }
  const viewOnly = isEffectiveViewOnly(active);
  inputHint.hidden = !viewOnly;
  if (viewOnly) {
    inputHint.textContent = "仅观看";
  }
}

function syncTelemetry(session) {
  if (stats) {
    stats.setAttribute("aria-pressed", String(Boolean(telemetryVisible && session)));
  }
  telemetryHud.sync(session || null, { visible: telemetryVisible });
}

function captureInput({ deferCursorHide = false } = {}) {
  if (canCapture()) {
    const wasCaptured = captured;
    clearTimeout(focusGuardTimer);
    focusGuardTimer = 0;
    screen.focus({ preventScroll: true });
    captured = true;
    if (deferCursorHide) {
      fullscreenFocusGuardUntil = performance.now() + 450;
    }
    cursorHidden = !deferCursorHide;
    if (!wasCaptured) {
      clipboardFocusGained();
    }
    setNativeKeyboardHook(true);
    retryActiveAudio();
    updateInputHint();
  }
}

function sizePicture() {
  if (!active?.picture || !active?.video) {
    displayScale.stopEdgePan();
    captureTools.syncOverlayRect();
    return;
  }
  const { width, height } = screen.getBoundingClientRect();
  const { videoWidth, videoHeight } = active.video;
  active.picture.hidden = false;
  if (!width || !height || !videoWidth || !videoHeight) {
    active.picture.dataset.waiting = "true";
    active.picture.style.width = "";
    active.picture.style.height = "";
    active.picture.style.transform = "";
    displayScale.resetPan();
    captureTools.syncOverlayRect();
    return;
  }
  delete active.picture.dataset.waiting;
  displayScale.applyLayout(active.picture, {
    stageWidth: width,
    stageHeight: height,
    videoWidth,
    videoHeight,
    dpr: window.devicePixelRatio || 1,
  });
  captureTools.syncOverlayRect();
}

function markFrameReady(session) {
  if (!sessions.has(session.key) || !session.stream || session.video.srcObject !== session.stream) {
    return;
  }
  if (!session.video.videoWidth || !session.video.videoHeight) {
    return;
  }
  if (!session.hasFrame) {
    session.hasFrame = true;
    session.chroma444Watchdog?.markFrame();
    session.chroma444StallCount = 0;
    session.h265Watchdog?.markFrame();
    session.h265StallCount = 0;
    delete session.picture.dataset.waiting;
    enableInputWhenReady(session);
    syncSessionVisibility();
    deskWall?.onSessionsChanged();
    if (active === session) {
      renderQualityHud(session);
      sizePicture();
      syncNativePipState();
      if (session.codecReconnect && !session.codecReconnectNoticed) {
        session.codecReconnectNoticed = true;
        if (session.activeChroma === "444") {
          showSwitchToast(`${session.name}：已启用 ${formatCodecBadge(session.activeCodec, "444")} 原色模式`, false, 3800);
        } else if (!session.chroma444NoticeShown) {
          const badge = formatCodecBadge(session.activeCodec, session.activeChroma, {
            prefer444: loadPrefer444(),
            fallbackHappened: Boolean(session.force420 || session.chroma444Unavailable),
          });
          showSwitchToast(`${session.name}：已重连，当前编码 ${badge}`, false, 3500);
        }
      }
    }
    syncVideoCodecSettings();
  } else if (active === session) {
    sizePicture();
    syncNativePipState();
  }
}

function trigger444Fallback(session, reason, toastText = "") {
  if (!session || session.chroma444FallbackTriggered || sessions.get(session.key) !== session) {
    return;
  }
  session.chroma444FallbackTriggered = true;
  session.chroma444Watchdog?.cancel();
  session.h265Watchdog?.cancel();
  trip444Fallback(session.key, reason);
  remember444FallbackNote(session.key, reason);
  syncVideoCodecSettings();
  logClient("codec", `4:4:4 chroma circuit breaker tripped (${reason}), falling back to 4:2:0`, session.name, "warn");
  const wasActive = active === session && !deskWall?.isOpen();
  const fallbackMsg = toastText || `${session.name}：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0`;
  if (wasActive) {
    showSwitchToast(fallbackMsg, false, 5200);
  }
  const retryInvite = session.invite;
  const retryPreset = session.preset || presetField.value;
  const retryMeta = {
    deviceId: session.deviceId,
    name: session.name,
    rawName: session.rawName,
    mac: session.mac,
    address: session.address,
    background: !wasActive,
    // Keep H.265 intact so only 4:4:4 falls back to 4:2:0 first.
    force420: true,
    fallback444Reason: reason,
  };
  endSession(session, "", false);
  void connect(retryInvite, retryPreset, retryMeta).catch((err) => {
    showError(err?.message || "4:2:0 回退重连失败");
  });
}

function triggerH265Fallback(session, reason, toastText = "") {
  if (!session || session.h265FallbackTriggered || sessions.get(session.key) !== session) {
    return;
  }
  session.h265FallbackTriggered = true;
  session.chroma444Watchdog?.cancel();
  session.h265Watchdog?.cancel();
  tripH265Fallback(session.key, reason);
  logClient("codec", `H.265 circuit breaker tripped (${reason}), switching to H.264`, session.name, "warn");
  const wasActive = active === session && !deskWall?.isOpen();
  const fallbackMsg = toastText || `${session.name}：H.265 画面异常，已自动切换为 H.264`;
  if (wasActive) {
    showSwitchToast(fallbackMsg, false, 4500);
  }
  const retryInvite = session.invite;
  const retryPreset = session.preset || presetField.value;
  const retryMeta = {
    deviceId: session.deviceId,
    name: session.name,
    rawName: session.rawName,
    mac: session.mac,
    address: session.address,
    background: !wasActive,
    forceH264: true,
  };
  endSession(session, "", false);
  void connect(retryInvite, retryPreset, retryMeta).catch((err) => {
    showError(err?.message || "H.264 回退重连失败");
  });
}

function syncHostViewerState() {
  const connectedIds = [];
  for (const session of sessions.values()) {
    if (session.deviceId) {
      connectedIds.push(session.deviceId);
    }
  }
  setViewerActive(sessions.size > 0, connectedIds);
}

function renderSessionTabs() {
  const list = [...sessions.values()];
  const focused = document.activeElement;
  const previousTabCount = sessionTabs.childElementCount;
  const focusIndex = sessionTabs.contains(focused)
    ? [...sessionTabs.querySelectorAll("button")].indexOf(focused) : -1;
  const isWallOpen = Boolean(deskWall?.isOpen());
  const isHomeView = active === null && !isWallOpen;

  if (viewSwitcher) {
    viewSwitcher.hidden = phoneViewer() && list.length === 0;
  }
  if (navHomeBtn) {
    navHomeBtn.setAttribute("aria-selected", String(isHomeView));
    navHomeBtn.setAttribute("aria-current", isHomeView ? "page" : "false");
  }
  if (topbarSessionDivider) {
    topbarSessionDivider.hidden = list.length === 0;
  }

  sessionTabs.hidden = list.length === 0;
  const tabFrag = new DocumentFragment();

  for (const session of list) {
    const group = document.createElement("div");
    group.className = "session-tab";
    const isSelectedTab = active === session && !isWallOpen;
    group.dataset.active = String(isSelectedTab);
    const tab = document.createElement("button");
    tab.type = "button";
    tab.className = "session-tab-open";
    tab.setAttribute("aria-current", String(isSelectedTab));
    tab.title = session.name;

    const dot = document.createElement("span");
    dot.className = "session-tab-dot";
    dot.dataset.live = String(Boolean(session.hasFrame));

    const label = document.createElement("span");
    label.className = "session-tab-name";
    label.textContent = curtain.tabName(session);

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "session-tab-close";
    closeBtn.textContent = "×";
    closeBtn.title = `断开 ${session.name}`;
    closeBtn.setAttribute("aria-label", closeBtn.title);
    closeBtn.addEventListener("click", () => disconnectSession(session));

    tab.append(dot, label);
    const deleg = hubAgent?.getDelegation(session);
    if (deleg) {
      const aiPill = document.createElement("span");
      aiPill.className = "session-tab-ai";
      aiPill.dataset.paused = String(Boolean(deleg.paused));
      aiPill.textContent = "AI";
      aiPill.title = deleg.paused
        ? "AI 委派已暂停（机主控制中）"
        : "AI 委派运行中（点击可随时观看，不中断 AI）";
      tab.append(aiPill);
    }
    tab.addEventListener("click", () => activateSession(session));
    group.append(tab, closeBtn);
    tabFrag.append(group);
  }
  sessionTabs.replaceChildren(tabFrag);
  if (focusIndex >= 0 && list.length) {
    const buttons = sessionTabs.querySelectorAll("button");
    const next = buttons[Math.min(focusIndex, buttons.length - 1)];
    // Closing one device must not leave Enter aimed at another disconnect.
    const restore = list.length < previousTabCount && next.matches(".session-tab-close")
      ? next.previousElementSibling : next;
    restore.focus();
  } else if (active && !fullscreen.active) {
    sessionTabs.querySelector('[aria-current="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  // Sidebar quick switcher when 2+ PCs are connected
  const showSwitcher = list.length >= 2;
  if (hudSwitcherSection) {
    hudSwitcherSection.hidden = !showSwitcher;
  }
  if (shortcutSwitch) {
    shortcutSwitch.hidden = !showSwitcher;
  }
  const switchPair = formatShortcutPair(viewerShortcuts.prev, viewerShortcuts.next, localOS);
  if (shortcutSwitchKeys) {
    shortcutSwitchKeys.textContent = switchPair;
  }
  if (shortcutSwitchKeysPanel) {
    shortcutSwitchKeysPanel.textContent = switchPair;
  }
  if (showSwitcher) {
    const hudFrag = new DocumentFragment();
    for (const session of list) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "hud-switch-btn";
      btn.setAttribute("aria-current", String(active === session));
      btn.textContent = curtain.tabName(session);
      const deleg = hubAgent?.getDelegation(session);
      if (deleg) {
        const aiPill = document.createElement("span");
        aiPill.className = "session-tab-ai";
        aiPill.dataset.paused = String(Boolean(deleg.paused));
        aiPill.textContent = "AI";
        btn.append(aiPill);
      }
      btn.title = `切换到 ${session.name}`;
      btn.addEventListener("click", () => activateSession(session));
      hudFrag.append(btn);
    }
    hudSwitcher.replaceChildren(hudFrag);
  } else {
    hudSwitcher.replaceChildren();
  }
}

function syncHudMenuOpenState() {
  if (!remoteHud) {
    return;
  }
  const qualityOpen = Boolean(hudQualityPopover && !hudQualityPopover.hidden);
  const shortcutsOpen = Boolean(hudShortcutsPanel && !hudShortcutsPanel.hidden);
  const resolutionOpen = displays.isMenuOpen();
  const scaleOpen = displayScale.isMenuOpen();
  const powerOpen = systemActions.isMenuOpen();
  if (qualityOpen || shortcutsOpen || resolutionOpen || scaleOpen || powerOpen) {
    remoteHud.dataset.menuOpen = "true";
  } else {
    delete remoteHud.dataset.menuOpen;
    fullscreen.notifyMenuClosed();
  }
}

function setShortcutsPanelOpen(open) {
  if (!hudShortcutsPanel || !hudShortcutsToggle) {
    return;
  }
  if (open) {
    displays.closeMenu();
    displayScale.closeMenu();
    systemActions.closeMenu();
  }
  hudShortcutsPanel.hidden = !open;
  hudShortcutsToggle.setAttribute("aria-expanded", String(open));
  syncHudMenuOpenState();
}

function normalizePresetKey(preset) {
  if (preset === "auto-wifi") {
    return "auto";
  }
  return PRESET_NAMES[preset] ? preset : "auto";
}

function setQualityMenuOpen(open) {
  if (!hudQualityPopover || !hudQualityBtn) {
    return;
  }
  if (open) {
    displays.closeMenu();
    displayScale.closeMenu();
    systemActions.closeMenu();
  }
  hudQualityPopover.hidden = !open;
  hudQualityBtn.setAttribute("aria-expanded", String(open));
  syncHudMenuOpenState();
}

function renderCodecHud(session) {
  if (!hudCodecPill) {
    return;
  }
  const codecHud = evaluateCodecHudState(session);
  hudCodecPill.hidden = !codecHud.visible;
  hudCodecPill.textContent = codecHud.badge;
  hudCodecPill.dataset.tone = codecHud.tone;
  hudCodecPill.title = codecHud.tooltip;
}

function renderQualityHud(session) {
  renderCodecHud(session);
  if (!hudQualityBtn || !hudQualityLabel) {
    return;
  }
  const key = normalizePresetKey(session?.preset);
  const perfAdapted = (session?.perfLevel || 0) > 0;
  const bitrateAdapted = (session?.bitrateLevel || 0) > 0;
  const adapted = (key === "auto" || key === "smooth120") && Boolean(perfAdapted || bitrateAdapted);
  if (key === "auto" && adapted) {
    hudQualityLabel.textContent = perfAdapted ? "自动·稳帧" : "自动·省流";
  } else if (key === "smooth120" && perfAdapted) {
    hudQualityLabel.textContent = "120·稳帧";
  } else {
    hudQualityLabel.textContent = PRESET_SHORT[key] || "自动";
  }
  hudQualityBtn.dataset.adapted = String(adapted);
  const show120 = session?.highRefresh120 === true || key === "smooth120";
  for (const opt of hudQualityOptions) {
    if (opt.dataset.preset === "smooth120") {
      opt.hidden = !show120;
    }
    opt.setAttribute("aria-checked", String(opt.dataset.preset === key));
  }
}

function sendSas(session) {
  setQualityMenuOpen(false);
  displayScale.closeMenu();
  systemActions.closeMenu();
  if (isEffectiveViewOnly(session)) return;
  if (!session || session.control.readyState !== "open") {
    showSwitchToast("正在等待连接就绪", true);
    return;
  }
  if (!session.serviceMode) {
    showSwitchToast("当前连接使用普通桌面。请在被控 Windows 的「设置 → Windows 锁屏与无人值守」开启服务后重新连接。", true);
    return;
  }
  releaseInput();
  if (send(session.control, { type: "sas" })) {
    logClient("input", "sent Ctrl+Alt+Del (SAS)", session.name);
    showSwitchToast("已向被控端发出 Ctrl+Alt+Del 请求");
    captureInput();
  } else {
    showSwitchToast("发送 Ctrl+Alt+Del 失败", true);
  }
}

function applyLiveQuality(preset) {
  const chosen = normalizePresetKey(preset);
  setQualityMenuOpen(false);
  displayScale.closeMenu();
  systemActions.closeMenu();
  if (!active || !sessions.has(active.key)) {
    return;
  }
  if (active.control.readyState !== "open") {
    showSwitchToast("正在等待连接就绪，请稍后再切换画质", true);
    return;
  }
  if (!active.liveQualitySupported) {
    showSwitchToast("对方版本低于 v0.6.0，请先同步升级后使用在线画质切换", true);
    return;
  }
  if (chosen === "smooth120" && !active.highRefresh120) {
    showSwitchToast("当前被控端不支持 120 FPS 硬件高刷", true);
    return;
  }
  const wirePreset = chosen === "auto" && active.viewerLink === "wifi" ? "auto-wifi" : chosen;
  if (!send(active.control, { type: "quality-set", preset: wirePreset })) {
    showSwitchToast("发送画质切换指令失败", true);
    return;
  }
  active.preset = chosen;
  active.autoMode = chosen === "auto";
  active.bitrateLevel = 0;
  active.perfLevel = 0;
  renderQualityHud(active);
  logClient("quality", `live switch preset=${wirePreset}`, active.name);
  showSwitchToast(`已切换画质：${PRESET_NAMES[chosen] || chosen}`);
}

function showHome(message = "") {
  if (deskWall?.isOpen()) {
    deskWall.close({ silent: true });
  }
  setQualityMenuOpen(false);
  setShortcutsPanelOpen(false);
  displays.closeMenu();
  displayScale.closeMenu();
  displayScale.stopEdgePan();
  systemActions.closeMenu();
  captureTools.onSessionChange(null);
  telemetryHud.setActiveSession(null);
  resetDropOverlay();
  if (fullscreen.active) {
    void fullscreen.leave();
  }
  releaseInput();
  if (active?.picture) {
    active.picture.hidden = true;
  }
  active = null;
  curtain.render();
  displays.render();
  systemActions.render();
  renderCodecHud(null);
  renderViewOnlyHud(null);
  attachAudio(null);
  attachClipboard(null);
  attachFiles(null);
  attachInbox(null);
  remote.hidden = true;
  delete remote.dataset.hostOs;
  workspace.hidden = false;
  delete document.body.dataset.remote;
  if (message) {
    showError(message);
  }
  syncSessionVisibility();
  syncNativePipState();
  renderSessionTabs();
  hubAgent?.onActiveChanged();
  syncVideoCodecSettings();
  emitSessionChange();
}

const BG_PAUSE_DELAY_MS = 30000;
const BG_QUICK_PAUSE_MS = 15000;
const BG_TAB_SWITCH_PAUSE_MS = 180000;
const BG_NATIVE_LIMIT_MS = 8000;

function applyLowLatencyReceiverHints(receiver) {
  if (!receiver) {
    return;
  }
  try {
    if ("playoutDelayHint" in receiver) {
      receiver.playoutDelayHint = 0;
    }
    if ("jitterBufferTarget" in receiver) {
      receiver.jitterBufferTarget = 0;
    }
  } catch {
    // Ignore unsupported low-latency receiver hints.
  }
}

function syncSessionVisibility() {
  const pageHidden = document.visibilityState === "hidden";
  for (const s of sessions.values()) {
    const delegated = Boolean(hubAgent && !hubAgent.shouldAllowBackgroundPause(s));
    const inWall = Boolean(deskWall?.isSessionDisplayed(s));
    const shouldBeHidden = !delegated && !inWall && (s !== active || remote.hidden || pageHidden);
    const viewingOtherSession = !pageHidden && !remote.hidden && active !== null && active !== s;
    if (!shouldBeHidden) {
      clearTimeout(s.bgStandbyTimer);
      clearTimeout(s.bgPauseTimer);
      s.bgStandbyTimer = s.bgPauseTimer = 0;
      s.bgTabHold = false;
      if ((s.bgPaused || s.bgStandby) && s.recoveryTimer == null &&
          send(s.control, { type: "visibility", hidden: false })) {
        if (s.bgPaused) logClient("visibility", "resumed after background pause", s.name);
        s.bgPaused = s.bgStandby = false;
        applyLowLatencyReceiverHints(s.videoReceiver);
        applyLowLatencyReceiverHints(s.audioReceiver);
      }
      if (s.video?.paused && s.stream) {
        void s.video.play().catch(() => {});
      }
    } else if (s.hasFrame && s.backgroundPauseSupported && !s.bgPaused &&
        s.recoveryTimer == null && s.control?.readyState === "open") {
      if (s.bgPauseTimer && !(s.bgTabHold && !viewingOtherSession)) {
        continue;
      }
      clearTimeout(s.bgPauseTimer);
      s.bgPauseTimer = 0;
      const stillHidden = () => sessions.get(s.key) === s && s.recoveryTimer == null &&
        (!hubAgent || hubAgent.shouldAllowBackgroundPause(s)) &&
        (!deskWall || !deskWall.isSessionDisplayed(s)) &&
        (s !== active || remote.hidden || document.visibilityState === "hidden");
      const standby = () => {
        s.bgStandbyTimer = 0;
        if (stillHidden() && !s.bgPaused && !s.bgStandby) {
          s.bgStandby = send(s.control, { type: "visibility", hidden: true, standby: true });
        }
      };
      // Only negotiated peers understand standby. Older hosts would interpret
      // hidden:true alone as an immediate pause and tear down their encoder.
      const quickPause = s.backgroundMode === "quick-pause";
      if (!s.bgStandby && !s.bgStandbyTimer) {
        if (quickPause) {
          standby(); // Freeze adaptation, but never restart FFmpeg on quick tab switches.
        } else if (s.backgroundMode === "native-fps") {
          s.bgStandbyTimer = setTimeout(standby, BG_NATIVE_LIMIT_MS);
        }
      }
      const pauseDelay = viewingOtherSession && (quickPause || s.backgroundMode === "native-fps")
        ? BG_TAB_SWITCH_PAUSE_MS
        : (quickPause ? BG_QUICK_PAUSE_MS : BG_PAUSE_DELAY_MS);
      s.bgTabHold = Boolean(viewingOtherSession && pauseDelay === BG_TAB_SWITCH_PAUSE_MS);
      s.bgPauseTimer = setTimeout(() => {
        s.bgPauseTimer = 0;
        s.bgTabHold = false;
        if (stillHidden() && !s.bgPaused && send(s.control, { type: "visibility", hidden: true })) {
          s.bgPaused = true;
          logClient("visibility", "paused capture while hidden/minimized", s.name);
        }
      }, pauseDelay);
    }
  }
}

function activateSession(session) {
  if (deskWall?.isOpen()) {
    deskWall.close({ silent: true, activating: session });
  }
  const wasRemoteHidden = remote.hidden;
  setQualityMenuOpen(false);
  setShortcutsPanelOpen(false);
  displays.closeMenu();
  displayScale.closeMenu();
  systemActions.closeMenu();
  resetDropOverlay();
  if (!session || !sessions.has(session.key)) {
    return;
  }
  if (active === session && !remote.hidden) {
    sizePicture();
    syncNativePipState();
    if (canCapture() && document.hasFocus()) captureInput();
    return;
  }
  if (active && active !== session) {
    captureTools.onSessionChange(session);
    displayScale.clearPicture(active.picture);
  } else {
    displayScale.resetPan();
  }
  releaseInput();
  for (const s of sessions.values()) {
    if (s === session) {
      s.picture.hidden = false;
      if (!s.hasFrame) {
        s.picture.dataset.waiting = "true";
      } else {
        delete s.picture.dataset.waiting;
      }
    } else {
      s.picture.hidden = true;
    }
  }
  active = session;
  curtain.render();
  displays.render();
  displayScale.render();
  workspace.hidden = true;
  remote.hidden = false;
  document.body.dataset.remote = "true";
  renderCapabilityHints(session);

  loading.hidden = session.hasFrame;
  sessionBar.hidden = false;
  showStatus(session.statusLabel, session.statusLive);
  const hudStatsDisplay = (hudCodecPill && session.hudStatsText) ? session.hudStatsText : session.statsText;
  stats.textContent = hudStatsDisplay;
  stats.hidden = !hudStatsDisplay;
  renderQualityHud(session);
  syncTelemetry(session);
  syncVideoCodecSettings();

  attachClipboard(isEffectiveViewOnly(session) ? null : session.control, session);
  attachFiles(session);
  updateFiles(session, { supported: session.filesSupported, ready: session.hasFrame && session.control.readyState === "open" });
  attachInbox(session, desktopKey);
  updateInbox(session, { supported: session.fileReceiveSupported, ready: session.hasFrame && session.control.readyState === "open" });
  attachAudio(session);

  sizePicture();
  syncSessionVisibility();
  syncNativePipState();
  renderSessionTabs();
  hubAgent?.onActiveChanged();
  if (wasRemoteHidden && !fullscreen.active) {
    fullscreen.revealHud(3000);
  }
  if (canCapture() && document.hasFocus()) {
    captureInput();
  } else if (hubAgent?.isAIRunningOnSession(session) && document.hasFocus()) {
    screen.focus({ preventScroll: true });
  }
}

function postDisconnect(session) {
  if (session.id) {
    void fetch("/api/disconnect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      keepalive: true,
      body: JSON.stringify({ invite: session.invite, session: session.id }),
    }).catch(() => {});
  }
}

function endSession(session, message = "", focus = true, notifyHost = true) {
  if (!session || sessions.get(session.key) !== session) {
    return;
  }
  const wasActive = active === session;
  captureTools.onSessionEnded(session);
  telemetryHud.clearSession(session.key);
  session.localViewOnly = false;
  if (wasActive) {
    setQualityMenuOpen(false);
    displayScale.closeMenu();
    displayScale.clearPicture(session.picture);
    systemActions.closeMenu();
    resetDropOverlay();
    releaseInput();
  }
  const privateSession = curtain.protecting(session);
  if (privateSession && notifyHost && session.curtain.state !== "ending") {
    send(session.control, { type: "curtain-end" });
  }
  sessions.delete(session.key);
  curtain.dispose(session);
  displays.dispose(session);
  systemActions.dispose(session);
  session.reconnect?.finish(message && notifyHost && !privateSession && !session.requiresApproval ? "retry" : "stop");
  if (message) window.linzhuoPhoneHost?.resume?.lost(session.deviceId);
  detachClipboard(session.control);
  detachAudio(session);
  if (wasActive) {
    attachFiles(null);
    attachInbox(null);
  }
  clearTimeout(session.setupTimer);
  session.chroma444Watchdog?.cancel();
  session.h265Watchdog?.cancel();
  stopRecovery(session);
  clearTimeout(session.bgPauseTimer);
  clearTimeout(session.bgStandbyTimer);
  clearInterval(session.statsTimer);
  session.abort.abort();
  session.peer.close();
  if (notifyHost) {
    postDisconnect(session);
  }

  session.video.srcObject = null;
  session.picture.remove();
  syncHostViewerState();
  hubAgent?.onSessionsChanged();
  deskWall?.onSessionsChanged();
  syncVideoCodecSettings();
  logClient("session", `ended reason=${message || "manual"} remaining=${sessions.size}`, session.name, message ? "warn" : "info");

  if (deskWall?.isOpen()) {
    if (wasActive) {
      active = null;
    }
    renderSessionTabs();
    if (message) {
      showError(message);
    }
  } else if (wasActive) {
    active = null;
    const remaining = sessions.values().next().value;
    if (remaining) {
      activateSession(remaining);
      if (message) {
        showError(message);
        showSwitchToast(message, true);
      }
    } else {
      showHome(message);
      if (focus) {
        const next = document.querySelector(".device-card:not(:disabled)") || inviteField;
        next?.focus();
      }
    }
  } else {
    renderSessionTabs();
    if (message) {
      showError(message);
      if (active) {
        showSwitchToast(message, true);
      }
    }
  }
}

export function disconnectActiveSession() {
  if (!active) return false;
  disconnectSession(active, false);
  return true;
}

function disconnectSession(session, focus = true) {
  window.linzhuoPhoneHost?.resume?.forget();
  forgetReconnect(session.fingerprint);
  endSession(session, "", focus);
}

function endInterruptedSession(session, message) {
  if (sessions.get(session.key) !== session) return;
  const target = !curtain.protecting(session) && desktopKey && !phoneViewer() && active === session && sessions.size === 1
    ? manualReconnectTarget(session) : null;
  endSession(session, message);
  if (target) offerManualReconnect(errorMessage, target, reconnectNearby);
}

function enableInputWhenReady(session) {
  if (sessions.get(session.key) !== session || session.recoveryTimer != null ||
      !session.hasFrame || session.control.readyState !== "open") {
    return;
  }
  clearTimeout(session.setupTimer);
  window.linzhuoPhoneHost?.resume?.connected(session.deviceId);
  session.setupStage = "ready";
  session.reconnect?.ready(session);
  session.statusLabel = isMicActive(session) ? "已连接 · 语音已通" : "已连接";
  session.statusLive = true;
  readyClipboard(session.control);
  updateAudio(session, { ready: true });
  if (!session.statsTimer) {
    session.statsTimer = setInterval(() => void updateStats(session), 1500);
  }
  renderSessionTabs();
  hubAgent?.onSessionsChanged();
  if (active === session) {
    curtain.render();
  displays.render();
    loading.hidden = true;
    showStatus(session.statusLabel, true);
    updateFiles(session, { supported: session.filesSupported, ready: true });
    updateInbox(session, { supported: session.fileReceiveSupported, ready: true });
    sizePicture();
    syncNativePipState();
    emitSessionChange();
    if (!captured && document.hasFocus()) {
      captureInput();
    }
  }
}

function previousInbound(current, previous) {
  return current && previous && current.id === previous.id && current.ssrc === previous.ssrc
    && current.timestamp > previous.timestamp ? previous : null;
}

// WebRTC accumulates seconds per emitted frame (video) or sample (audio).
function jitterDelayMs(current, previous, field) {
  if (!previous || !Number.isFinite(previous[field]) || !Number.isFinite(current[field]) ||
      !Number.isFinite(previous.jitterBufferEmittedCount) || !Number.isFinite(current.jitterBufferEmittedCount)) {
    return -1;
  }
  const emitted = current.jitterBufferEmittedCount - previous.jitterBufferEmittedCount;
  const delay = current[field] - previous[field];
  return emitted > 0 && delay >= 0 ? Math.round(delay * 1000 / emitted) : -1;
}

// Only the visible desktop sets the shared clipboard bandwidth budget.
// Keep at most one loopback request in flight, independent of WebRTC input.
let clipboardQualityPending = false;
function reportClipboardQuality(sample) {
  if (!desktopKey || clipboardQualityPending || !clipboardTransfers()) return;
  clipboardQualityPending = true;
  void fetch("/api/host/clipboard/quality", {
    method: "POST",
    signal: timeoutSignal(2000),
    headers: { "Content-Type": "application/json", "X-LanRemote-Desktop": desktopKey },
    body: JSON.stringify(sample),
  }).catch(() => {}).finally(() => { clipboardQualityPending = false; });
}

async function updateStats(session) {
  if (session.bgPaused || session.statsPending) {
    return;
  }
  let report;
  session.statsPending = true;
  try {
    report = await session.peer.getStats();
  } catch {
    return;
  } finally {
    session.statsPending = false;
  }
  if (sessions.get(session.key) !== session || session.bgPaused) {
    return;
  }

  const entries = [...report.values()];
  const received = kind => entries.find(entry => entry.type === "inbound-rtp" && (entry.kind || entry.mediaType) === kind);
  const inbound = received("video");
  const audioInbound = received("audio");
  const transport = entries.find((entry) =>
    entry.type === "transport" && entry.selectedCandidatePairId
  );
  const pair = transport ? report.get(transport.selectedCandidatePairId) : undefined;
  const localCand = pair?.localCandidateId ? report.get(pair.localCandidateId) : undefined;

  const now = performance.now();
  const prev = previousInbound(inbound, session.prevStats?.inbound);
  const prevAudio = previousInbound(audioInbound, session.prevStats?.audioInbound);
  const dt = prev ? (inbound.timestamp - prev.timestamp) / 1000 : 0;
  const bytesRx = inbound?.bytesReceived ?? 0;
  const pktsRx = inbound?.packetsReceived ?? 0;
  const pktsLost = inbound?.packetsLost ?? 0;
  const rtxPkts = inbound?.retransmittedPacketsReceived ?? 0;
  const decoded = inbound?.framesDecoded ?? 0;
  const keyframes = inbound?.keyFramesDecoded ?? 0;
  const dropped = inbound?.framesDropped ?? 0;
  const freezes = inbound?.freezeCount ?? 0;
  const nackCount = inbound?.nackCount ?? 0;
  const pliCount = inbound?.pliCount ?? 0;
  const decImpl = typeof inbound?.decoderImplementation === "string" ? inbound.decoderImplementation : "";

  if (!session.hasFrame && session.video.videoWidth > 0 && session.video.videoHeight > 0) {
    markFrameReady(session);
  }

  let fps = Number.isFinite(inbound?.framesPerSecond) ? Math.round(inbound.framesPerSecond) : null;
  let mbps = null;
  let dDecoded = 0;
  let dPkts = 0;
  const jbMs = jitterDelayMs(inbound, prev, "jitterBufferDelay");
  const jbMinMs = jitterDelayMs(inbound, prev, "jitterBufferMinimumDelay");
  const jbTargetMs = jitterDelayMs(inbound, prev, "jitterBufferTargetDelay");
  const audioJbMs = jitterDelayMs(audioInbound, prevAudio, "jitterBufferDelay");
  if (!session.audioPacketsReported && audioInbound?.packetsReceived > 0) {
    session.audioPacketsReported = true;
    logClient("audio", "remote audio packets received", session.name);
  }
  let decMs = -1;
  if (prev && dt > 0) {
    dDecoded = Math.max(0, decoded - (prev.framesDecoded ?? 0));
    dPkts = Math.max(0, pktsRx - (prev.packetsReceived ?? 0));
    if (fps === null || (dDecoded === 0 && fps > 0)) {
      fps = Math.round(dDecoded / dt);
    }
    mbps = ((Math.max(0, bytesRx - (prev.bytesReceived ?? 0)) * 8) / dt / 1_000_000);
    const decodeTime = inbound.totalDecodeTime - prev.totalDecodeTime;
    if (dDecoded > 0 && Number.isFinite(decodeTime) && decodeTime >= 0) {
      decMs = Math.round(decodeTime * 1000 / dDecoded);
    }
  }
  session.prevStats = { inbound, audioInbound };

  const proto = (localCand?.protocol || "udp").toUpperCase();
  const rttMs = Number.isFinite(pair?.currentRoundTripTime) ? Math.round(pair.currentRoundTripTime * 1000) : -1;
  if (session.audioReceiver && audioJbMs >= 80 && rttMs >= 0 && rttMs <= 25 &&
      (!session.lastAudioHintAt || now - session.lastAudioHintAt >= 10000)) {
    session.lastAudioHintAt = now;
    applyLowLatencyReceiverHints(session.audioReceiver);
  }
  const res = session.video.videoWidth && session.video.videoHeight
    ? `${session.video.videoWidth}×${session.video.videoHeight}`
    : "等待画面";
  const codecStat = inbound?.codecId ? report.get(inbound.codecId) : undefined;
  const observedCodec = normalizeCodecName(codecStat?.mimeType);
  if (observedCodec) {
    session.activeCodec = observedCodec;
  }
  const codecHud = evaluateCodecHudState(session);
  const codecBadge = codecHud.badge || formatCodecBadge(session.activeCodec, session.activeChroma);
  const parts = [`${proto} ${linkSummary(session)}`, codecBadge, res];
  if (fps !== null) {
    parts.push(`${fps} FPS`);
  }
  if (rttMs >= 0) {
    parts.push(`${rttMs} ms`);
  }
  const delayText = ms => ms >= 0 ? `${ms}ms` : "—";
  parts.push(`视频缓冲 ${delayText(jbMs)}（最低 ${delayText(jbMinMs)} · 目标 ${delayText(jbTargetMs)}）`);
  if (audioInbound) parts.push(`音频缓冲 ${delayText(audioJbMs)}`);
  if (decMs >= 0) {
    parts.push(`解码 ${decMs}ms`);
  }
  if (mbps !== null) {
    const adaptNotes = [];
    if (session.capKbps && session.maxKbps && session.capKbps < session.maxKbps) {
      adaptNotes.push(`上限 ${(session.capKbps / 1000).toFixed(1)}`);
    }
    if (session.perfLevel > 0) {
      adaptNotes.push("自动降载");
    }
    const cap = adaptNotes.length ? `（${adaptNotes.join(" · ")}）` : "";
    parts.push(`${mbps.toFixed(1)} Mbps${cap}`);
  }
  parts.push(`丢包 ${pktsLost}`);
  if (rtxPkts > 0) {
    parts.push(`重传 ${rtxPkts}`);
  }
  const stalled = prev && ((dPkts > 20 && dDecoded === 0) || (decoded === 0 && pktsRx > 0));
  if (stalled) {
    parts.push(`解码卡住(收包${pktsRx}/解${decoded}/关键帧${keyframes})`);
  }

  const using444 = session.activeChroma === "444" || session.chroma444Requested;
  if (using444 && !session.chroma444FallbackTriggered && !session.bgPaused && !document.hidden) {
    if (!session.hasFrame && pktsRx > 25 && decoded === 0) {
      trigger444Fallback(session, "chroma444-zero-decoded", `${session.name}：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0`);
      return;
    }
    if (stalled && dPkts > 20 && dDecoded === 0) {
      session.chroma444StallCount = (session.chroma444StallCount || 0) + 1;
      if (session.chroma444StallCount >= 2) {
        trigger444Fallback(session, "chroma444-decode-stalled", `${session.name}：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0`);
        return;
      }
    } else if (dDecoded > 0) {
      session.chroma444StallCount = 0;
    }
  }

  const usingH265 = !using444 && (session.activeCodec === "h265" || session.negotiatedCodec === "h265");
  if (usingH265 && !session.h265FallbackTriggered && !session.bgPaused && !document.hidden) {
    if (!session.hasFrame && pktsRx > 25 && decoded === 0) {
      triggerH265Fallback(session, "h265-zero-decoded", `${session.name}：H.265 解码异常，已自动切换为 H.264`);
      return;
    }
    if (stalled && dPkts > 20 && dDecoded === 0) {
      session.h265StallCount = (session.h265StallCount || 0) + 1;
      if (session.h265StallCount >= 2) {
        triggerH265Fallback(session, "h265-decode-stalled", `${session.name}：H.265 解码卡顿，已自动切换为 H.264`);
        return;
      }
    } else if (dDecoded > 0) {
      session.h265StallCount = 0;
    }
  }

  const shortValues = [];
  const hudShortValues = [];
  if (session.video.videoWidth && session.video.videoHeight) {
    const dim = `${session.video.videoWidth}×${session.video.videoHeight}`;
    shortValues.push(codecBadge);
    shortValues.push(dim);
    hudShortValues.push(dim);
  } else if (fps !== null) {
    shortValues.push(codecBadge);
  }
  if (fps !== null) {
    shortValues.push(`${fps} FPS`);
    hudShortValues.push(`${fps} FPS`);
  }
  if (rttMs >= 0) {
    shortValues.push(`${rttMs} ms`);
    hudShortValues.push(`${rttMs} ms`);
  }
  session.lastFps = fps;
  session.lastRttMs = rttMs;
  session.lastMbps = mbps;
  session.statsText = shortValues.join(" · ");
  session.hudStatsText = hudShortValues.join(" · ");
  deskWall?.onStatsUpdated(session);
  const sender = session.senderStats && performance.now()-session.senderStats.at < 6000 ? session.senderStats : null;
  const health = streamHealth({
    received:dPkts, lost:Math.max(0,pktsLost-(prev?.packetsLost ?? pktsLost)), rtt:rttMs,
    decode:decMs, stalled, sender, elapsed:dt, dropped:dropped>(prev?.framesDropped ?? dropped)
  });
  const lossText = health.loss === null ? "采样中" : health.loss.toFixed(2)+"%";
  const backend = sender ? "发送 "+sender.txFPS+" FPS · 编码 "+(sender.encoder || "未报告") : "被控端未报告编码统计";
  session.telemetryText = [parts.join(" · "),backend+" · 解码 "+(decImpl || "未报告"),
    "本次采样丢包率 "+lossText+(health.warning ? " · "+health.warning : "")].join("\n");
  session.telemetryWarn = Boolean(health.warning || stalled);
  telemetryHud.record(session.key, {
    timestamp: Date.now(),
    fps,
    rtt: rttMs >= 0 ? rttMs : null,
    bitrateMbps: mbps !== null ? Number(mbps.toFixed(2)) : null,
    lossPct: health.loss !== null ? Number(health.loss.toFixed(2)) : null,
    decodeMs: decMs >= 0 ? decMs : null,
    codec: session.activeCodec || observedCodec || "h264",
    chroma: session.activeChroma || codecHud.chroma || "420",
    encoder: sender?.encoder || "",
    decoder: decImpl || "",
    resolution: session.video?.videoWidth && session.video?.videoHeight
      ? `${session.video.videoWidth}×${session.video.videoHeight}`
      : "",
    targetFPS: Number.isFinite(sender?.targetFPS) && sender.targetFPS > 0 ? sender.targetFPS : null,
    senderTxFPS: Number.isFinite(sender?.txFPS) && sender.txFPS >= 0 ? sender.txFPS : null,
    viewerLink: session.viewerLink || "",
    hostLink: session.hostLink || "",
    candidateType: localCand?.candidateType || "",
    protocol: proto,
    linkSummary: linkSummary(session),
    jitterBufferMs: jbMs >= 0 ? jbMs : null,
    audioJitterBufferMs: audioJbMs >= 0 ? audioJbMs : null,
    capMbps: session.capKbps > 0 ? Number((session.capKbps / 1000).toFixed(1)) : null,
    maxMbps: session.maxKbps > 0 ? Number((session.maxKbps / 1000).toFixed(1)) : null,
    perfLevel: session.perfLevel || 0,
    stalled: Boolean(stalled),
    healthWarning: health.warning || (stalled ? "解码暂时卡住，等待关键帧恢复" : ""),
    deviceName: session.name || "",
  }, { deferRender: active === session });
  qualityForDevice(session.deviceId, health.warning || session.statsText);

  if (active === session) {
    const hudStatsDisplay = (hudCodecPill && session.hudStatsText) ? session.hudStatsText : session.statsText;
    stats.textContent = hudStatsDisplay;
    stats.hidden = !hudStatsDisplay;
    renderCodecHud(session);
    syncTelemetry(session);
    if (session.hasFrame && !document.hidden && prev && dt > 0 && dt <= 5) {
      reportClipboardQuality({
        rttMs,
        bufferMs: jbMs < 0 ? -1 : Math.max(0, jbMs - Math.max(0, jbMinMs)),
        received: dPkts,
        lost: Math.max(0, pktsLost - (prev.packetsLost ?? pktsLost)),
        dropped: dropped > (prev.framesDropped ?? dropped),
        stalled: Boolean(stalled || freezes > (prev.freezeCount ?? freezes)),
      });
    }
    if (stalled) {
      if (cursorHidden) {
        setCursorHidden(false);
      } else if (session.localCursorSupported) {
        applyRemoteCursor(session);
      }
    } else if (session.localCursorSupported) {
      applyRemoteCursor(session);
    }
  }

  // Report viewer-side WebRTC stats back to the host log every ~2.5s (or immediately when stalled).
  if (session.control.readyState === "open" && (!session.lastTelemetrySent || now - session.lastTelemetrySent >= 2400 || stalled)) {
    session.lastTelemetrySent = now;
    send(session.control, {
      type: "telemetry",
      proto,
      res,
      fps: fps ?? 0,
      rxPkts: pktsRx,
      lost: pktsLost,
      rtx: rtxPkts,
      decoded,
      kf: keyframes,
      dropped,
      freezes,
      rttMs,
      mbps: mbps !== null ? Number(mbps.toFixed(1)) : 0,
      nack: nackCount,
      pli: pliCount,
      dec: decImpl,
      rs: session.video.readyState,
      paused: Boolean(session.video.paused),
      hidden: Boolean((session.picture.hidden || session.picture.dataset.waiting === "true") && !deskWall?.isSessionDisplayed(session)),
      playErr: session.playError || "",
      link: session.viewerLink || "",
      jbMs,
      jbMinMs,
      jbTargetMs,
      audioJbMs,
      decMs,
    });
  }
}

function enterSetupStage(session, stage, label) {
  if (sessions.get(session.key) !== session || session.setupStage === stage || session.setupStage === "ready") {
    return;
  }
  clearTimeout(session.setupTimer);
  session.setupStage = stage;
  session.statusLabel = label;
  if (active === session) {
    showStatus(label);
  }
  session.setupTimer = setTimeout(() => {
    endSession(session, `${session.name}：${stage === "approval" ? "等待被控端确认超时" : connectionProblem(session)}`);
  }, stage === "approval" ? 45000 : 25000);
}

function monitorSession(session) {
  session.peer.addEventListener("iceconnectionstatechange", () => {
    if (sessions.get(session.key) !== session) {
      return;
    }
    const state = session.peer.iceConnectionState;
    if (state === "failed" || state === "disconnected" || state === "closed") {
      logClient("webrtc", `iceConnectionState=${state}`, session.name, state === "failed" ? "error" : "warn");
    }
  });
  session.peer.addEventListener("connectionstatechange", () => {
    if (sessions.get(session.key) !== session) {
      return;
    }
    logClient("webrtc", `connectionState=${session.peer.connectionState} ice=${session.peer.iceConnectionState}`, session.name);
    switch (session.peer.connectionState) {
      case "connected":
        stopRecovery(session);
        syncSessionVisibility();
        enterSetupStage(session, "media", "WebRTC 已连通，等待远程画面");
        if (session.hasFrame) {
          session.statusLabel = isMicActive(session) ? "已连接 · 语音已通" : "已连接";
        }
        session.statusLive = session.hasFrame;
        if (!session.statsTimer) {
          session.statsTimer = setInterval(() => void updateStats(session), 1200);
          setTimeout(() => void updateStats(session), 600);
        }
        if (active === session) {
          showStatus(session.statusLabel, session.statusLive);
          syncNativePipState();
        }
        if (session.hasFrame) {
          enableInputWhenReady(session);
        } else if (session.activeChroma === "444" || session.chroma444Requested) {
          session.h265Watchdog?.cancel();
          session.chroma444Watchdog?.arm();
        } else if (session.negotiatedCodec === "h265") {
          session.h265Watchdog?.arm();
        }
        deskWall?.onSessionsChanged();
        break;
      case "disconnected":
        if (curtain.protecting(session)) {
          curtain.finish(session);
          return;
        }
        if (active === session) {
          releaseInput();
          resetDropOverlay();
          showStatus("连接中断，等待恢复（最多 5 秒）");
          syncNativePipState();
        }
        session.lastControlSequence = 0;
        session.statusLabel = "连接中断，等待恢复（最多 5 秒）";
        session.statusLive = false;
        readyClipboard(session.control, false);
        updateAudio(session, { ready: false });
        if (active === session) {
          updateFiles(session, { ready: false });
          updateInbox(session, { ready: false });
        }
        startRecovery(session, () => endInterruptedSession(session, `${session.name} 连接已中断`));
        deskWall?.onSessionsChanged();
        break;
      case "failed":
        endInterruptedSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name}：${connectionProblem(session)}`);
        break;
      case "closed":
        endInterruptedSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name} 远程连接已关闭`);
        break;
    }
  });

  session.peer.addEventListener("track", (event) => {
    if (!sessions.has(session.key)) {
      return;
    }
    if (event.receiver) {
      applyLowLatencyReceiverHints(event.receiver);
    }
    if (event.track.kind === "audio") {
      session.audioReceiver = event.receiver || null;
      receiveAudio(session, event.track, event.receiver);
    } else if (event.track.kind === "video") {
      session.videoReceiver = event.receiver || null;
      session.stream = new MediaStream([event.track]);
      session.video.srcObject = session.stream;
      hubAgent?.onSessionsChanged();
      deskWall?.onSessionsChanged();
      void session.video.play().catch((err) => {
        session.playError = err instanceof Error ? err.message : String(err || "play failed");
      });
    }
  });

  session.control.addEventListener("open", () => {
    logClient("webrtc", "control DataChannel open", session.name);
    enableInputWhenReady(session);
  });
  session.control.addEventListener("close", () => {
    logClient("webrtc", `control DataChannel closed updating=${Boolean(session.updating)}`, session.name, session.updating ? "info" : "warn");
    const problem = session.setupStage === "media" ? "WebRTC 控制通道在会话就绪前关闭。" : connectionProblem(session);
    endInterruptedSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name}：${problem}`);
  });
  session.control.addEventListener("message", (event) => {
    if (sessions.get(session.key) !== session || typeof event.data !== "string" || event.data.length > 60 * 1024) {
      return;
    }
    try {
      const message = JSON.parse(event.data);
      if (hubAgent?.handleControlMessage(session, message, event.data)) {
        return;
      }
      if (message.type === "curtain-state") {
        curtain.receive(session, message);
      } else if (message.type === "displays" || message.type === "display-result") {
        displays.receive(session, message);
      } else if (message.type === "host-updating") {
        queueHostUpdatingReconnect(
          session,
          typeof message.version === "string" ? message.version : "",
          typeof message.message === "string" ? message.message : "",
        );
      } else if (message.type === "error" && typeof message.message === "string") {
        endSession(session, message.message, true, false);
      } else if (message.type === "file-inbox-changed") {
        fileInboxChanged(session);
      } else if (message.type === "sas-result" && typeof message.message === "string" && active === session) {
        showSwitchToast(message.message, message.ok !== true);
      } else if (message.type === "system-action-result") {
        systemActions.receive(session, message);
      } else if (message.type === "audio-error") {
        audioError(session, message.message);
      } else if (message.type === "mic-error") {
        micError(session, message.message, typeof message.reason === "string" ? message.reason : "");
      } else if (message.type === "video-stats") {
        session.senderStats = {
          encoder: typeof message.encoder === "string" ? message.encoder.slice(0,48) : "",
          txFPS: Number(message.txFPS), targetFPS: Number(message.targetFPS), gaps: Number(message.gaps), at: performance.now()
        };
      } else if (message.type === "stream") {
        session.capKbps = Number(message.kbps) || 0;
        session.maxKbps = Number(message.maxKbps) || 0;
        session.bitrateLevel = Number(message.bitrateLevel) || 0;
        session.perfLevel = Number(message.perfLevel) || 0;
        if (typeof message.autoMode === "boolean") {
          session.autoMode = message.autoMode;
        }
        if (typeof message.preset === "string" && message.preset) {
          session.preset = normalizePresetKey(message.preset);
        }
        if (typeof message.hostLink === "string") {
          session.hostLink = message.hostLink;
        }
        if (typeof message.activeCodec === "string" && message.activeCodec) {
          session.activeCodec = normalizeCodecName(message.activeCodec) || session.activeCodec || "h264";
        }
        if (typeof message.hevcSupported === "boolean") {
          session.hevcSupported = message.hevcSupported;
        }
        handleNegotiatedChroma(session, message.activeChroma, message.chroma444Supported);
        if (typeof message.highRefresh120 === "boolean") {
          session.highRefresh120 = message.highRefresh120;
        }
        if (typeof message.reason === "string" && message.reason && !message.reason.includes("手动")) {
          logClient("adapt", `${message.width || "?"}x${message.height || "?"}@${message.fps || "?"}fps ${session.capKbps}kbps (${message.reason})`, session.name);
        }
        if (active === session) {
          renderQualityHud(session);
        }
      } else if (message.type === "codec-fallback") {
        if (normalizeChromaMode(message.from) === "444") {
          const fallbackMsg = typeof message.message === "string" && message.message.trim()
            ? message.message.trim()
            : `${session.name}：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0`;
          trigger444Fallback(session, "host-444-unavailable", fallbackMsg);
        } else {
          const fallbackMsg = typeof message.message === "string" && message.message.trim()
            ? message.message.trim()
            : "被控端硬件 H.265 编码不可用，正在自动回退至 H.264…";
          triggerH265Fallback(session, "host-hevc-unavailable", fallbackMsg);
        }
      } else if (message.type === "uipi-blocked" && typeof message.message === "string") {
        const hint = message.message.trim();
        if (hint) {
          logClient("input", `UIPI blocked: ${hint}`, session.name, "warn");
          if (active === session) {
            showSwitchToast(hint, true, 8500);
          }
        }
      } else if (message.type === "cursor") {
        session.remoteCursor = normalizeRemoteCursor(message);
        if (active === session) {
          applyRemoteCursor(session);
        }
      } else if (message.type === "net-hint") {
        const hint = typeof message.message === "string" ? message.message.trim() : "";
        if (hint) {
          logClient("adapt", `网络体检建议: ${hint}`, session.name);
          if (active === session) {
            showSwitchToast(hint, false, 8000);
          }
        }
      } else if (message.type === "capabilities" || message.type === "clipboard-result" || message.type === "clipboard-result-chunk") {
        if (message.type === "capabilities") {
          // The phone shell has a signaling bridge, with no desktop clipboard or file endpoints.
          if (phoneViewer()) {
            message.files = false;
            message.fileReceive = false;
            message.clipboardAnchor = false;
            message.clipboardFiles = false;
            message.mic = false;
          }
          // Desktop hosts can omit input. A phone must explicitly grant control.
          if ((message.hostOS ?? session.hostOS) === "android") {
            message.input = message.input === true;
          }
          if (typeof message.input === "boolean") {
            const wasViewOnly = session.inputSupported === false;
            session.inputSupported = message.input;
            if (!message.input) {
              detachClipboard(session.control);
              if (active === session && captured) {
                if (pressedKeys.size || pressedButtons.size) releaseChannelInput(session.control, true);
                clearInputCapture();
              }
            } else if (wasViewOnly) {
              prepareClipboard(session.control, session);
              if (active === session && !isEffectiveViewOnly(session)) {
                attachClipboard(session.control, session);
              }
              readyClipboard(session.control, session.hasFrame && session.recoveryTimer == null);
            }
          }
          if (typeof message.hostLink === "string") {
            session.hostLink = message.hostLink;
          }
          if (typeof message.hostOS === "string") {
            session.hostOS = message.hostOS;
          }
          const android = session.hostOS === "android" && message.input === true;
          const epoch = android && Number.isSafeInteger(message.androidGestureEpoch)
            && message.androidGestureEpoch > 0 ? message.androidGestureEpoch : 0;
          if (active === session && (session.androidGestureEpoch || 0) !== epoch) {
            clearMobileTouches();
          }
          session.androidGestureEpoch = epoch;
          session.androidLandscape = epoch ? message.androidLandscape : undefined;
          session.androidRecents = android && message.androidRecents === true;
          if (!epoch) session.remotePinch = false;
          session.liveQualitySupported = message.liveQuality === true;
          session.hevcSupported = message.hevcSupported === true;
          session.highRefresh120 = message.highRefresh120 === true;
          if (typeof message.activeCodec === "string" && message.activeCodec) {
            session.activeCodec = normalizeCodecName(message.activeCodec) || "h264";
          }
          handleNegotiatedChroma(session, message.activeChroma, message.chroma444Supported === true);
          session.serviceMode = message.serviceMode === true;
          session.systemActionsSupported = message.systemActionsSupported === true;
          session.sasSupported = typeof message.sasSupported === "boolean"
            ? message.sasSupported
            : message.serviceMode === true;
          if (!phoneViewer()) {
            curtain.capabilities(session, message);
            displays.capabilities(session, message);
          }
          session.backgroundPauseSupported = message.backgroundPause === true;
          session.backgroundMode = message.backgroundMode;
          session.localCursorSupported = message.localCursor === true && !phoneViewer();
          session.positionedWheel = message.positionedWheel === true;
          session.filesSupported = message.files === true;
          session.fileReceiveSupported = message.fileReceive === true;
          session.fileInboxEvents = session.fileReceiveSupported && message.fileInboxEvents === true;
          session.fileStream = (session.filesSupported || session.fileReceiveSupported) && message.fileStream === true;
          session.capabilitiesReceived = true;
          session.hubTrustSupported = message.hubTrust === true;
          session.wallModeSupported = message.wallMode === true;
          session.foregroundGuardSupported = message.foregroundGuard === true;
          session.mcpFilesSupported = message.mcpFiles === true;
          session.mcpFileStreamSupported = message.mcpFileStream === true;
          session.mcpWindowsSupported = message.mcpWindows === true;
          session.multiDisplaySupported = message.multiDisplay === true;
          session.clipboardSupported = message.clipboard === true;
          session.clipboardWriteSupported = message.clipboardWrite === true || message.clipboardWriteOnly === true;
          session.clipboardWriteOnlySupported = message.clipboardWriteOnly === true;
          session.clipboardFilesSupported = message.clipboardFiles === true;
          session.micSupported = message.mic === true;
          syncSessionVisibility();
          if (active === session) {
            renderCapabilityHints(session);
            renderQualityHud(session);
            updateFiles(session, { supported: session.filesSupported });
            updateInbox(session, { supported: session.fileReceiveSupported });
            syncNativePipState();
          }
          updateAudio(session, {
            supported: message.audio === true,
            micSupported: message.mic === true,
            micDevice: typeof message.micDevice === "string" ? message.micDevice : "",
            micProblem: typeof message.micProblem === "string" ? message.micProblem : "",
          });
          hubAgent?.onSessionsChanged();
          deskWall?.onSessionsChanged();
        }
        clipboardMessage(session.control, message, event.data);
      }
    } catch {
      // Ignore unknown control messages.
    }
  });
}

function handleNegotiatedChroma(session, rawChroma, supportedFlag) {
  if (typeof supportedFlag === "boolean") {
    session.chroma444Supported = supportedFlag;
  }
  const hasChroma = typeof rawChroma === "string" && rawChroma.trim() !== "";
  if (!hasChroma && !session.chroma444Requested) {
    return;
  }
  const nextChroma = hasChroma ? (normalizeChromaMode(rawChroma) || "420") : "420";
  session.activeChroma = nextChroma;
  if (nextChroma === "444") {
    session.chroma444Unavailable = false;
    session.chroma444FallbackReason = "";
    session.h265Watchdog?.cancel();
    if (!session.hasFrame && session.peer.connectionState === "connected") {
      session.chroma444Watchdog?.arm();
    }
    clear444FallbackNote(session.key);
  } else {
    const wanted444 = Boolean(session.chroma444Attempted || session.chroma444Requested);
    session.chroma444Requested = false;
    session.chroma444Watchdog?.cancel();
    if (!session.hasFrame && session.negotiatedCodec === "h265" && session.peer.connectionState === "connected") {
      session.h265Watchdog?.arm();
    }
    if (wanted444 && !session.chroma444FallbackTriggered) {
      session.chroma444Unavailable = true;
      session.chroma444FallbackReason = session.chroma444Supported === false
        ? "host-444-unsupported"
        : "host-420-negotiated";
      remember444FallbackNote(session.key, session.chroma444FallbackReason);
      if (!session.chroma444NoticeShown && active === session) {
        session.chroma444NoticeShown = true;
        showSwitchToast(
          `${session.name}：已尝试 4:4:4 原色，但当前浏览器内核或对方显卡不支持 4:4:4 硬件编解码，已自动保持 4:2:0`,
          false,
          6000,
        );
      }
    }
  }
  syncVideoCodecSettings();
}

function getCodecTargetSession() {
  if (active && sessions.has(active.key)) {
    return active;
  }
  for (const s of sessions.values()) {
    if (s && !s.updating) {
      return s;
    }
  }
  return null;
}

function reconnectActiveSessionForCodecChange() {
  const target = getCodecTargetSession();
  if (!target) {
    return false;
  }
  const wasInWall = Boolean(deskWall?.isOpen());
  const retryInvite = target.invite;
  const retryPreset = target.preset || presetField.value;
  const retryMeta = {
    deviceId: target.deviceId,
    name: target.name,
    rawName: target.rawName,
    mac: target.mac,
    address: target.address,
    background: wasInWall,
    codecReconnect: true,
  };
  logClient("codec", "reconnecting active session to apply codec/chroma settings", target.name);
  if (active === target && !wasInWall) {
    showSwitchToast(`正在重连 ${target.name} 以应用编解码设置…`, false, 3000);
  }
  endSession(target, "", false);
  void connect(retryInvite, retryPreset, retryMeta).catch((err) => {
    if (target.deviceId && reconnectNearby(target.deviceId, retryPreset)) {
      return;
    }
    showError(err?.message || "重连应用编解码设置失败");
  });
  return true;
}

function linkLabel(link) {
  switch (link) {
    case "wifi":
      return "Wi-Fi";
    case "wired":
      return "有线";
    case "virtual":
      return "虚拟网卡";
    case "vpn":
      return "私有组网";
    case "routed":
      return "跨网段";
    default:
      return "";
  }
}

function linkSummary(session) {
  const local = linkLabel(session.viewerLink);
  const remote = linkLabel(session.hostLink);
  if (local && remote) {
    return `本机${local}⇄对方${remote}`;
  }
  if (local || remote) {
    return local ? `本机${local}` : `对方${remote}`;
  }
  return "LAN";
}

async function detectViewerLink(session) {
  try {
    const response = await fetch("/api/link", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      signal: timeoutSignal(800),
      body: JSON.stringify({ invite: session.invite }),
    });
    if (response.ok) {
      const result = await response.json();
      if (typeof result?.link === "string") {
        session.viewerLink = result.link;
      }
    }
  } catch {
    // Older desktop shells or CLI builds may not expose link detection.
  }
}

function deriveName(invite, fallback) {
  if (fallback) {
    return fallback;
  }
  try {
    return new URL(invite).hostname || "远程电脑";
  } catch {
    return "远程电脑";
  }
}

async function connect(invite, preset, meta = {}) {
  if (!globalThis.RTCPeerConnection) {
    throw new Error("此浏览器无法使用 WebRTC，请用最新版 Chrome、Edge 或 Safari 打开");
  }
  const fingerprint = pairingFingerprint(invite);
  const key = meta.deviceId || fingerprint || invite;
  if (sessions.has(key)) {
    const existing = sessions.get(key);
    if (meta.reconnect) {
      meta.reconnect.finish("stop");
      return existing;
    }
    if (!meta.background) {
      activateSession(existing);
    }
    return existing;
  }
  if (!meta.reconnect) forgetReconnect(fingerprint);

  const peer = new RTCPeerConnection({ iceServers: [], bundlePolicy: "max-bundle" });
  const picture = document.createElement("div");
  picture.className = "picture";
  picture.dataset.waiting = "true";
  const video = document.createElement("video");
  video.autoplay = true;
  video.muted = true;
  video.playsInline = true;
  video.disablePictureInPicture = true;
  picture.append(video);
  screenStage.append(picture);

  const session = {
    key,
    reconnect: meta.reconnect,
    deviceId: meta.deviceId || "",
    fingerprint,
    mac: meta.mac || "",
    address: meta.address || "",
    preset: normalizePresetKey(preset),
    autoMode: preset === "auto" || preset === "auto-wifi",
    liveQualitySupported: false,
    hevcSupported: false,
    chroma444Supported: false,
    highRefresh120: false,
    activeCodec: "h264",
    negotiatedCodec: "h264",
    activeChroma: "420",
    h265Requested: false,
    h265FallbackTriggered: false,
    h265StallCount: 0,
    h265Watchdog: null,
    chroma444Requested: false,
    chroma444Attempted: false,
    chroma444Unavailable: false,
    chroma444FallbackTriggered: false,
    chroma444FallbackReason: meta.fallback444Reason || "",
    chroma444NoticeShown: false,
    chroma444StallCount: 0,
    chroma444Watchdog: null,
    force420: Boolean(meta.force420),
    codecReconnect: Boolean(meta.codecReconnect),
    codecReconnectNoticed: false,
    serviceMode: false,
    systemActionsSupported: false,
    sasSupported: false,
    backgroundPauseSupported: false,
    backgroundMode: "",
    localCursorSupported: false,
    remoteCursor: { shape: "default" },
    bgStandby: false,
    bgStandbyTimer: 0,
    bgPaused: false,
    bgPauseTimer: 0,
    bgTabHold: false,
    bitrateLevel: 0,
    perfLevel: 0,
    rawName: deriveName(invite, meta.rawName || meta.name),
    name: deriveName(invite, meta.name),
    peer,
    invite,
    endpoint: pairingEndpoint(invite),
    picture,
    video,
    abort: new AbortController(),
    control: peer.createDataChannel("control"),
    pointer: peer.createDataChannel("pointer", { ordered: false, maxRetransmits: 0 }),
    sequence: 0,
    lastControlSequence: 0,
    hasFrame: false,
    updating: false,
    statusLabel: "正在连接",
    statusLive: false,
    statsText: "",
    hudStatsText: "",
    playError: "",
    viewerLink: "",
    hostLink: "",
    capKbps: 0,
    maxKbps: 0,
    lastTelemetrySent: 0,
    filesSupported: false,
    fileReceiveSupported: false,
    wallModeSupported: false,
    wallModeActive: false,
    localViewOnly: false,
    isBackground: Boolean(meta.background),
  };

  for (const ev of ["playing", "loadeddata", "canplay", "resize"]) {
    video.addEventListener(ev, () => markFrameReady(session));
  }

  sessions.set(key, session);
  prepareClipboard(session.control, session);
  prepareAudio(session);
  logClient("connect", `start preset=${preset} sessions=${sessions.size}`, session.name);
  syncHostViewerState();
  monitorSession(session);
  if (meta.reconnect) {
    meta.reconnect.signal.addEventListener("abort", () => endSession(session, "", false), { once: true });
  }
  if (meta.background || (meta.reconnect && active)) {
    session.picture.hidden = true;
    renderSessionTabs();
  } else {
    activateSession(session);
  }
  hubAgent?.onSessionsChanged();
  deskWall?.onSessionsChanged();
  enterSetupStage(session, "local", "正在准备本机 WebRTC 连接");
  showError();

  try {
    const transceiver = peer.addTransceiver("video", { direction: "recvonly" });
    // The audio m-line is sendrecv without a track: the controller microphone
    // is attached later with replaceTrack only when voice input is switched on,
    // so connecting never opens (or switches modes on) the local audio device.
    const audioTransceiver = peer.addTransceiver("audio", { direction: phoneViewer() ? "recvonly" : "sendrecv" });
    updateAudio(session, { micSender: audioTransceiver.sender });
    const audioCaps = globalThis.RTCRtpSender?.getCapabilities?.("audio");
    if (audioCaps && audioTransceiver.setCodecPreferences) {
      const opusOnly = audioCaps.codecs.filter((codec) => codec.mimeType.toLowerCase() === "audio/opus");
      if (opusOnly.length) {
        try {
          audioTransceiver.setCodecPreferences(opusOnly);
        } catch {
          // Keep default audio codecs if preference filtering is unsupported.
        }
      }
    }
    const capabilities = globalThis.RTCRtpReceiver?.getCapabilities?.("video");
    const wantH265 = shouldRequestH265({ deviceKey: key, forceH264: meta.forceH264, capabilities });
    const want444 = shouldRequest444({ deviceKey: key, force420: meta.force420 });
    const codecPref = prioritizeOfferCodec(transceiver, wantH265, capabilities);
    session.h265Requested = codecPref.h265Requested;
    session.chroma444Requested = want444;
    session.chroma444Attempted = want444;
    session.chroma444Watchdog = create444Watchdog({
      timeoutMs: CHROMA444_WATCHDOG_MS,
      onTrip: (reason) => {
        trigger444Fallback(session, reason, `${session.name}：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0`);
      },
    });
    session.h265Watchdog = createH265Watchdog({
      timeoutMs: HEVC_WATCHDOG_MS,
      onTrip: (reason) => {
        triggerH265Fallback(session, reason, `${session.name}：H.265 首帧超时，已自动切换为 H.264`);
      },
    });
    if (!codecPref.hasH264) {
      if (navigator.userAgent.includes("Firefox/")) {
        throw new Error("Firefox 尚未提供 WebRTC H.264 解码。请联网，在「附加组件和主题 → 插件」中确认 OpenH264 已安装并启用，再重新连接。");
      }
      throw new Error("当前浏览器没有 H.264 解码能力，请换用 Chrome、Edge 或 Safari");
    }

    const linkProbe = preset === "auto" ? detectViewerLink(session) : null;
    await peer.setLocalDescription(await peer.createOffer());
    await waitForIce(peer, session.abort.signal);
    let requestedPreset = preset;
    if (preset === "auto") {
      await linkProbe;
      requestedPreset = session.viewerLink === "wifi" ? "auto-wifi" : "auto";
    }
    const dpr = Math.max(1, Number(window.devicePixelRatio) || 1);
    const viewerWidth = Math.round((window.screen?.width || 0) * dpr);
    const viewerHeight = Math.round((window.screen?.height || 0) * dpr);
    const postOffer = (chosenPreset) => fetch("/api/connect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      signal: session.abort.signal,
      body: JSON.stringify({
        invite: session.invite,
        preset: chosenPreset,
        offer: peer.localDescription,
        viewerWidth,
        viewerHeight,
        localCursor: !phoneViewer(),
        ...(codecPref.h265Requested ? { preferCodec: "h265" } : {}),
        ...(want444 ? { prefer444: true } : {}),
      }),
    });
    enterSetupStage(session, "signaling", `正在交换配对信令（${session.endpoint || "被控端"}）`);
    let response = await postOffer(requestedPreset);
    let result = await response.json();
    if (response.status === 428 && response.headers.get("X-Linzhuo-LAN-Approval") === "required" &&
        typeof result?.challenge === "string" && result.challenge) {
      enterSetupStage(session, "approval", "等待被控端人员确认本次局域网连接");
      session.requiresApproval = true;
      const approval = await fetch("/api/pairing/lan-approval", {
        method: "POST", headers: { "Content-Type": "application/json" }, signal: session.abort.signal,
        body: JSON.stringify({ challenge: result.challenge }),
      });
      const grant = await approval.json();
      if (!approval.ok || typeof grant?.invite !== "string" || !pairingFingerprint(grant.invite)) {
        throw new Error(grant?.error || "未获得本次连接授权");
      }
      if (sessions.get(session.key) !== session || session.abort.signal.aborted) return;
      // Keep the original host fingerprint for discovery and the original
      // owner link for rememberOwnerLink. Only this session uses the grant.
      session.invite = grant.invite;
      session.endpoint = pairingEndpoint(grant.invite);
      enterSetupStage(session, "signaling", "本次连接已获确认，正在建立连接");
      response = await postOffer(requestedPreset);
      result = await response.json();
    }
    if (response.status === 400 && (requestedPreset === "auto" || requestedPreset === "auto-wifi")) {
      // Backwards compatibility with <= v0.5.4 hosts that do not know "auto".
      logClient("connect", `host rejected preset=${requestedPreset} (400), retrying legacy preset`, session.name, "warn");
      response = await postOffer(session.viewerLink === "wifi" ? "balanced" : "wired");
      result = await response.json();
    } else if (response.status === 400 && requestedPreset === "qhd") {
      // Backwards compatibility with <= v0.9.6 hosts that do not know "qhd".
      logClient("connect", "host rejected preset=qhd (400), retrying wired", session.name, "warn");
      response = await postOffer("wired");
      result = await response.json();
    } else if (response.status === 400 && requestedPreset === "smooth120") {
      // Backwards compatibility with older hosts that do not know "smooth120".
      logClient("connect", "host rejected preset=smooth120 (400), retrying wired", session.name, "warn");
      response = await postOffer("wired");
      result = await response.json();
    }
    if (!response.ok) {
      if (![409, 503].includes(response.status) && response.headers.get("X-LanRemote-Retryable") !== "1") {
        session.reconnect?.finish("stop");
      }
      logClient("connect", `/api/connect failed status=${response.status} err=${result?.error || ""}`, session.name, "error");
      throw new Error(result.error || "被控电脑拒绝了连接");
    }

    session.id = result.session;
    if (!session.viewerLink) {
      void detectViewerLink(session);
    }
    if (sessions.get(session.key) !== session) {
      postDisconnect(session);
      return;
    }
    enterSetupStage(session, "ice", "配对信令已完成，正在建立 UDP 连接");
    await peer.setRemoteDescription(result.answer);
    if (codecPref.h265Requested && answerSupportsH265(result.answer)) {
      session.negotiatedCodec = "h265";
      session.activeCodec = "h265";
      if (peer.connectionState === "connected" && !session.hasFrame && !session.chroma444Requested && session.activeChroma !== "444") {
        session.h265Watchdog?.arm();
      }
    }
    if ((session.chroma444Requested || session.activeChroma === "444") && peer.connectionState === "connected" && !session.hasFrame) {
      session.h265Watchdog?.cancel();
      session.chroma444Watchdog?.arm();
    }
    if (meta.ownerLink) {
      void rememberOwnerLink(invite).catch((error) => showError(error.message));
    }
    return session;
  } catch (error) {
    const errMsg = error instanceof Error ? error.message : "连接失败";
    logClient("connect", `failed: ${errMsg}`, session.name, "error");
    if (session.setupStage === "local") session.reconnect?.finish("stop");
    endSession(session, `${session.name}：${errMsg}`);
    if (meta.background) {
      throw new Error(errMsg);
    }
  }
}

function send(channel, message) {
  if (channel?.readyState !== "open") {
    return false;
  }
  try {
    channel.send(JSON.stringify(message));
    if (message.type === "wheel" || message.type === "sas" ||
        (message.down && (message.type === "key" || message.type === "button"))) {
      noteClipboardInput(channel);
    }
    return true;
  } catch {
    return false;
  }
}

function releaseInput(options) {
  if (captured) {
    releaseChannelInput(active?.control, pressedKeys.size > 0 || pressedButtons.size > 0);
  }
  clearInputCapture(options?.keepTouches === true);
}

function releaseChannelInput(channel, heldInput) {
  if (!send(channel, { type: "release" }) && heldInput) {
    // Closing the control channel ends this session and releases input on the host.
    channel?.close();
  }
}

function clearMobileTouches() {
  activeTouches.clear();
  androidTouch = null;
}

function clearInputCapture(keepTouches = false) {
  if (!keepTouches) clearMobileTouches();
  clearTimeout(focusGuardTimer);
  focusGuardTimer = 0;
  discardMove();
  releasePointer();
  heldTouchStickyMods = [];
  captured = false;
  cursorHidden = false;
  clipboardFocusLost();
  setNativeKeyboardHook(false);
  pressedKeys.clear();
  mappedKeys.clear();
  pressedButtons.clear();
  physicalControls.clear();
  physicalMetas.clear();
  physicalAlts.clear();
  physicalShifts.clear();
  synthShift = false;
  lastFallbackCode = "";
  altTabSwitched = false;
  updateInputHint();
}

function canView() {
  return Boolean(active?.hasFrame && active.peer.connectionState === "connected"
    && active.control.readyState === "open");
}

function canCapture() {
  if (!canView() || isEffectiveViewOnly(active) ||
      captureTools.isAnnotating() ||
      hubAgent?.isAIRunningOnSession(active) ||
      (curtain.protecting(active) && active.curtain.state !== "active")) {
    return false;
  }
  // A new orientation can arrive on the control channel before the video.
  if (typeof active.androidLandscape === "boolean" && active.video) {
    return active.androidLandscape === (active.video.videoWidth > active.video.videoHeight);
  }
  return true;
}

function getPosition(event, clamp = false) {
  if (!active?.picture) {
    return null;
  }
  const bounds = active.picture.getBoundingClientRect();
  if (!bounds.width || !bounds.height) {
    return null;
  }
  const x = (event.clientX - bounds.left) / bounds.width;
  const y = (event.clientY - bounds.top) / bounds.height;
  if (!clamp && (x < 0 || x > 1 || y < 0 || y > 1)) {
    return null;
  }
  return { x: Math.min(1, Math.max(0, x)), y: Math.min(1, Math.max(0, y)) };
}

function sendPosition(type, position, fields = {}, reliable = false) {
  if (!active || !position) {
    return false;
  }
  const usePointer = type === "move" && !reliable && active.pointer.readyState === "open";
  const channel = usePointer ? active.pointer : active.control;
  if (type === "move" && channel.bufferedAmount > 8192) {
    return false;
  }
  const seq = ++active.sequence;
  const message = { type, ...position, ...fields, seq };
  if (usePointer) {
    message.afterControl = active.lastControlSequence;
  }
  const sent = send(channel, message);
  if (sent && !usePointer) {
    active.lastControlSequence = seq;
  }
  return sent;
}

function discardMove() {
  clearTimeout(moveTimer);
  moveTimer = 0;
  if (moveFrame) {
    cancelAnimationFrame(moveFrame);
    moveFrame = 0;
  }
  pendingMove = null;
}

function flushPendingMove() {
  clearTimeout(moveTimer);
  moveTimer = 0;
  if (moveFrame) {
    cancelAnimationFrame(moveFrame);
    moveFrame = 0;
  }
  if (!pendingMove || !captured) {
    pendingMove = null;
    return;
  }
  const pos = pendingMove;
  pendingMove = null;
  lastMoveSent = performance.now();
  sendPosition("move", pos, {}, Boolean(pressedButtons.size));
}

function flushDrag() {
  if (pendingMove && pressedButtons.size) {
    sendPosition("move", pendingMove, {}, true);
  }
  discardMove();
}

function releasePointer() {
  const id = dragPointer;
  dragPointer = null;
  scrollGesture = null;
  if (id !== null && screen.hasPointerCapture(id)) {
    screen.releasePointerCapture(id);
  }
}

function phoneViewer() {
  const platform = document.body.dataset.platform;
  return platform === "android" || platform === "harmony" || platform === "ios";
}

function isMobileTouchUi() {
  return document.body.dataset.mobileUi === "true" || phoneViewer();
}

function emitSessionChange() {
  window.dispatchEvent(new CustomEvent("linzhuo-session-change", { detail: getActiveSessionInfo() }));
}

export function getActiveSessionInfo() {
  if (!active || remote.hidden) {
    return {
      active: false,
      hostOS: "",
      androidRecents: false,
      androidGestures: false,
      remotePinch: false,
      serviceMode: false,
      inputSupported: false,
      clipboardSupported: false,
      clipboardWriteSupported: false,
      audioSupported: false,
      viewOnly: false,
    };
  }
  const viewOnly = isEffectiveViewOnly(active);
  return {
    active: true,
    hostOS: active.hostOS || "",
    androidRecents: active.androidRecents === true,
    androidGestures: Boolean(active.androidGestureEpoch),
    remotePinch: active.remotePinch === true,
    serviceMode: active.serviceMode === true,
    inputSupported: viewOnly ? false : (active.hostOS === "android" ? active.inputSupported === true : true),
    clipboardSupported: !viewOnly && active.clipboardSupported === true,
    clipboardWriteSupported: !viewOnly && (active.clipboardWriteSupported === true || active.clipboardWriteOnlySupported === true),
    audioSupported: active.hasFrame === true,
    viewOnly,
  };
}

export function setRemotePinch(enabled) {
  if (!active?.androidGestureEpoch || !canCapture()) return false;
  releaseInput();
  active.remotePinch = Boolean(enabled);
  emitSessionChange();
  return true;
}

export function setTouchMode(mode) {
  if (!["left", "right", "middle", "scroll", "touchpad"].includes(mode) || mode === touchMode) return;
  if (captured) releaseInput();
  touchMode = mode;
}

export function getPointerStyle() {
  return pointerStyle;
}

export function setPointerStyle(style) {
  if (!["touch", "trackpad"].includes(style) || style === pointerStyle) return;
  if (captured) releaseInput();
  pointerStyle = style;
  window.dispatchEvent(new CustomEvent("linzhuo-pointer-style-change", { detail: { style } }));
}

function emitModifiersChange() {
  window.dispatchEvent(new CustomEvent("linzhuo-modifiers-change", {
    detail: Object.fromEntries(stickyModifiers.entries()),
  }));
}

export function getStickyModifiers() {
  return Object.fromEntries(stickyModifiers.entries());
}

export function setStickyModifier(code, mode) {
  if (!["ControlLeft", "AltLeft", "ShiftLeft", "MetaLeft"].includes(code)) return;
  if (!mode || mode === "off") {
    stickyModifiers.delete(code);
  } else if (mode === "once" || mode === "locked") {
    stickyModifiers.set(code, mode);
  }
  emitModifiersChange();
}

export function clearStickyModifiers() {
  if (!stickyModifiers.size) return;
  stickyModifiers.clear();
  emitModifiersChange();
}

function consumeOnceModifiers() {
  let changed = false;
  for (const [code, mode] of stickyModifiers.entries()) {
    if (mode === "once") {
      stickyModifiers.delete(code);
      changed = true;
    }
  }
  if (changed) emitModifiersChange();
}

function releaseHeldTouchStickyMods() {
  if (!heldTouchStickyMods.length) return;
  for (let i = heldTouchStickyMods.length - 1; i >= 0; i--) {
    sendRemoteKey(active?.control, heldTouchStickyMods[i], false);
  }
  heldTouchStickyMods = [];
  consumeOnceModifiers();
}

function withStickyModifiers(fn, extraModifiers = []) {
  if (!canCapture()) return false;
  const activeMods = [];
  for (const code of [...stickyModifiers.keys(), ...extraModifiers]) {
    if (!activeMods.includes(code)) activeMods.push(code);
  }
  captureInput();
  for (const mod of activeMods) {
    if (!sendRemoteKey(active?.control, mod, true)) return false;
  }
  let ok = false;
  try {
    ok = Boolean(fn());
  } finally {
    for (let i = activeMods.length - 1; i >= 0; i--) {
      sendRemoteKey(active?.control, activeMods[i], false);
    }
    consumeOnceModifiers();
  }
  return ok;
}

export function sendMobileKey(code, extraModifiers = []) {
  if (!code || !canCapture()) return false;
  return withStickyModifiers(() => (
    sendRemoteKey(active?.control, code, true) && sendRemoteKey(active?.control, code, false)
  ), extraModifiers);
}

const ASCII_KEY_MAP = (() => {
  const map = new Map([
    [" ", ["Space", false]],
    ["\n", ["Enter", false]],
    ["\t", ["Tab", false]],
    ["-", ["Minus", false]], ["_", ["Minus", true]],
    ["=", ["Equal", false]], ["+", ["Equal", true]],
    ["[", ["BracketLeft", false]], ["{", ["BracketLeft", true]],
    ["]", ["BracketRight", false]], ["}", ["BracketRight", true]],
    ["\\", ["Backslash", false]], ["|", ["Backslash", true]],
    [";", ["Semicolon", false]], [":", ["Semicolon", true]],
    ["'", ["Quote", false]], ['"', ["Quote", true]],
    ["`", ["Backquote", false]], ["~", ["Backquote", true]],
    [",", ["Comma", false]], ["<", ["Comma", true]],
    [".", ["Period", false]], [">", ["Period", true]],
    ["/", ["Slash", false]], ["?", ["Slash", true]],
  ]);
  const shiftedDigits = ")!@#$%^&*(";
  for (let d = 0; d <= 9; d++) {
    map.set(String(d), [`Digit${d}`, false]);
    map.set(shiftedDigits[d], [`Digit${d}`, true]);
  }
  for (let i = 0; i < 26; i++) {
    const lower = String.fromCharCode(97 + i);
    const upper = String.fromCharCode(65 + i);
    map.set(lower, [`Key${upper}`, false]);
    map.set(upper, [`Key${upper}`, true]);
  }
  return map;
})();

export function canTypeAsciiText(text) {
  if (typeof text !== "string" || !text.length) return false;
  for (const ch of text) {
    if (!ASCII_KEY_MAP.has(ch)) return false;
  }
  return true;
}

export function typeAsciiText(text) {
  if (!canCapture() || !canTypeAsciiText(text)) return false;
  captureInput();
  const heldSticky = [...stickyModifiers.keys()];
  const hasStickyShift = heldSticky.includes("ShiftLeft");
  for (const mod of heldSticky) {
    if (!sendRemoteKey(active?.control, mod, true)) return false;
  }
  let ok = true;
  try {
    for (const ch of text) {
      const [code, needShift] = ASCII_KEY_MAP.get(ch);
      if (needShift && !hasStickyShift) {
        if (!sendRemoteKey(active?.control, "ShiftLeft", true)) { ok = false; break; }
      }
      const tapped = sendRemoteKey(active?.control, code, true) && sendRemoteKey(active?.control, code, false);
      if (needShift && !hasStickyShift) {
        sendRemoteKey(active?.control, "ShiftLeft", false);
      }
      if (!tapped) { ok = false; break; }
    }
  } finally {
    for (let i = heldSticky.length - 1; i >= 0; i--) {
      sendRemoteKey(active?.control, heldSticky[i], false);
    }
    consumeOnceModifiers();
  }
  return ok;
}

export function triggerRemoteSas() {
  if (!active) return false;
  sendSas(active);
  return true;
}

export function canSendRemoteInput() {
  return canCapture() && !clipboardReading();
}

export function releaseRemoteInput() {
  clearMobileTouches();
  releaseHeldTouchStickyMods();
  if (captured || pressedKeys.size > 0 || pressedButtons.size > 0) {
    releaseInput();
  }
}

export function sendRemotePointer(action) {
  if (!action || !canCapture() || clipboardReading()) {
    return false;
  }
  const pos = {
    x: Math.min(1, Math.max(0, Number(action.x) || 0)),
    y: Math.min(1, Math.max(0, Number(action.y) || 0)),
  };
  if (action.type === "move") {
    return sendPosition("move", pos, {}, Boolean(action.reliable || pressedButtons.size));
  }
  if (action.type === "button") {
    const button = Number(action.button);
    const down = Boolean(action.down);
    if (![0, 1, 2].includes(button)) {
      return false;
    }
    if (!captured) {
      captureInput();
    }
    if (down && stickyModifiers.size && !heldTouchStickyMods.length) {
      heldTouchStickyMods = [...stickyModifiers.keys()];
      for (const mod of heldTouchStickyMods) {
        sendRemoteKey(active?.control, mod, true);
      }
    }
    const sent = sendPosition("button", pos, { button, down }, true);
    if (!sent) {
      releaseHeldTouchStickyMods();
      releaseInput();
      return false;
    }
    if (down) {
      pressedButtons.add(button);
    } else {
      pressedButtons.delete(button);
      if (!pressedButtons.size) {
        releaseHeldTouchStickyMods();
      }
    }
    return true;
  }
  if (action.type === "wheel") {
    const deltaX = Number(action.deltaX) || 0;
    const deltaY = Number(action.deltaY) || 0;
    if (!deltaX && !deltaY) {
      return false;
    }
    sendWheel(pos, deltaX, deltaY);
    return true;
  }
  return false;
}

export function sendRemoteKeyCombo(codes) {
  if (!Array.isArray(codes) || codes.length === 0 || !canCapture() || clipboardReading()) {
    return false;
  }
  const clean = codes.filter((code) => typeof code === "string" && code.length > 0);
  if (clean.length === 0) {
    return false;
  }
  const channel = active?.control;
  if (channel?.readyState !== "open") {
    return false;
  }
  for (const code of clean) {
    if (!sendRemoteKey(channel, code, true)) {
      return false;
    }
  }
  for (let i = clean.length - 1; i >= 0; i--) {
    if (!sendRemoteKey(channel, clean[i], false)) {
      return false;
    }
  }
  return true;
}

function synchronizeButtons(buttons, position) {
  let moved = false;
  for (const [button, mask] of mouseButtons) {
    const down = Boolean(buttons & mask);
    if (down === pressedButtons.has(button) || (down && clipboardReading())) {
      continue;
    }
    if (!moved) {
      flushDrag();
      moved = true;
    }
    if (!sendPosition("button", position, { button, down }, true)) {
      releaseInput();
      return;
    }
    if (down) {
      pressedButtons.add(button);
    } else {
      pressedButtons.delete(button);
    }
  }
}

function viewerControl(target) {
  return target instanceof Element && target.closest("[data-viewer-ui]");
}

function sendRemotePasteChord(channel) {
  if (!captured || channel !== active?.control || isEffectiveViewOnly(active) || channel?.readyState !== "open") {
    return false;
  }
  const mod = active?.hostOS === "darwin" ? "MetaLeft" : "ControlLeft";
  return sendRemoteKey(channel, mod, true) &&
    sendRemoteKey(channel, "KeyV", true) &&
    sendRemoteKey(channel, "KeyV", false) &&
    sendRemoteKey(channel, mod, false);
}

function mapKeyForActiveHost(code) {
  return mapCrossOSKeyCode(code, localOS, active?.hostOS || "", crossOSKeymap);
}

function pressPhysicalKey(code, allowRepeat = false) {
  if (!code) {
    return;
  }
  if (controlKeys.has(code)) {
    physicalControls.add(code);
  }
  if (metaKeys.has(code)) {
    physicalMetas.add(code);
  }
  if (altKeys.has(code)) {
    physicalAlts.add(code);
  }
  if (shiftKeys.has(code)) {
    physicalShifts.add(code);
    synthShift = false;
  }
  // Clipboard operations temporarily release the remote Ctrl/Cmd. The native
  // hook can consume a held Win key before the WebView sets event.metaKey.
  if (!controlKeys.has(code) && !metaKeys.has(code)) {
    for (const heldCode of [...physicalControls, ...physicalMetas]) {
      const target = mappedKeys.get(heldCode) || mapKeyForActiveHost(heldCode);
      mappedKeys.set(heldCode, target);
      if (!pressedKeys.has(target) && !changeKey(target, true)) {
        return;
      }
    }
  }
  // Windows/Linux -> Mac habit mode: Alt+Tab opens macOS Cmd+Tab App Switcher and holds
  // Cmd until Alt is released so repeated Tab taps cycle Mac applications smoothly.
  if (code === "Tab" && physicalAlts.size > 0 && physicalControls.size === 0 && physicalMetas.size === 0
      && shouldSwapAltTab(localOS, active?.hostOS || "", crossOSKeymap)) {
    if (!altTabSwitched) {
      for (const altCode of physicalAlts) {
        const sentAlt = mappedKeys.get(altCode) || altCode;
        if (pressedKeys.has(sentAlt) && !changeKey(sentAlt, false)) {
          return;
        }
      }
      if (!pressedKeys.has("MetaLeft") && !changeKey("MetaLeft", true)) {
        return;
      }
      altTabSwitched = true;
    }
    mappedKeys.set("Tab", "Tab");
    if (!pressedKeys.has("Tab") || allowRepeat) {
      changeKey("Tab", true);
    }
    return;
  }
  const targetCode = mappedKeys.get(code) || mapKeyForActiveHost(code);
  mappedKeys.set(code, targetCode);
  if (!pressedKeys.has(targetCode) || allowRepeat) {
    changeKey(targetCode, true);
  }
}

function releasePhysicalKey(code) {
  if (!code) {
    return false;
  }
  physicalControls.delete(code);
  physicalMetas.delete(code);
  physicalAlts.delete(code);
  if (shiftKeys.has(code)) {
    physicalShifts.delete(code);
    synthShift = false;
  }
  let handled = false;
  if (altKeys.has(code) && altTabSwitched && physicalAlts.size === 0) {
    altTabSwitched = false;
    if (pressedKeys.has("MetaLeft")) {
      changeKey("MetaLeft", false);
      handled = true;
    }
  }
  const targetCode = mappedKeys.get(code) || code;
  mappedKeys.delete(code);
  if (pressedKeys.has(targetCode)) {
    changeKey(targetCode, false);
    handled = true;
  }
  return handled;
}

function changeKey(code, down) {
  if (!sendRemoteKey(active?.control, code, down)) {
    return false;
  }
  if (down) {
    pressedKeys.add(code);
  } else {
    pressedKeys.delete(code);
  }
  return true;
}

function sendRemoteKey(channel, code, down) {
  if (send(channel, { type: "key", code, down })) {
    return true;
  }
  releaseChannelInput(channel, true);
  if (channel && channel === active?.control) {
    clearInputCapture();
  }
  return false;
}

const manualAddressOptions = document.querySelector("#pairing-address-options");
const manualConnectError = document.querySelector("#manual-connect-error");
const supportsAddressOverride = !window.linzhuoPhoneHost && !new URLSearchParams(location.hash.slice(1)).has("harmony");
if (manualAddressOptions && supportsAddressOverride) {
  manualAddressOptions.hidden = false;
}

function showManualError(message = "") {
  if (!manualConnectError) {
    showError(message);
    return;
  }
  manualConnectError.textContent = message;
  manualConnectError.hidden = !message;
}

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  showManualError();
  let invite = inviteField.value.trim();
  if (!invite.startsWith("lanremote://")) {
    showManualError("请粘贴被控电脑显示的完整配对链接");
    return;
  }
  const address = manualAddressOptions?.open ? document.querySelector("#pairing-address").value.trim() : "";
  try {
    if (supportsAddressOverride) {
      const response = await fetch("/api/pairing/address", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        signal: timeoutSignal(5000),
        body: JSON.stringify({ invite, address }),
      });
      const result = await response.json();
      if (!response.ok || typeof result.invite !== "string") {
        throw new Error(result.error || "无法使用这个地址连接");
      }
      invite = result.invite;
    }
    await connect(invite, presetField.value, { ownerLink: true });
  } catch (error) {
    showManualError(error.message);
  }
});

new ResizeObserver(() => {
  // Never join samples taken before and after a local rotation or toolbar resize.
  if (androidTouch) clearMobileTouches();
  sizePicture();
}).observe(screen);
document.addEventListener("visibilitychange", () => {
  deskWall?.onVisibilityChanged();
  syncSessionVisibility();
});
window.addEventListener("focus", () => {
  deskWall?.onVisibilityChanged();
  syncSessionVisibility();
});
stats?.addEventListener("click", () => {
  telemetryVisible = !telemetryVisible;
  syncTelemetry(active);
});
function toggleSessionMic() {
  toggleVoiceInput();
  renderMicHint();
}
shortcutMic?.addEventListener("click", toggleSessionMic);
quickMic?.addEventListener("click", toggleSessionMic);
// Mouse users can mute without taking keyboard focus off the remote screen.
for (const control of [document.querySelector(".session-quick"), hudHotzone, sessionTabs]) {
  control?.addEventListener("mousedown", event => {
    if (control === sessionTabs && !event.target.closest(".session-tab-open")) return;
    if (captured && event.button === 0) event.preventDefault();
  });
}
hudQualityBtn?.addEventListener("click", (event) => {
  event.stopPropagation();
  const nextOpen = Boolean(hudQualityPopover?.hidden);
  if (nextOpen) {
    setShortcutsPanelOpen(false);
    if (captured) {
      releaseInput();
    }
  }
  renderQualityHud(active);
  setQualityMenuOpen(nextOpen);
  if (nextOpen && event.detail === 0) {
    hudQualityPopover.querySelector('[aria-checked="true"]')?.focus();
  }
});
hudQualityPopover?.addEventListener("keydown", event => {
  const index = hudQualityOptions.indexOf(event.target);
  if (index < 0 || event.altKey || event.metaKey || event.ctrlKey) return;
  const count = hudQualityOptions.length;
  const next = {
    ArrowUp: (index + count - 1) % count, ArrowDown: (index + 1) % count,
    Home: 0, End: count - 1,
  }[event.key];
  if (next === undefined) return;
  event.preventDefault();
  event.stopPropagation();
  hudQualityOptions[next].focus();
});
for (const opt of hudQualityOptions) {
  opt.addEventListener("click", (event) => {
    event.stopPropagation();
    applyLiveQuality(opt.dataset.preset || "auto");
    if (event.detail === 0) hudQualityBtn.focus();
  });
}
hudSendSas?.addEventListener("click", (event) => {
  event.stopPropagation();
  sendSas(active);
});
hudViewOnlyBtn?.addEventListener("click", (event) => {
  event.stopPropagation();
  applyLocalViewOnlyToggle();
});

function currentDropState() {
  return evaluateDropCapability(active, {
    remoteHidden: remote.hidden || Boolean(deskWall?.isOpen()),
    busy: isFileTransferBusy(active),
    phone: phoneViewer(),
  });
}

remote.addEventListener("dragenter", (event) => {
  if (deskWall?.isOpen() || remote.hidden || !active || !hasDraggedFiles(event.dataTransfer)) {
    return;
  }
  event.preventDefault();
  dropTracker.enter(true);
  const state = currentDropState();
  if (state.allowed) {
    showDropOverlay(active);
  } else if (fileDropOverlay) {
    fileDropOverlay.hidden = true;
  }
});

remote.addEventListener("dragover", (event) => {
  if (deskWall?.isOpen() || remote.hidden || !active || !hasDraggedFiles(event.dataTransfer)) {
    return;
  }
  event.preventDefault();
  const state = currentDropState();
  if (state.allowed) {
    if (event.dataTransfer) {
      event.dataTransfer.dropEffect = "copy";
    }
    showDropOverlay(active);
  } else if (fileDropOverlay) {
    fileDropOverlay.hidden = true;
  }
});

remote.addEventListener("dragleave", () => {
  if (deskWall?.isOpen() || !dropTracker.active) {
    return;
  }
  if (!dropTracker.leave() && fileDropOverlay) {
    fileDropOverlay.hidden = true;
  }
});

remote.addEventListener("drop", (event) => {
  if (deskWall?.isOpen() || remote.hidden || !active || !hasDraggedFiles(event.dataTransfer)) {
    if (!deskWall?.isOpen()) {
      resetDropOverlay();
    }
    return;
  }
  event.preventDefault();
  event.stopPropagation();
  // Capture DataTransfer entries synchronously before any await clears them.
  const snapshot = snapshotDataTransfer(event.dataTransfer);
  const targetSession = active;
  resetDropOverlay();
  const state = currentDropState();
  if (!state.allowed) {
    if (state.toast) {
      showSwitchToast(state.toast, true, 4500);
    }
    return;
  }
  void (async () => {
    try {
      const extracted = await extractDroppedFiles(snapshot);
      if (deskWall?.isOpen() || active !== targetSession || !sessions.has(targetSession.key)) {
        return;
      }
      const recheck = evaluateDropCapability(targetSession, {
        remoteHidden: remote.hidden,
        busy: isFileTransferBusy(targetSession),
        phone: phoneViewer(),
      });
      if (!recheck.allowed) {
        if (recheck.toast) {
          showSwitchToast(recheck.toast, true, 4500);
        }
        return;
      }
      if (!extracted.files.length) {
        showSwitchToast(
          extracted.folderCount > 0 ? "文件夹内没有可发送的文件" : "未检测到可发送的文件",
          true,
          4000,
        );
        return;
      }
      logClient("files", `drop upload files=${extracted.files.length} folders=${extracted.folderCount}`, targetSession.name);
      await sendDroppedFiles(targetSession, extracted.files, { folderCount: extracted.folderCount });
    } catch (error) {
      const msg = error instanceof Error && error.message ? error.message : "读取拖放文件失败，请重试";
      showSwitchToast(msg, true, 5000);
    }
  })();
});

window.addEventListener("dragend", resetDropOverlay);
window.addEventListener("linzhuo-phone-pip", ({ detail }) => {
  if (detail?.active) {
    setQualityMenuOpen(false);
    setShortcutsPanelOpen(false);
    displays.closeMenu();
    displayScale.closeMenu();
    displayScale.stopEdgePan();
    systemActions.closeMenu();
    captureTools.exitAnnotation();
    resetDropOverlay();
    releaseInput();
  }
  requestAnimationFrame(sizePicture);
});
hudShortcutsToggle?.addEventListener("click", (event) => {
  event.stopPropagation();
  const nextOpen = Boolean(hudShortcutsPanel?.hidden);
  if (nextOpen) {
    setQualityMenuOpen(false);
  }
  setShortcutsPanelOpen(nextOpen);
});
hudOpenShortcutSettings?.addEventListener("click", async (event) => {
  event.stopPropagation();
  setShortcutsPanelOpen(false);
  setQualityMenuOpen(false);
  displayScale.closeMenu();
  systemActions.closeMenu();
  if (fullscreen.active) {
    await fullscreen.leave();
  }
  window.dispatchEvent(new CustomEvent("linzhuo:open-shortcuts-settings"));
});
hudHomeBtn?.addEventListener("click", (event) => {
  event.stopPropagation();
  showHome();
});
hudDisconnectBtn?.addEventListener("click", (event) => {
  event.stopPropagation();
  disconnectActiveSession();
});
document.addEventListener("pointerdown", (event) => {
  // Only auto-dismiss open inline panels when clicking outside the sidebar itself;
  // closing on pointerdown inside #remote-hud would shift layout before mouseup/click.
  if (event.target?.closest?.("#remote-hud")) {
    return;
  }
  if (hudQualityPopover && !hudQualityPopover.hidden) {
    setQualityMenuOpen(false);
  }
  if (hudShortcutsPanel && !hudShortcutsPanel.hidden) {
    setShortcutsPanelOpen(false);
  }
  if (displays.isMenuOpen()) {
    displays.closeMenu();
  }
  if (displayScale.isMenuOpen()) {
    displayScale.closeMenu();
  }
  if (systemActions.isMenuOpen()) {
    systemActions.closeMenu();
  }
}, true);
syncPlatformShortcutHints();
renderMicHint();

screen.addEventListener("pointermove", (event) => {
  if (event.isPrimary) {
    displayScale.updatePointer(event.clientX, event.clientY, event.target, event.pointerType);
  }
});

screen.addEventListener("pointerleave", () => {
  displayScale.stopEdgePan();
});

function finishAndroidTouchPointer(event, cancelled = false) {
  const { pointerId } = event;
  if (!activeTouches.has(pointerId)) return false;
  activeTouches.delete(pointerId);
  if (androidTouch) {
    if (cancelled) androidTouch.cancelled = true;
    else androidTouch.move(event, getPosition(event, true));
    if (!activeTouches.size) {
      const gesture = androidTouch;
      androidTouch = null;
      if (canCapture()) {
        const message = gesture.finish(active.androidGestureEpoch, event.timeStamp);
        if (message) send(active.control, message);
      }
    }
    return true;
  }
  return false;
}

screen.addEventListener("pointerdown", (event) => {
  if (active && !remote.hidden && event.isPrimary && !viewerControl(event.target)
      && hubAgent?.isAIRunningOnSession(active)) {
    const touch = event.pointerType === "touch" && active.picture.contains(event.target);
    const mouse = event.pointerType === "mouse" && mouseButtons.some(([button]) => button === event.button);
    if ((touch || mouse) && getPosition(event)) {
      event.preventDefault();
      hubAgent.handleCanvasPointerDown(active, event);
    }
    return;
  }
  const mobileTouch = isMobileTouchUi() && event.pointerType === "touch";
  if (mobileTouch && canView() && active.androidGestureEpoch && !viewerControl(event.target)) {
    if (!event.isPrimary && !androidTouch) {
      return;
    }
    const insideScreen = active?.picture && (active.picture.contains(event.target) || activeTouches.size > 0);
    if (insideScreen) {
      activeTouches.set(event.pointerId, { x: event.clientX, y: event.clientY });
      if (activeTouches.size === 1) {
        event.preventDefault();
        const position = getPosition(event);
        if (event.isPrimary && canCapture() && position) {
          captureInput();
          androidTouch = new AndroidTouch(active.androidGestureEpoch, event.timeStamp);
          androidTouch.down(event, position);
        }
        return;
      }
      if (androidTouch && active.remotePinch) {
        event.preventDefault();
        androidTouch.down(event, getPosition(event));
        return;
      }
      androidTouch = null;
      return;
    }
  }
  if (!canCapture() || !event.isPrimary || viewerControl(event.target)
      || (dragPointer !== null && dragPointer !== event.pointerId)) {
    return;
  }
  const touch = event.pointerType === "touch" && touchMode !== "touchpad" && active.picture.contains(event.target);
  const mouse = event.pointerType === "mouse" && mouseButtons.some(([button]) => button === event.button);
  if (!touch && !mouse) {
    return;
  }
  const position = getPosition(event);
  if (!position) {
    return;
  }
  event.preventDefault();
  if (!clipboardReading()) {
    captureInput();
    dragPointer = event.pointerId;
    screen.setPointerCapture(event.pointerId);
    touchButtons = touch ? (touchMode === "right" ? 2 : touchMode === "middle" ? 4 : 1) : 1;
    if (touch && touchMode === "scroll") {
      scrollGesture = { position, x: event.clientX, y: event.clientY };
    } else {
      if (mobileTouch && stickyModifiers.size) {
        heldTouchStickyMods = [...stickyModifiers.keys()];
        for (const mod of heldTouchStickyMods) {
          sendRemoteKey(active?.control, mod, true);
        }
      }
      synchronizeButtons(touch ? touchButtons : event.buttons, position);
    }
  }
});

window.addEventListener("pointermove", (event) => {
  if (isMobileTouchUi() && event.pointerType === "touch" && activeTouches.has(event.pointerId)) {
    activeTouches.set(event.pointerId, { x: event.clientX, y: event.clientY });
    if (androidTouch) {
      androidTouch.move(event, getPosition(event, true));
      return;
    }
  }
  if (!captured || !event.isPrimary || hubAgent?.isAIRunningOnSession(active)) {
    return;
  }
  const dragging = dragPointer === event.pointerId;
  if (dragging && scrollGesture) {
    const dx = scrollGesture.x - event.clientX;
    const dy = scrollGesture.y - event.clientY;
    if (dx || dy) sendWheel(scrollGesture.position, dx, dy);
    scrollGesture.x = event.clientX;
    scrollGesture.y = event.clientY;
    return;
  }
  if (!dragging && (event.pointerType !== "mouse" || dragPointer !== null
      || viewerControl(event.target) || clipboardReading())) {
    return;
  }
  pendingMove = getPosition(event, dragging);
  if (pendingMove && !cursorHidden && !active?.localCursorSupported && !active?.telemetryWarn && event.pointerType === "mouse") {
    setCursorHidden(true);
  }
  if (dragging && pendingMove) {
    const position = pendingMove;
    synchronizeButtons(event.pointerType === "touch" ? touchButtons : event.buttons, position);
    if (!pressedButtons.size) {
      releasePointer();
    }
    if (!captured) {
      return;
    }
    pendingMove = position;
  }
  if (pendingMove) {
    const now = performance.now();
    const elapsed = now - lastMoveSent;
    if (elapsed >= MOVE_INTERVAL_MS) {
      flushPendingMove();
    } else if (!moveFrame && !moveTimer) {
      if (typeof requestAnimationFrame === "function" && !document.hidden) {
        moveFrame = requestAnimationFrame(flushPendingMove);
      } else {
        moveTimer = setTimeout(flushPendingMove, Math.max(1, Math.ceil(MOVE_INTERVAL_MS - elapsed)));
      }
    }
  }
});

window.addEventListener("pointerup", (event) => {
  if (isMobileTouchUi() && event.pointerType === "touch") {
    if (finishAndroidTouchPointer(event, false)) {
      event.preventDefault();
      return;
    }
  }
  if (event.pointerId !== dragPointer) {
    return;
  }
  if (!scrollGesture) {
    synchronizeButtons(event.pointerType === "touch" ? 0 : event.buttons, getPosition(event, true));
    releaseHeldTouchStickyMods();
  }
  if (!pressedButtons.size) {
    releasePointer();
  }
  event.preventDefault();
});

function cancelPointer(event) {
  if (isMobileTouchUi() && event.pointerType === "touch") {
    finishAndroidTouchPointer(event, true);
  }
  if (event.pointerId === dragPointer) {
    releaseHeldTouchStickyMods();
    releaseInput();
  }
}

screen.addEventListener("pointercancel", cancelPointer);
screen.addEventListener("lostpointercapture", (event) => {
  // A touch target can lose its implicit capture when the screen takes over.
  if (event.target === screen) cancelPointer(event);
});
for (const type of ["contextmenu", "auxclick"]) {
  screen.addEventListener(type, (event) => {
    if (!viewerControl(event.target) && getPosition(event)) {
      event.preventDefault();
    }
  });
}

screen.addEventListener("wheel", (event) => {
  const position = getPosition(event);
  if (!captured || !position || viewerControl(event.target) || hubAgent?.isAIRunningOnSession(active)) {
    return;
  }
  event.preventDefault();
  if (clipboardReading()) {
    return;
  }
  const scale = [1, 16, screen.clientHeight][event.deltaMode] || 1;
  sendWheel(position, event.deltaX * scale, event.deltaY * scale);
}, { passive: false });

function sendWheel(position, deltaX, deltaY) {
  const invert = crossOSWheelInvert && isMacPCPair(localOS, active?.hostOS || "") ? -1 : 1;
  const delta = { deltaX: deltaX * invert, deltaY: deltaY * invert };
  flushDrag();
  if (active.positionedWheel) {
    sendPosition("wheel", position, delta, true);
  } else if (sendPosition("move", position, {}, true)) {
    send(active.control, { type: "wheel", ...delta });
  }
}

function showSwitchToast(message, isError = false, durationMs = 0) {
  if (!switchFeedback) {
    return;
  }
  clearTimeout(switchToastTimer);
  switchFeedback.textContent = message;
  switchFeedback.dataset.error = String(Boolean(isError));
  switchFeedback.hidden = !message;
  if (message) {
    const ms = durationMs > 0 ? durationMs : (isError ? 7000 : 1800);
    switchToastTimer = setTimeout(() => {
      switchFeedback.hidden = true;
      delete switchFeedback.dataset.error;
    }, ms);
  }
}

function switchSession(delta) {
  const list = [...sessions.values()];
  if (list.length === 0) {
    return;
  }
  if (list.length === 1) {
    if (active !== list[0]) {
      activateSession(list[0]);
      showSwitchToast(`已切换至 ${list[0].name}`);
    } else {
      showSwitchToast("当前仅连接了 1 台设备");
    }
    return;
  }
  const currentIdx = list.indexOf(active);
  const nextIdx = currentIdx < 0
    ? (delta < 0 ? list.length - 1 : 0)
    : (currentIdx + delta + list.length) % list.length;
  const target = list[nextIdx];
  activateSession(target);
  showSwitchToast(`已切换至 ${target.name}（${nextIdx + 1}/${list.length}）`);
}

onShortcutsChange((next) => {
  viewerShortcuts = next;
  syncPlatformShortcutHints();
  updateInputHint();
  if (active) {
    renderCapabilityHints(active);
  }
});
onAliasesChange(() => {
  let changed = false;
  for (const session of sessions.values()) {
    const nextName = displayDeviceName({ id: session.deviceId, mac: session.mac, name: session.rawName || session.name });
    if (nextName && nextName !== session.name) {
      session.name = nextName;
      changed = true;
    }
  }
  if (changed) {
    if (active && hudDeviceName) {
      hudDeviceName.textContent = active.name;
    }
    if (active && fileDropOverlay && !fileDropOverlay.hidden && fileDropTitle) {
      fileDropTitle.textContent = `松开即可发送文件到 ${active.name || "远程设备"}`;
    }
    renderSessionTabs();
    refreshAudioLabels();
    deskWall?.onSessionsChanged();
  }
});
syncNativeSwitchShortcuts(viewerShortcuts);

window.__linzhuoSwitchSession = (direction) => {
  if (isShortcutRecording()) {
    return;
  }
  switchSession(direction === "prev" ? -1 : 1);
};

window.__linzhuoNativeKey = (code, down) => {
  if (!captured || !code || clipboardReading()) {
    return;
  }
  if (down) {
    pressPhysicalKey(code, false);
  } else {
    releasePhysicalKey(code);
  }
};

window.__linzhuoMacSpaceChanged = (inSpace) => {
  if (inSpace) {
    document.body.dataset.macosSpace = "true";
  } else {
    delete document.body.dataset.macosSpace;
  }
  sizePicture();
};

window.__linzhuoWindowRestored = () => {
  sizePicture();
  syncSessionVisibility();
  if (active?.video && active.stream && active.video.paused) {
    void active.video.play().catch(() => {});
  }
  // Nudge Blink/Viz to submit a fresh compositor frame even on static screens.
  const root = document.documentElement;
  if (root) {
    root.style.transform = "translateZ(0)";
    requestAnimationFrame(() => {
      root.style.transform = "";
    });
  }
};

window.__linzhuoNativePointerSync = (clientX, clientY) => {
  if (!captured || !canCapture() || !active?.picture || !Number.isFinite(clientX) || !Number.isFinite(clientY)) {
    return;
  }
  const pos = getPosition({ clientX, clientY }, false);
  if (pos) {
    sendPosition("move", pos, {}, false);
  }
};

function isEditableTarget(target) {
  return target instanceof Element && Boolean(target.closest("input, textarea, select, [contenteditable]"));
}

window.addEventListener("keydown", (event) => {
  const code = resolveEventCode(event);
  const targetNode = event.target instanceof Node ? event.target : null;
  if (code === "Escape" && !event.ctrlKey && !event.metaKey && !event.altKey
      && displayScale.isMenuOpen()) {
    event.preventDefault();
    displayScale.handleEscape();
    return;
  }
  if (code === "Escape" && !event.ctrlKey && !event.metaKey && !event.altKey
      && systemActions.isMenuOpen()) {
    event.preventDefault();
    systemActions.handleEscape();
    return;
  }
  if (code === "Escape" && !event.ctrlKey && !event.metaKey && !event.altKey
      && ((hudQualityPopover && !hudQualityPopover.hidden) || (hudShortcutsPanel && !hudShortcutsPanel.hidden))) {
    event.preventDefault();
    const opener = !hudQualityPopover.hidden ? hudQualityBtn : hudShortcutsToggle;
    setQualityMenuOpen(false);
    setShortcutsPanelOpen(false);
    if (targetNode && remoteHud?.contains(targetNode)) opener?.focus();
    return;
  }
  if (code === "Escape" && !event.ctrlKey && !event.metaKey && !event.altKey
      && captureTools.isAnnotating()) {
    event.preventDefault();
    captureTools.exitAnnotation();
    return;
  }
  if (code === "Escape" && !event.ctrlKey && !event.metaKey && !event.altKey
      && targetNode && remoteHud?.contains(targetNode) && !hudHotzone?.hidden && !phoneViewer()) {
    event.preventDefault();
    fullscreen.collapseHud();
    hudHotzone.focus();
    return;
  }
  if (!isShortcutRecording()) {
    if (isFullscreenToggleEvent(event, code, localOS, viewerShortcuts) && (canView() || fullscreen.active)) {
      event.preventDefault();
      if (!event.repeat) {
        void (fullscreen.active ? fullscreen.leave() : fullscreen.enter());
      }
      return;
    }
    if (isReleaseInputEvent(event, code, localOS, viewerShortcuts) && (captured || fullscreen.active)) {
      event.preventDefault();
      if (fullscreen.active) {
        void fullscreen.leave();
      } else {
        releaseInput();
      }
      return;
    }
  }
  if (deskWall?.isOpen() && code === "Escape" && !isEditableTarget(event.target) &&
      !document.querySelector(".modal-backdrop:not([hidden])")) {
    event.preventDefault();
    deskWall.close();
    return;
  }
  if (!isShortcutRecording() && sessions.size > 0 && !isEditableTarget(event.target)) {
    if (!shortcutMic.hidden && isMicToggleEvent(event, code, localOS, viewerShortcuts)) {
      event.preventDefault();
      if (!event.repeat) {
        toggleSessionMic();
      }
      return;
    }
    if (isSendSasEvent(event, code, localOS, viewerShortcuts)
        && !isEffectiveViewOnly(active) && (active?.serviceMode || active?.hostOS === "windows")) {
      event.preventDefault();
      if (!event.repeat) {
        sendSas(active);
      }
      return;
    }
    if (matchesShortcut(event, viewerShortcuts.prev)) {
      event.preventDefault();
      if (!event.repeat) {
        switchSession(-1);
      }
      return;
    }
    if (matchesShortcut(event, viewerShortcuts.next)) {
      event.preventDefault();
      if (!event.repeat) {
        switchSession(1);
      }
      return;
    }
  }
  if (active && !remote.hidden && !isEditableTarget(event.target)
      && (!viewerControl(event.target) || code === "Escape")
      && hubAgent?.isAIRunningOnSession(active)) {
    if (hubAgent.handleWindowKeyDown(active, event, code)) {
      return;
    }
  }
  if (!captured || !code || isEditableTarget(event.target) || viewerControl(event.target)) {
    return;
  }
  event.preventDefault();
  if (controlKeys.has(code)) {
    physicalControls.add(code);
  }
  if (metaKeys.has(code)) {
    physicalMetas.add(code);
  }
  if (altKeys.has(code)) {
    physicalAlts.add(code);
  }
  if (shiftKeys.has(code)) {
    physicalShifts.add(code);
    synthShift = false;
  }
  const shortcut = !phoneViewer() && clipboardShortcut({
    code,
    ctrlKey: event.ctrlKey || physicalControls.size > 0,
    metaKey: event.metaKey || physicalMetas.size > 0,
    altKey: event.altKey || physicalAlts.size > 0,
    shiftKey: event.shiftKey,
  });
  if (shortcut) {
    if (!event.repeat) {
      for (const modCode of remoteModifierCodes) {
        if (pressedKeys.has(modCode) && !changeKey(modCode, false)) {
          return;
        }
      }
      void performClipboard(shortcut, sendRemotePasteChord);
    }
    return;
  }
  if (!event.repeat && !event.altKey && (
      (code === "KeyX" && !event.shiftKey && ((event.ctrlKey && !event.metaKey) || (event.metaKey && !event.ctrlKey))) ||
      (code === "KeyC" && event.shiftKey && event.ctrlKey && !event.metaKey)
  )) {
    noteRemoteClipboardWrite();
  }
  if (clipboardReading()) {
    return;
  }
  const isModifierKey = controlKeys.has(code) || metaKeys.has(code) || altKeys.has(code) || shiftKeys.has(code);
  if (!isModifierKey) {
    const shiftedSymbol = !event.ctrlKey && !event.metaKey && !event.altKey && SHIFTED_SYMBOL_KEYS.has(event.key);
    const wantShift = Boolean(event.shiftKey || shiftedSymbol);
    const remoteHasShift = pressedKeys.has("ShiftLeft") || pressedKeys.has("ShiftRight");
    if (wantShift && !remoteHasShift) {
      if (!changeKey("ShiftLeft", true)) {
        return;
      }
      synthShift = true;
    } else if (!wantShift && event.shiftKey === false && remoteHasShift) {
      physicalShifts.clear();
      synthShift = false;
      for (const sCode of shiftKeys) {
        if (pressedKeys.has(sCode) && !changeKey(sCode, false)) {
          return;
        }
      }
    }
  }
  if (!event.code || event.code === "Unidentified") {
    lastFallbackCode = code;
  }
  const allowRepeat = Boolean(event.repeat && !event.ctrlKey && !event.altKey && !event.metaKey);
  pressPhysicalKey(code, allowRepeat);
});

window.addEventListener("keyup", (event) => {
  let code = resolveEventCode(event);
  if (!code && lastFallbackCode && pressedKeys.has(lastFallbackCode)) {
    code = lastFallbackCode;
  }
  if (code && code === lastFallbackCode) {
    lastFallbackCode = "";
  }
  const released = releasePhysicalKey(code);
  if (synthShift && !shiftKeys.has(code) && (physicalShifts.size === 0 || !event.shiftKey)) {
    synthShift = false;
    if (pressedKeys.has("ShiftLeft")) {
      changeKey("ShiftLeft", false);
    }
  }
  if (released) {
    event.preventDefault();
  }
});

function handleFocusLoss() {
  if (performance.now() < fullscreenFocusGuardUntil && !document.hidden) {
    clearTimeout(focusGuardTimer);
    focusGuardTimer = setTimeout(() => {
      focusGuardTimer = 0;
      if (!document.hasFocus() || document.hidden) {
        releaseInput();
      } else if (captured) {
        screen.focus({ preventScroll: true });
      }
    }, 160);
    return;
  }
  releaseInput();
}

screen.addEventListener("blur", () => {
  displayScale.stopEdgePan();
  handleFocusLoss();
});
window.addEventListener("blur", () => {
  displayScale.stopEdgePan();
  resetDropOverlay();
  handleFocusLoss();
});
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    displayScale.stopEdgePan();
    resetDropOverlay();
    releaseInput();
  }
});
window.addEventListener("pagehide", () => {
  pageClosing = true;
  for (const session of [...sessions.values()]) {
    endSession(session, "", false);
  }
});
window.addEventListener("pageshow", () => {
  if (pageClosing) pendingReconnects = loadSavedReconnects();
  pageClosing = false;
});

function syncPresetPicker() {
  const val = presetField?.value || "auto";
  const matched = presetOptions.find((opt) => opt.dataset.value === val) || presetOptions[0];
  for (const opt of presetOptions) {
    opt.setAttribute("aria-selected", String(opt === matched));
  }
  if (presetTriggerText && matched) {
    const main = matched.querySelector(".quality-opt-main");
    presetTriggerText.textContent = main ? main.textContent : (PRESET_NAMES[val] || "自动（推荐）");
  }
}

function setPresetMenuOpen(open) {
  if (!presetMenu || !presetTrigger) {
    return;
  }
  presetMenu.hidden = !open;
  presetTrigger.setAttribute("aria-expanded", String(Boolean(open)));
}

try {
  const savedPreset = localStorage.getItem("linzhuo.preset.v2");
  if (savedPreset && [...presetField.options].some((opt) => opt.value === savedPreset)) {
    presetField.value = savedPreset;
  }
} catch {
  // Ignore unavailable storage.
}
syncPresetPicker();

presetField.addEventListener("change", () => {
  syncPresetPicker();
  try {
    localStorage.setItem("linzhuo.preset.v2", presetField.value);
  } catch {
    // Ignore unavailable storage.
  }
});

if (presetTrigger && presetMenu) {
  presetTrigger.addEventListener("click", (event) => {
    event.stopPropagation();
    setPresetMenuOpen(presetMenu.hidden);
  });
  presetTrigger.addEventListener("keydown", (event) => {
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      if (presetMenu.hidden) {
        setPresetMenuOpen(true);
      }
      const idx = Math.max(0, presetOptions.findIndex((o) => o.dataset.value === presetField.value));
      const step = event.key === "ArrowDown" ? 1 : -1;
      const next = presetOptions[(idx + step + presetOptions.length) % presetOptions.length];
      if (next) {
        next.focus();
      }
    } else if (event.key === "Escape") {
      setPresetMenuOpen(false);
    }
  });
  for (const opt of presetOptions) {
    opt.addEventListener("click", (event) => {
      event.stopPropagation();
      const nextVal = opt.dataset.value;
      if (nextVal && presetField.value !== nextVal) {
        presetField.value = nextVal;
        presetField.dispatchEvent(new Event("change", { bubbles: true }));
      } else {
        syncPresetPicker();
      }
      setPresetMenuOpen(false);
    });
    opt.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setPresetMenuOpen(false);
        presetTrigger.focus();
      } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        const idx = presetOptions.indexOf(opt);
        const step = event.key === "ArrowDown" ? 1 : -1;
        const target = presetOptions[(idx + step + presetOptions.length) % presetOptions.length];
        target?.focus();
      }
    });
  }
  document.addEventListener("pointerdown", (event) => {
    if (!presetMenu.hidden && presetPicker && !presetPicker.contains(event.target)) {
      setPresetMenuOpen(false);
    }
  });
  window.addEventListener("blur", () => setPresetMenuOpen(false));
}

async function connectBackgroundForHub(deviceInfo) {
  if (!hubAuthKey || !deviceInfo) {
    throw new Error("本机未启用桌面连接权限");
  }
  const wantRaw = String(deviceInfo.rawId || "").toLowerCase();
  const wantShort = String(deviceInfo.id || "").toLowerCase();
  const found = lastDiscoveredDevices.find((d) => {
    const did = String(d.id || "").toLowerCase();
    return (wantRaw && did === wantRaw) || (wantShort && did.startsWith(wantShort));
  });
  const reqId = found?.id || deviceInfo.rawId || deviceInfo.id;
  if (!reqId) {
    throw new Error("无法确定目标设备 ID");
  }
  const resp = await fetch("/api/host/request", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-LanRemote-Desktop": hubAuthKey,
    },
    signal: timeoutSignal(25000),
    body: JSON.stringify({ id: reqId }),
  });
  const result = await resp.json();
  if (!resp.ok || typeof result?.invite !== "string" || !result.invite.startsWith("lanremote://")) {
    throw new Error(result?.error || "请求目标设备连接失败");
  }
  return await connect(result.invite, presetField.value, {
    deviceId: found?.id || deviceInfo.rawId || "",
    name: found ? displayDeviceName(found) : (deviceInfo.name || "远程电脑"),
    rawName: found?.name || deviceInfo.name || "",
    mac: found?.mac || "",
    address: found?.address || deviceInfo.address || "",
    background: true,
  });
}

hubAgent = createHubAgent({
  authKey: hubAuthKey,
  getSessions: () => sessions,
  getActive: () => active,
  getDevices: () => lastDiscoveredDevices,
  getDeviceGroup,
  getKnownGroups,
  isRemoteHidden: () => remote.hidden,
  sendChannel: send,
  activateSession,
  connectBackground: connectBackgroundForHub,
  syncVisibility: syncSessionVisibility,
  renderTabs: renderSessionTabs,
  captureInput,
  releaseInput,
  showToast: showSwitchToast,
});

window.addEventListener("linzhuo:library-changed", () => hubAgent?.onSessionsChanged());

let lastKvmConflictKey = "";
window.addEventListener("linzhuo:kvm-status", (event) => {
  const hit = matchKvmRemoteConflict(event?.detail, active, !remote.hidden);
  if (!hit.conflict) {
    lastKvmConflictKey = "";
    return;
  }
  if (captured) {
    clearInputCapture();
  }
  const conflictKey = `${hit.deviceId}:${active?.key || active?.deviceId || ""}`;
  if (conflictKey !== lastKvmConflictKey) {
    lastKvmConflictKey = conflictKey;
    showSwitchToast(
      `无界漫游已将键鼠切至 ${hit.name}，避免与当前远控窗口冲突；按 Ctrl+Alt+Home 或连按 3 次 Esc 立即回到本机`,
      false,
      5500,
    );
  }
});

navHomeBtn?.addEventListener("click", () => showHome());

fileManager = createFileManager({
  authKey: hubAuthKey,
  backdrop: document.querySelector("#file-manager-backdrop"),
  onLog: logClient,
});

deskWall = createDeskWall({
  container: document.querySelector("#desk-wall-view"),
  toggleButton: document.querySelector("#desk-wall-toggle"),
  countBadge: document.querySelector("#desk-wall-count"),
  getSessions: () => sessions,
  getActive: () => active,
  getDevices: () => lastDiscoveredDevices,
  getDelegation: (session) => hubAgent?.getDelegation(session) || null,
  getTabName: (session) => curtain.tabName(session),
  isPhoneViewer: phoneViewer,
  canBackgroundConnect: () => Boolean(hubAuthKey),
  isFileTransferBusy,
  sendChannel: send,
  sendFileQueue,
  onEnterWall: () => {
    fileManager?.close();
    setQualityMenuOpen(false);
    setShortcutsPanelOpen(false);
    displays.closeMenu();
    displayScale.closeMenu();
    displayScale.stopEdgePan();
    systemActions.closeMenu();
    captureTools.onSessionChange(null);
    telemetryHud.setActiveSession(null);
    resetDropOverlay();
    if (fullscreen.active) {
      void fullscreen.leave();
    }
    releaseInput();
    workspace.hidden = true;
    remote.hidden = true;
    delete document.body.dataset.remote;
    renderSessionTabs();
  },
  onExitToHome: () => showHome(),
  onActivateSession: (session) => activateSession(session),
  onDisconnectSession: (session) => disconnectSession(session, false),
  onConnectDiscovered: (device) => connectBackgroundForHub({
    rawId: device.id,
    id: device.id,
    name: device.name,
    address: device.address || "",
  }),
  onSyncVisibility: syncSessionVisibility,
  onShowToast: (message, isError) => {
    if (active && !remote.hidden) {
      showSwitchToast(message, isError);
    } else if (isError) {
      showError(message);
    }
  },
  onLog: logClient,
});

window.linzhuoSaveSessionsForUpdate = prepareForUpdateRestart;
renderSessionTabs();

initializeDesktop(
  (invite, meta) => connect(invite, meta?.presetOverride || presetField.value, meta),
  (deviceId) => {
    const existing = sessions.get(deviceId);
    if (existing) {
      activateSession(existing);
    }
  },
  {
    onDevicesUpdated: (discovered) => {
      processPendingReconnects(discovered);
      hubAgent?.onDevicesChanged();
      deskWall?.onDevicesChanged();
    },
    onOpenFileManager: (device) => fileManager?.open(device),
    onCloseFileManager: () => fileManager?.close(),
    getActiveSession: getCodecTargetSession,
    onReconnectVideoCodec: reconnectActiveSessionForCodecChange,
    onVideoCodecPreferenceChange: () => {
      if (active) {
        renderQualityHud(active);
      }
    },
  },
);
