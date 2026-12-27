import { timeoutSignal } from "./compat.js";
import { AndroidTouch } from "./android-touch.js";
import { connectionProblem, pairingEndpoint, pairingFingerprint, reconnectDevice, waitForIce } from "./connection-status.js";
import { displayDeviceName, onAliasesChange } from "./aliases.js";
import { connectDiscoveredDevice, desktopKey, initializeDesktop, rememberOwnerLink, setViewerActive } from "./host.js";
import { logClient } from "./logs.js";
import {
  attachClipboard, clipboardFocusGained, clipboardFocusLost, clipboardMessage,
  clipboardReading, clipboardShortcut, clipboardTransfers, detachClipboard, noteClipboardInput, noteRemoteClipboardWrite,
  performClipboard, readyClipboard,
} from "./clipboard.js";
import { attachFiles, updateFiles } from "./files.js";
import { attachInbox, updateInbox } from "./file-inbox.js";
import {
  attachAudio, audioError, detachAudio, isMicActive, micError, onAudioStateChange,
  receiveAudio, refreshAudioLabels, retryActiveAudio, toggleVoiceInput, updateAudio, voiceInputEnabled,
} from "./audio.js";
import { makeFullscreen } from "./fullscreen.js";
import {
  formatShortcutPair, isShortcutRecording, loadSwitchShortcuts,
  matchesShortcut, onSwitchShortcutsChange, syncNativeSwitchShortcuts,
} from "./shortcuts.js";
import {
  clipboardModifier, isMacPCPair, loadCrossOSKeymap, loadCrossOSWheelInvert,
  mapCrossOSKeyCode, metaKeyLabel, onKeymapChange, shouldSwapAltTab, viewerPlatform,
} from "./keymap.js";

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
const sessionTabs = document.querySelector("#session-tabs");
const hudSwitcher = document.querySelector("#hud-switcher");
const hudSwitcherSep = document.querySelector("#hud-switcher-sep");
const errorMessage = document.querySelector("#error");
const status = document.querySelector("#status");
const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const screenStage = document.querySelector("#screen-stage");
const virtualCursor = document.querySelector("#virtual-cursor");
const loading = document.querySelector("#loading");
const inputHint = document.querySelector("#input-hint");
const shortcutSwitchDot = document.querySelector("#shortcut-switch-dot");
const shortcutSwitch = document.querySelector("#shortcut-switch");
const shortcutSwitchKeys = document.querySelector("#shortcut-switch-keys");
const switchFeedback = document.querySelector("#switch-feedback");
const shortcutMic = document.querySelector("#shortcut-mic");
const shortcutMicKeys = document.querySelector("#shortcut-mic-keys");
const shortcutMicLabel = document.querySelector("#shortcut-mic-label");
const shortcutClipKeys = document.querySelector("#shortcut-clip-keys");
const stats = document.querySelector("#stats");
const streamTelemetry = document.querySelector("#stream-telemetry");
const remoteHud = document.querySelector("#remote-hud");
const hudQualityBtn = document.querySelector("#hud-quality-btn");
const hudQualityLabel = document.querySelector("#hud-quality-label");
const hudQualityPopover = document.querySelector("#hud-quality-popover");
const hudQualityOptions = [...document.querySelectorAll(".hud-quality-opt[data-preset]")];
const hudSendSas = document.querySelector("#hud-send-sas");

const PRESET_NAMES = {
  auto: "自动（推荐）",
  quality: "原画优先",
  wired: "高清流畅",
  balanced: "均衡",
  wifi: "流畅省资源",
};
const PRESET_SHORT = {
  auto: "自动",
  quality: "原画",
  wired: "高清",
  balanced: "均衡",
  wifi: "省流",
};

const RECONNECT_KEY = "linzhuo.autoReconnect.v1";
const sessions = new Map(); // key -> session
let active = null; // currently visible remote session (null = home device list)
let pendingReconnects = loadSavedReconnects();
let switchShortcuts = loadSwitchShortcuts();
let switchToastTimer = 0;
let captured = false;
let telemetryVisible = false;
let moveTimer = 0;
let lastMoveSent = 0;
let pendingMove = null;
let dragPointer = null;
let touchMode = "left";
let pointerStyle = "touch";
let touchButtons = 1;
let scrollGesture = null;
let viewportZoom = 1;
let viewportPanX = 0;
let viewportPanY = 0;
let trackpadPos = { x: 0.5, y: 0.5 };
let trackpadGesture = null;
let lastTrackpadTapAt = 0;
let cursorPulseTimer = 0;
const activeTouches = new Map();
let twoFinger = null;
let androidTouch = null;
const stickyModifiers = new Map(); // code -> "once" | "locked"
const pressedKeys = new Set();
const mappedKeys = new Map(); // physical DOM code -> sent remote code
const pressedButtons = new Set();
const physicalControls = new Set();
const physicalMetas = new Set();
const physicalAlts = new Set();
const controlKeys = new Set(["ControlLeft", "ControlRight"]);
const metaKeys = new Set(["MetaLeft", "MetaRight"]);
const altKeys = new Set(["AltLeft", "AltRight"]);
const remoteModifierCodes = ["ControlLeft", "ControlRight", "MetaLeft", "MetaRight"];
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
if (localOS === "darwin" && shortcutMicKeys) {
  shortcutMicKeys.textContent = "Ctrl+Option+M";
}

const fullscreen = makeFullscreen({
  canCapture: canView,
  capture: captureInput,
  release: releaseInput,
  onError: (message) => showStatus(message, Boolean(active?.hasFrame)),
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
    return list.map((item) => ({ ...item, trying: false }));
  } catch {
    return [];
  }
}

function persistPendingReconnects() {
  try {
    const now = Date.now();
    const list = pendingReconnects
      .filter((item) => item.expiresAt > now)
      .map(({ trying: _trying, ...rest }) => rest);
    if (list.length === 0) {
      localStorage.removeItem(RECONNECT_KEY);
    } else {
      localStorage.setItem(RECONNECT_KEY, JSON.stringify(list));
    }
  } catch {
    // Ignore storage failures.
  }
}

function saveSessionsForAutoReconnect() {
  const now = Date.now();
  const expiresAt = now + 180_000;
  for (const session of sessions.values()) {
    if (!session.fingerprint) continue;
    const existing = pendingReconnects.find((r) => (r.fingerprint || r.oldDeviceId) === session.fingerprint);
    const record = {
      name: session.name,
      fingerprint: session.fingerprint,
      preset: session.preset || presetField.value,
      wasActive: active === session,
      expiresAt,
      trying: false,
    };
    if (existing) {
      Object.assign(existing, record);
    } else {
      pendingReconnects.push(record);
    }
  }
  persistPendingReconnects();
  if (pendingReconnects.length > 0) {
    logClient("reconnect", `saved ${pendingReconnects.length} session(s) for auto-reconnect after update`);
  }
}

function queueHostUpdatingReconnect(session, nextVersion, customMessage) {
  session.updating = true;
  const label = nextVersion ? `v${nextVersion}` : "新版本";
  const routed = [session.viewerLink, session.hostLink].some((link) => link === "vpn" || link === "routed");
  const canReconnect = session.fingerprint && !routed;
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
    trying: false,
  };
  if (existing) {
    Object.assign(existing, record);
  } else {
    pendingReconnects.push(record);
  }
  persistPendingReconnects();
}

function processPendingReconnects(discovered) {
  if (window.linzhuoPhoneHost?.nearby) return;
  if (pendingReconnects.length === 0) {
    return;
  }
  const now = Date.now();
  const before = pendingReconnects.length;
  pendingReconnects = pendingReconnects.filter((entry) => entry.expiresAt > now);
  if (pendingReconnects.length !== before) {
    persistPendingReconnects();
  }
  for (const entry of pendingReconnects) {
    if (entry.trying) {
      continue;
    }
    const dev = reconnectDevice(entry, discovered);
    if (!dev || sessions.has(dev.id)) {
      continue;
    }
    entry.trying = true;
    logClient("reconnect", `device back online (${dev.address}), auto-reconnecting`, dev.name);
    showSwitchToast(`${dev.name} 已重启上线，正在自动重连…`);
    void (async () => {
      // Wait briefly for the newly launched host to finish initializing its listener.
      await new Promise((r) => setTimeout(r, 450));
      const ok = await connectDiscoveredDevice(dev, entry.preset || "");
      if (ok) {
        pendingReconnects = pendingReconnects.filter((item) => item !== entry);
        persistPendingReconnects();
      } else {
        entry.trying = false;
      }
    })();
  }
}

function showStatus(label, live = false) {
  status.textContent = label;
  status.dataset.live = String(live);
}

function renderMicHint() {
  if (!shortcutMicLabel) {
    return;
  }
  const on = voiceInputEnabled();
  const live = Boolean(active && isMicActive(active));
  shortcutMicLabel.textContent = on ? (live ? "麦克风 开" : "麦克风 开·未就绪") : "麦克风 关";
  shortcutMic.dataset.on = String(on);
  shortcutMic.dataset.live = String(live);
  shortcutMic.setAttribute("aria-pressed", String(on));
}

function renderCapabilityHints(session) {
  remoteHud?.classList.toggle("desktop-session", !mobileViewer() && !isMobileTouchUi());
  const viewOnly = session.inputSupported === false;
  remote.dataset.viewOnly = String(viewOnly);
  hudSendSas.hidden = viewOnly || (!session.serviceMode && session.hostOS !== "windows");
  hudSendSas.title = session.serviceMode
    ? "向 Windows 发送 Ctrl+Alt+Del（Ctrl+Alt+End）"
    : "查看如何在被控 Windows 上开启锁屏登录";
  const clipboard = !viewOnly && session.clipboardSupported === true;
  remote.dataset.textInput = String(clipboard);
  const copyModifier = clipboardModifier(localOS, session.hostOS, crossOSKeymap);
  shortcutClipKeys.textContent = (copyModifier === "ctrlKey" ? "Ctrl" : metaKeyLabel(localOS)) + "+C/V";
  document.querySelector("#shortcut-clip").hidden = !clipboard;
  document.querySelector("#shortcut-clip-dot").hidden = !clipboard;
  document.querySelector("#shortcut-clip-label").textContent =
    session.clipboardFilesSupported && desktopKey ? "剪贴板与文件" : "文本剪贴板";
  const micUnavailable = mobileViewer() || ((viewOnly || session.hostOS === "linux") && !session.micSupported);
  shortcutMic.hidden = micUnavailable;
  document.querySelector("#shortcut-mic-dot").hidden = micUnavailable;
  updateInputHint();
  syncVirtualCursor();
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

function updateInputHint() {
  screen.dataset.captured = String(captured);
  if (active?.picture) {
    active.picture.dataset.captured = String(captured);
  }
  if (!inputHint) {
    return;
  }
  if (active?.inputSupported === false) {
    inputHint.textContent = "仅观看";
  } else if (active?.hostOS === "android" && isMobileTouchUi()) {
    inputHint.textContent = "轻点、长按或滑动操作对方手机";
  } else if (captured) {
    const key = document.createElement("kbd");
    key.textContent = "F8";
    inputHint.replaceChildren(key, " 释放键鼠");
  } else {
    inputHint.textContent = "点击画面操作键鼠";
  }
}

function syncTelemetry(session) {
  if (!streamTelemetry) {
    return;
  }
  streamTelemetry.textContent = session?.telemetryText || "";
  streamTelemetry.dataset.warn = String(Boolean(session?.telemetryWarn));
  streamTelemetry.hidden = !telemetryVisible || !session?.telemetryText;
}

function captureInput() {
  if (canCapture()) {
    const wasCaptured = captured;
    screen.focus({ preventScroll: true });
    captured = true;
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
    return;
  }
  const { width, height } = screen.getBoundingClientRect();
  const { videoWidth, videoHeight } = active.video;
  active.picture.hidden = false;
  if (!width || !height || !videoWidth || !videoHeight) {
    active.picture.dataset.waiting = "true";
    active.picture.style.width = "";
    active.picture.style.height = "";
    return;
  }
  delete active.picture.dataset.waiting;
  const scale = Math.min(width / videoWidth, height / videoHeight);
  active.picture.style.width = videoWidth * scale + "px";
  active.picture.style.height = videoHeight * scale + "px";
  applyViewportTransform(false);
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
    delete session.picture.dataset.waiting;
    enableInputWhenReady(session);
  } else if (active === session) {
    sizePicture();
  }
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
  const previousCount = sessionTabs.childElementCount;
  const focused = document.activeElement;
  const focusIndex = sessionTabs.contains(focused)
    ? [...sessionTabs.querySelectorAll("button")].indexOf(focused) : -1;
  sessionTabs.hidden = list.length === 0;
  const tabFrag = new DocumentFragment();

  if (list.length > 0) {
    const homeBtn = document.createElement("button");
    homeBtn.type = "button";
    homeBtn.className = "session-tab";
    homeBtn.setAttribute("aria-current", String(active === null));
    homeBtn.title = "返回设备列表（可同时连接更多设备）";
    homeBtn.textContent = "设备";
    homeBtn.addEventListener("click", () => showHome());
    tabFrag.append(homeBtn);
  }

  for (const session of list) {
    const group = document.createElement("div");
    group.className = "session-tab";
    group.dataset.active = String(active === session);
    const tab = document.createElement("button");
    tab.type = "button";
    tab.className = "session-tab-open";
    tab.setAttribute("aria-current", String(active === session));
    tab.title = session.name;

    const dot = document.createElement("span");
    dot.className = "session-tab-dot";
    dot.dataset.live = String(Boolean(session.hasFrame));

    const label = document.createElement("span");
    label.className = "session-tab-name";
    label.textContent = session.name;

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "session-tab-close";
    closeBtn.textContent = "×";
    closeBtn.title = `断开 ${session.name}`;
    closeBtn.setAttribute("aria-label", closeBtn.title);
    closeBtn.addEventListener("click", () => {
      window.linzhuoPhoneHost?.resume?.forget();
      endSession(session);
    });

    tab.append(dot, label);
    tab.addEventListener("click", () => activateSession(session));
    group.append(tab, closeBtn);
    tabFrag.append(group);
  }
  sessionTabs.replaceChildren(tabFrag);
  if (focusIndex >= 0 && list.length) {
    const buttons = sessionTabs.querySelectorAll("button");
    const next = buttons[Math.min(focusIndex, buttons.length - 1)];
    // Avoid aiming a repeated Enter at the next device's disconnect button.
    const restore = list.length + 1 < previousCount && next.matches(".session-tab-close")
      ? next.previousElementSibling : next;
    restore.focus();
  } else if (active && !fullscreen.active && !mobileViewer()) {
    sessionTabs.querySelector('[aria-current="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  // Fullscreen / HUD quick switcher when 2+ PCs are connected
  const showSwitcher = list.length >= 2;
  hudSwitcher.hidden = !showSwitcher;
  hudSwitcherSep.hidden = !showSwitcher;
  if (shortcutSwitchDot) {
    shortcutSwitchDot.hidden = !showSwitcher;
  }
  if (shortcutSwitch) {
    shortcutSwitch.hidden = !showSwitcher;
  }
  if (shortcutSwitchKeys) {
    shortcutSwitchKeys.textContent = formatShortcutPair(switchShortcuts.prev, switchShortcuts.next);
  }
  if (showSwitcher) {
    const hudFrag = new DocumentFragment();
    for (const session of list) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "hud-switch-btn";
      btn.setAttribute("aria-current", String(active === session));
      btn.textContent = session.name;
      btn.title = `切换到 ${session.name}`;
      btn.addEventListener("click", () => activateSession(session));
      hudFrag.append(btn);
    }
    hudSwitcher.replaceChildren(hudFrag);
  } else {
    hudSwitcher.replaceChildren();
  }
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
  hudQualityPopover.hidden = !open;
  hudQualityBtn.setAttribute("aria-expanded", String(open));
  if (remoteHud) {
    if (open) {
      remoteHud.dataset.menuOpen = "true";
    } else {
      delete remoteHud.dataset.menuOpen;
    }
  }
}

function renderQualityHud(session) {
  if (!hudQualityBtn || !hudQualityLabel) {
    return;
  }
  const key = normalizePresetKey(session?.preset);
  const adapted = key === "auto" && Boolean((session?.bitrateLevel || 0) > 0 || (session?.perfLevel || 0) > 0);
  hudQualityLabel.textContent = adapted ? "自动·调节中" : (PRESET_SHORT[key] || "自动");
  hudQualityBtn.dataset.adapted = String(adapted);
  for (const opt of hudQualityOptions) {
    opt.setAttribute("aria-checked", String(opt.dataset.preset === key));
  }
}

function sendSas(session) {
  setQualityMenuOpen(false);
  if (session?.inputSupported === false) return;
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
  const wirePreset = chosen === "auto" && isConstrainedLink(active.viewerLink) ? "auto-wifi" : chosen;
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
  setQualityMenuOpen(false);
  if (fullscreen.active) {
    void fullscreen.leave();
  }
  releaseInput();
  resetViewportZoom(true);
  clearStickyModifiers();
  if (active?.picture) {
    active.picture.hidden = true;
  }
  active = null;
  attachAudio(null);
  attachClipboard(null);
  attachFiles(null);
  attachInbox(null);
  remote.hidden = true;
  workspace.hidden = false;
  delete document.body.dataset.remote;
  if (message) {
    showError(message);
  }
  syncSessionVisibility();
  renderSessionTabs();
  syncVirtualCursor();
  emitSessionChange();
}

const BG_PAUSE_DELAY_MS = 8000;

function syncSessionVisibility() {
  const pageHidden = document.visibilityState === "hidden";
  for (const s of sessions.values()) {
    const shouldBeHidden = s !== active || remote.hidden || pageHidden;
    if (!shouldBeHidden) {
      if (s.bgPauseTimer) {
        clearTimeout(s.bgPauseTimer);
        s.bgPauseTimer = 0;
      }
      if (s.bgPaused) {
        s.bgPaused = false;
        send(s.control, { type: "visibility", hidden: false });
      }
      if (s.video?.paused && s.stream) {
        void s.video.play().catch(() => {});
      }
    } else if (s.backgroundPauseSupported && !s.bgPaused && !s.bgPauseTimer && s.control?.readyState === "open") {
      s.bgPauseTimer = setTimeout(() => {
        s.bgPauseTimer = 0;
        if (!sessions.has(s.key)) {
          return;
        }
        const stillHidden = s !== active || remote.hidden || document.visibilityState === "hidden";
        if (stillHidden && !s.bgPaused && s.control?.readyState === "open") {
          s.bgPaused = true;
          s.prevStats = null;
          send(s.control, { type: "visibility", hidden: true });
        }
      }, BG_PAUSE_DELAY_MS);
    }
  }
}

function activateSession(session) {
  setQualityMenuOpen(false);
  if (!session || !sessions.has(session.key)) {
    return;
  }
  if (active === session && !remote.hidden) {
    sizePicture();
    return;
  }
  releaseInput();
  resetViewportZoom(true);
  clearStickyModifiers();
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
  workspace.hidden = true;
  remote.hidden = false;
  document.body.dataset.remote = "true";
  renderCapabilityHints(session);

  loading.hidden = session.hasFrame;
  sessionBar.hidden = false;
  showStatus(session.statusLabel, session.statusLive);
  stats.textContent = session.statsText;
  stats.hidden = !session.statsText;
  renderQualityHud(session);
  syncTelemetry(session);

  attachClipboard(session.inputSupported === false ? null : session.control, session);
  attachFiles(session);
  updateFiles(session, { supported: session.filesSupported, ready: session.hasFrame && session.control.readyState === "open" });
  attachInbox(session);
  updateInbox(session, { supported: session.fileReceiveSupported, ready: session.hasFrame && session.control.readyState === "open" });
  attachAudio(session);

  sizePicture();
  syncSessionVisibility();
  renderSessionTabs();
  if (canCapture() && document.hasFocus()) {
    captureInput();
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
  if (wasActive) {
    setQualityMenuOpen(false);
    releaseInput();
  }
  sessions.delete(session.key);
  if (message) window.linzhuoPhoneHost?.resume?.lost(session.deviceId);
  detachClipboard(session.control);
  detachAudio(session);
  if (wasActive) {
    attachFiles(null);
    attachInbox(null);
  }
  clearTimeout(session.setupTimer);
  clearTimeout(session.recoveryTimer);
  clearTimeout(session.bgPauseTimer);
  clearInterval(session.statsTimer);
  session.abort.abort();
  session.peer.close();
  if (notifyHost) {
    postDisconnect(session);
  }

  session.video.srcObject = null;
  session.picture.remove();
  syncHostViewerState();
  logClient("session", `ended reason=${message || "manual"} remaining=${sessions.size}`, session.name, message ? "warn" : "info");

  if (wasActive) {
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
  window.linzhuoPhoneHost?.resume?.forget();
  endSession(active, "", false);
  return true;
}

function enableInputWhenReady(session) {
  if (sessions.get(session.key) !== session || !session.hasFrame || session.control.readyState !== "open") {
    return;
  }
  clearTimeout(session.setupTimer);
  window.linzhuoPhoneHost?.resume?.connected(session.deviceId);
  session.setupStage = "ready";
  session.statusLabel = isMicActive(session) ? "已连接 · 语音已通" : "已连接";
  session.statusLive = true;
  readyClipboard(session.control);
  updateAudio(session, { ready: true });
  if (!session.statsTimer) {
    session.statsTimer = setInterval(() => void updateStats(session), 1500);
  }
  renderSessionTabs();
  if (active === session) {
    loading.hidden = true;
    showStatus(session.statusLabel, true);
    updateFiles(session, { supported: session.filesSupported, ready: true });
    updateInbox(session, { supported: session.fileReceiveSupported, ready: true });
    sizePicture();
    if (!captured && document.hasFocus()) {
      captureInput();
    }
    syncVirtualCursor();
    emitSessionChange();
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
  const res = session.video.videoWidth && session.video.videoHeight
    ? `${session.video.videoWidth}×${session.video.videoHeight}`
    : "等待画面";
  const parts = [`${proto} ${linkSummary(session)}`, res];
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

  const shortValues = [];
  if (session.video.videoWidth && session.video.videoHeight) {
    shortValues.push(`${session.video.videoWidth}×${session.video.videoHeight}`);
  }
  if (fps !== null) {
    shortValues.push(`${fps} FPS`);
  }
  if (rttMs >= 0) {
    shortValues.push(`${rttMs} ms`);
  }
  session.statsText = shortValues.join(" · ");
  session.telemetryText = parts.join(" · ");
  session.telemetryWarn = Boolean(stalled);

  if (active === session) {
    stats.textContent = session.statsText;
    stats.hidden = !session.statsText;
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
      hidden: Boolean(session.picture.hidden || session.picture.dataset.waiting === "true"),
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
  session.setupTimer = setTimeout(() => endSession(session, `${session.name}：${connectionProblem(session)}`), 25000);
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
    clearTimeout(session.recoveryTimer);
    switch (session.peer.connectionState) {
      case "connected":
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
        }
        if (session.hasFrame) {
          enableInputWhenReady(session);
        }
        break;
      case "disconnected":
        if (active === session) {
          releaseInput();
          showStatus("连接中断，等待恢复");
        }
        session.statusLabel = "连接中断，等待恢复";
        session.statusLive = false;
        readyClipboard(session.control, false);
        updateAudio(session, { ready: false });
        if (active === session) {
          updateFiles(session, { ready: false });
          updateInbox(session, { ready: false });
        }
        session.recoveryTimer = setTimeout(() => endSession(session, `${session.name} 连接已中断`), 5000);
        break;
      case "failed":
        endSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name}：${connectionProblem(session)}`);
        break;
      case "closed":
        endSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name} 远程连接已关闭`);
        break;
    }
  });

  session.peer.addEventListener("track", (event) => {
    if (!sessions.has(session.key)) {
      return;
    }
    if (event.receiver) {
      try {
        if ("playoutDelayHint" in event.receiver) {
          event.receiver.playoutDelayHint = 0;
        }
        if ("jitterBufferTarget" in event.receiver) {
          event.receiver.jitterBufferTarget = 0;
        }
      } catch {
        // Ignore unsupported low-latency receiver hints.
      }
    }
    if (event.track.kind === "audio") {
      receiveAudio(session, event.track, event.receiver);
    } else if (event.track.kind === "video") {
      session.stream = new MediaStream([event.track]);
      session.video.srcObject = session.stream;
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
    endSession(session, session.updating ? (session.updatingNotice || `${session.name} 正在重启更新，等待自动重连…`) : `${session.name}：${problem}`);
  });
  session.control.addEventListener("message", (event) => {
    if (!sessions.has(session.key) || typeof event.data !== "string" || event.data.length > 60 * 1024) {
      return;
    }
    try {
      const message = JSON.parse(event.data);
      if (message.type === "host-updating") {
        queueHostUpdatingReconnect(
          session,
          typeof message.version === "string" ? message.version : "",
          typeof message.message === "string" ? message.message : "",
        );
      } else if (message.type === "error" && typeof message.message === "string") {
        endSession(session, message.message, true, false);
      } else if (message.type === "sas-result" && typeof message.message === "string" && active === session) {
        showSwitchToast(message.message, message.ok !== true);
      } else if (message.type === "uipi-blocked" && active === session && session.hostOS === "windows") {
        showSwitchToast("Windows 已拦截本次操作，请在被控电脑上确认权限。", true);
      } else if (message.type === "audio-error") {
        audioError(session, message.message);
      } else if (message.type === "mic-error") {
        micError(session, message.message, typeof message.reason === "string" ? message.reason : "");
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
        if (typeof message.reason === "string" && message.reason && !message.reason.includes("手动")) {
          logClient("adapt", `${message.width || "?"}x${message.height || "?"}@${message.fps || "?"}fps ${session.capKbps}kbps (${message.reason})`, session.name);
        }
        if (active === session) {
          renderQualityHud(session);
        }
      } else if (message.type === "capabilities" || message.type === "clipboard-result" || message.type === "clipboard-result-chunk") {
        if (message.type === "capabilities") {
          // Native mobile viewers lack desktop clipboard and file endpoints.
          if (mobileViewer()) {
            message.files = false;
            message.fileReceive = false;
            message.clipboardAnchor = false;
            message.clipboardFiles = false;
            message.mic = false;
          }
          // Desktop hosts can omit input. A phone must explicitly grant control.
          if ((message.hostOS ?? session.hostOS) === "android") message.input = message.input === true;
          if (typeof message.input === "boolean") {
            const wasViewOnly = session.inputSupported === false;
            session.inputSupported = message.input;
            if (!message.input) {
              detachClipboard(session.control);
              if (active === session && captured) {
                if (pressedKeys.size || pressedButtons.size) releaseChannelInput(session.control, true);
                clearInputCapture();
              }
            } else if (wasViewOnly && active === session) {
              attachClipboard(session.control, session);
              readyClipboard(session.control, session.hasFrame);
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
          session.serviceMode = message.serviceMode === true;
          session.backgroundPauseSupported = message.backgroundPause === true;
          session.positionedWheel = message.positionedWheel === true;
          session.filesSupported = message.files === true;
          session.fileReceiveSupported = message.fileReceive === true;
          session.clipboardSupported = message.clipboard === true;
          session.clipboardWriteSupported = message.clipboardWrite === true;
          session.clipboardFilesSupported = message.clipboardFiles === true;
          session.micSupported = message.mic === true;
          syncSessionVisibility();
          if (active === session) {
            renderCapabilityHints(session);
            renderQualityHud(session);
            updateFiles(session, { supported: session.filesSupported });
            updateInbox(session, { supported: session.fileReceiveSupported });
          }
          updateAudio(session, {
            supported: message.audio === true,
            micSupported: message.mic === true,
            micDevice: typeof message.micDevice === "string" ? message.micDevice : "",
            micProblem: typeof message.micProblem === "string" ? message.micProblem : "",
          });
        }
        clipboardMessage(session.control, message, event.data);
      }
    } catch {
      // Ignore unknown control messages.
    }
  });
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

function isConstrainedLink(link) {
  return ["wifi", "vpn", "routed"].includes(link);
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
    return new URL(invite).hostname || "远程设备";
  } catch {
    return "远程设备";
  }
}

async function connect(invite, preset, meta = {}) {
  if (!globalThis.RTCPeerConnection) {
    throw new Error("此浏览器无法使用 WebRTC，请用最新版 Chrome、Edge 或 Safari 打开");
  }
  const fingerprint = pairingFingerprint(invite);
  const key = meta.deviceId || fingerprint || invite;
  if (sessions.has(key)) {
    activateSession(sessions.get(key));
    return;
  }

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
    fingerprint,
    deviceId: meta.deviceId || fingerprint,
    mac: meta.mac || "",
    address: meta.address || "",
    preset: normalizePresetKey(preset),
    autoMode: preset === "auto" || preset === "auto-wifi",
    liveQualitySupported: false,
    serviceMode: false,
    backgroundPauseSupported: false,
    bgPaused: false,
    bgPauseTimer: 0,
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
    playError: "",
    viewerLink: "",
    hostLink: "",
    capKbps: 0,
    maxKbps: 0,
    lastTelemetrySent: 0,
    filesSupported: false,
    fileReceiveSupported: false,
  };

  for (const ev of ["playing", "loadeddata", "canplay", "resize"]) {
    video.addEventListener(ev, () => markFrameReady(session));
  }

  sessions.set(key, session);
  logClient("connect", `start preset=${preset} sessions=${sessions.size}`, session.name);
  syncHostViewerState();
  monitorSession(session);
  activateSession(session);
  enterSetupStage(session, "local", "正在准备本机 WebRTC 连接");
  showError();

  try {
    const transceiver = peer.addTransceiver("video", { direction: "recvonly" });
    // Native mobile viewers receive audio only. A desktop viewer adds its
    // microphone track later when the user enables voice input.
    const audioTransceiver = peer.addTransceiver("audio", { direction: mobileViewer() ? "recvonly" : "sendrecv" });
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
    if (capabilities && transceiver.setCodecPreferences) {
      // Keep video/rtx alongside video/h264 so Chromium/WebView2 negotiates
      // RFC 4588 RTX retransmission for smooth Wi-Fi packet-loss recovery.
      const h264WithRtx = capabilities.codecs.filter((codec) => {
        const mime = codec.mimeType.toLowerCase();
        return mime === "video/h264" || mime === "video/rtx";
      });
      const h264Only = h264WithRtx.filter((codec) => codec.mimeType.toLowerCase() === "video/h264");
      if (!h264Only.length) {
        if (navigator.userAgent.includes("Firefox/")) {
          throw new Error("Firefox 尚未提供 WebRTC H.264 解码。请联网，在「附加组件和主题 → 插件」中确认 OpenH264 已安装并启用，再重新连接。");
        }
        throw new Error("当前浏览器没有 H.264 解码能力，请换用 Chrome、Edge 或 Safari");
      }
      try {
        transceiver.setCodecPreferences(h264WithRtx);
      } catch {
        transceiver.setCodecPreferences(h264Only);
      }
    }

    const linkProbe = preset === "auto" ? detectViewerLink(session) : null;
    await peer.setLocalDescription(await peer.createOffer());
    await waitForIce(peer, session.abort.signal);
    let requestedPreset = preset;
    if (preset === "auto") {
      await linkProbe;
      requestedPreset = isConstrainedLink(session.viewerLink) ? "auto-wifi" : "auto";
    }
    const dpr = Math.max(1, Number(window.devicePixelRatio) || 1);
    const viewerWidth = Math.round((window.screen?.width || 0) * dpr);
    const viewerHeight = Math.round((window.screen?.height || 0) * dpr);
    const postOffer = (chosenPreset) => fetch("/api/connect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      signal: session.abort.signal,
      body: JSON.stringify({
        invite,
        preset: chosenPreset,
        offer: peer.localDescription,
        viewerWidth,
        viewerHeight,
      }),
    });
    enterSetupStage(session, "signaling", `正在交换配对信令（${session.endpoint || "被控端"}）`);
    let response = await postOffer(requestedPreset);
    let result = await response.json();
    if (response.status === 400 && (requestedPreset === "auto" || requestedPreset === "auto-wifi")) {
      // Backwards compatibility with <= v0.5.4 hosts that do not know "auto".
      logClient("connect", `host rejected preset=${requestedPreset} (400), retrying legacy preset`, session.name, "warn");
      response = await postOffer(isConstrainedLink(session.viewerLink) ? "balanced" : "wired");
      result = await response.json();
    }
    if (!response.ok) {
      logClient("connect", `/api/connect failed status=${response.status} err=${result?.error || ""}`, session.name, "error");
      throw new Error(result.error || "被控设备拒绝了连接");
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
    if (meta.ownerLink) {
      void rememberOwnerLink(invite).catch((error) => showError(error.message));
    }
  } catch (error) {
    const errMsg = error instanceof Error ? error.message : "连接失败";
    logClient("connect", `failed: ${errMsg}`, session.name, "error");
    endSession(session, `${session.name}：${errMsg}`);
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
  twoFinger = null;
  androidTouch = null;
}

function clearInputCapture(keepTouches = false) {
  if (!keepTouches) clearMobileTouches();
  discardMove();
  releasePointer();
  captured = false;
  clipboardFocusLost();
  setNativeKeyboardHook(false);
  pressedKeys.clear();
  mappedKeys.clear();
  pressedButtons.clear();
  physicalControls.clear();
  physicalMetas.clear();
  physicalAlts.clear();
  altTabSwitched = false;
  updateInputHint();
}

function canView() {
  return Boolean(active?.hasFrame && active.peer.connectionState === "connected"
    && active.control.readyState === "open");
}

function canCapture() {
  if (!canView() || active.inputSupported === false) return false;
  // A new orientation can arrive on the control channel before the video.
  return typeof active.androidLandscape !== "boolean"
    || active.androidLandscape === (active.video.videoWidth > active.video.videoHeight);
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
  pendingMove = null;
}

function flushPendingMove() {
  moveTimer = 0;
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
  if (trackpadGesture?.longPressTimer) {
    clearTimeout(trackpadGesture.longPressTimer);
  }
  trackpadGesture = null;
  if (id !== null && screen.hasPointerCapture(id)) {
    screen.releasePointerCapture(id);
  }
}

function mobileViewer() {
  const platform = document.body.dataset.platform;
  return platform === "android" || platform === "harmony" || platform === "ios";
}

function isMobileTouchUi() {
  return document.body.dataset.mobileUi === "true";
}

function emitSessionChange() {
  window.dispatchEvent(new CustomEvent("linzhuo-session-change", { detail: getActiveSessionInfo() }));
}

export function getActiveSessionInfo() {
  if (!active || remote.hidden) {
    return {
      active: false,
      hostOS: "",
      serviceMode: false,
      inputSupported: false,
      clipboardSupported: false,
      audioSupported: false,
      viewOnly: false,
    };
  }
  const viewOnly = active.inputSupported === false;
  return {
    active: true,
    hostOS: active.hostOS || "",
    androidRecents: active.androidRecents === true,
    androidGestures: Boolean(active.androidGestureEpoch),
    remotePinch: active.remotePinch === true,
    serviceMode: active.serviceMode === true,
    inputSupported: !viewOnly,
    clipboardSupported: !viewOnly && active.clipboardSupported === true,
    clipboardWriteSupported: !viewOnly && active.clipboardWriteSupported === true,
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

function clampViewportPan(zoom, panX, panY) {
  if (!active?.picture || zoom <= 1.001) {
    return { x: 0, y: 0 };
  }
  const screenRect = screen.getBoundingClientRect();
  const baseW = parseFloat(active.picture.style.width) || active.picture.offsetWidth || screenRect.width;
  const baseH = parseFloat(active.picture.style.height) || active.picture.offsetHeight || screenRect.height;
  const maxX = Math.max(0, (baseW * zoom - screenRect.width) / 2);
  const maxY = Math.max(0, (baseH * zoom - screenRect.height) / 2);
  return {
    x: Math.min(maxX, Math.max(-maxX, panX)),
    y: Math.min(maxY, Math.max(-maxY, panY)),
  };
}

function applyViewportTransform(emit = true) {
  if (active?.picture) {
    if (viewportZoom <= 1.001) {
      viewportZoom = 1;
      viewportPanX = 0;
      viewportPanY = 0;
      active.picture.style.transform = "";
    } else {
      const clamped = clampViewportPan(viewportZoom, viewportPanX, viewportPanY);
      viewportPanX = clamped.x;
      viewportPanY = clamped.y;
      active.picture.style.transform = `translate3d(${viewportPanX.toFixed(1)}px, ${viewportPanY.toFixed(1)}px, 0) scale(${viewportZoom.toFixed(4)})`;
    }
  }
  syncVirtualCursor();
  if (emit) {
    window.dispatchEvent(new CustomEvent("linzhuo-viewport-change", { detail: { zoom: viewportZoom } }));
  }
}

export function getViewportZoom() {
  return viewportZoom;
}

export function resetViewportZoom(emit = true) {
  viewportZoom = 1;
  viewportPanX = 0;
  viewportPanY = 0;
  applyViewportTransform(emit);
}

export function setViewportZoom(nextZoom, clientX = null, clientY = null) {
  if (!active?.picture) return 1;
  const clampedZoom = Math.min(4, Math.max(1, Number(nextZoom) || 1));
  if (clampedZoom <= 1.01) {
    resetViewportZoom(true);
    return 1;
  }
  const screenRect = screen.getBoundingClientRect();
  const cx = screenRect.left + screenRect.width / 2;
  const cy = screenRect.top + screenRect.height / 2;
  const fx = clientX !== null ? clientX - cx : 0;
  const fy = clientY !== null ? clientY - cy : 0;
  const ratio = clampedZoom / viewportZoom;
  viewportPanX = fx - (fx - viewportPanX) * ratio;
  viewportPanY = fy - (fy - viewportPanY) * ratio;
  viewportZoom = clampedZoom;
  applyViewportTransform(true);
  return viewportZoom;
}

export function panViewportBy(dx, dy) {
  if (viewportZoom <= 1.001) return;
  viewportPanX += dx;
  viewportPanY += dy;
  applyViewportTransform(false);
}

function syncVirtualCursor() {
  if (!virtualCursor) return;
  const visible = Boolean(
    isMobileTouchUi() && pointerStyle === "trackpad" && active && !remote.hidden
    && active.hasFrame && active.inputSupported !== false && active.picture
  );
  virtualCursor.hidden = !visible;
  if (!visible) return;
  const picRect = active.picture.getBoundingClientRect();
  const scrRect = screen.getBoundingClientRect();
  if (!picRect.width || !picRect.height) return;
  const left = picRect.left - scrRect.left + trackpadPos.x * picRect.width;
  const top = picRect.top - scrRect.top + trackpadPos.y * picRect.height;
  virtualCursor.style.left = `${left.toFixed(1)}px`;
  virtualCursor.style.top = `${top.toFixed(1)}px`;
}

function pulseVirtualCursor(kind) {
  if (!virtualCursor || virtualCursor.hidden) return;
  clearTimeout(cursorPulseTimer);
  delete virtualCursor.dataset.pulse;
  void virtualCursor.offsetWidth;
  virtualCursor.dataset.pulse = kind;
  cursorPulseTimer = setTimeout(() => { delete virtualCursor.dataset.pulse; }, 380);
}

function touchModeButtonMask() {
  if (touchMode === "right") return 2;
  if (touchMode === "middle") return 4;
  return 1;
}

export function setTouchMode(mode) {
  if (!["left", "right", "middle", "scroll"].includes(mode) || mode === touchMode) return;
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
  syncVirtualCursor();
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

function sendTapButtonAt(buttonIndex, position) {
  if (!canCapture() || !position) return false;
  return withStickyModifiers(() => (
    sendPosition("button", position, { button: buttonIndex, down: true }, true)
    && sendPosition("button", position, { button: buttonIndex, down: false }, true)
  ));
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
  if (active?.inputSupported === false || channel?.readyState !== "open") {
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
const supportsAddressOverride = (!window.linzhuoPhoneHost || window.linzhuoPhoneHost.addressOverride === true) && !new URLSearchParams(location.hash.slice(1)).has("harmony");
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
    showManualError("请粘贴被控设备显示的完整配对链接");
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
document.addEventListener("visibilitychange", syncSessionVisibility);
document.querySelector("#hud-home-btn")?.addEventListener("click", () => showHome());
document.querySelector("#hud-disconnect-btn")?.addEventListener("click", disconnectActiveSession);
stats?.addEventListener("click", () => {
  telemetryVisible = !telemetryVisible;
  stats.setAttribute("aria-pressed", String(telemetryVisible));
  syncTelemetry(active);
});
shortcutMic?.addEventListener("click", () => {
  toggleVoiceInput();
  renderMicHint();
});
hudQualityBtn?.addEventListener("click", (event) => {
  event.stopPropagation();
  const nextOpen = Boolean(hudQualityPopover?.hidden);
  if (nextOpen && captured) {
    releaseInput();
  }
  renderQualityHud(active);
  setQualityMenuOpen(nextOpen);
  if (nextOpen && event.detail === 0) {
    hudQualityPopover.querySelector('[aria-checked="true"]')?.focus();
  }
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
document.addEventListener("pointerdown", (event) => {
  if (hudQualityPopover && !hudQualityPopover.hidden && !event.target?.closest?.(".hud-quality-slot")) {
    setQualityMenuOpen(false);
  }
}, true);
renderMicHint();

let heldTouchStickyMods = [];

function releaseHeldTouchStickyMods() {
  if (!heldTouchStickyMods.length) return;
  for (let i = heldTouchStickyMods.length - 1; i >= 0; i--) {
    sendRemoteKey(active?.control, heldTouchStickyMods[i], false);
  }
  heldTouchStickyMods = [];
  consumeOnceModifiers();
}

function twoFingerMetrics() {
  const pts = [...activeTouches.values()];
  if (pts.length < 2) return null;
  const [a, b] = pts;
  return {
    midX: (a.x + b.x) / 2,
    midY: (a.y + b.y) / 2,
    dist: Math.max(1, Math.hypot(b.x - a.x, b.y - a.y)),
  };
}

function beginTwoFingerGesture() {
  androidTouch = null;
  if (dragPointer !== null || trackpadGesture) {
    releaseHeldTouchStickyMods();
    releaseInput({ keepTouches: true });
  }
  const m = twoFingerMetrics();
  if (!m) return;
  const pos = getPosition({ clientX: m.midX, clientY: m.midY }, true) || { x: 0.5, y: 0.5 };
  twoFinger = {
    startDist: m.dist,
    startZoom: viewportZoom,
    startMidX: m.midX,
    startMidY: m.midY,
    prevMidX: m.midX,
    prevMidY: m.midY,
    position: pos,
    startTime: performance.now(),
    moved: false,
    pinched: false,
  };
}

function finishMobileTouchPointer(event, cancelled = false) {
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
  if (twoFinger) {
    if (cancelled) twoFinger.moved = true;
    if (activeTouches.size === 0) {
      const gesture = twoFinger;
      twoFinger = null;
      if (active?.hostOS !== "android" && !cancelled && !gesture.pinched && !gesture.moved
          && (performance.now() - gesture.startTime) < 280 && canCapture()) {
        const targetPos = pointerStyle === "trackpad" ? trackpadPos : gesture.position;
        if (sendTapButtonAt(2, targetPos) && pointerStyle === "trackpad") {
          pulseVirtualCursor("right");
        }
      }
    }
    return true;
  }
  return false;
}

screen.addEventListener("pointerdown", (event) => {
  if (viewerControl(event.target)) {
    return;
  }
  const mobileTouch = isMobileTouchUi() && event.pointerType === "touch";
  if (mobileTouch && canView()) {
    const insideScreen = active?.picture && (active.picture.contains(event.target) || viewportZoom > 1.01
      || pointerStyle === "trackpad" || activeTouches.size > 0);
    if (insideScreen) {
      activeTouches.set(event.pointerId, { x: event.clientX, y: event.clientY });
      if (active.androidGestureEpoch && !twoFinger) {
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
      }
      if (activeTouches.size >= 2) {
        event.preventDefault();
        if (!twoFinger) beginTwoFingerGesture();
        return;
      }
      if (twoFinger) {
        event.preventDefault();
        return;
      }
    }
  }

  if (!canCapture() || !event.isPrimary
      || (dragPointer !== null && dragPointer !== event.pointerId)) {
    return;
  }
  const touch = event.pointerType === "touch" && (active.picture.contains(event.target) || (mobileTouch && pointerStyle === "trackpad"));
  const mouse = event.pointerType === "mouse" && mouseButtons.some(([button]) => button === event.button);
  if (!touch && !mouse) {
    return;
  }

  if (mobileTouch && pointerStyle === "trackpad") {
    event.preventDefault();
    if (clipboardReading()) return;
    captureInput();
    dragPointer = event.pointerId;
    screen.setPointerCapture(event.pointerId);
    if (touchMode === "scroll") {
      scrollGesture = { position: trackpadPos, x: event.clientX, y: event.clientY };
      return;
    }
    const now = performance.now();
    const doubleTapDrag = touchMode === "left" && lastTrackpadTapAt > 0 && (now - lastTrackpadTapAt) < 300;
    const gesture = {
      startX: event.clientX,
      startY: event.clientY,
      lastX: event.clientX,
      lastY: event.clientY,
      moved: false,
      dragging: false,
      rightClicked: false,
      longPressTimer: 0,
    };
    trackpadGesture = gesture;
    if (doubleTapDrag) {
      lastTrackpadTapAt = 0;
      gesture.dragging = true;
      synchronizeButtons(1, trackpadPos);
    } else if (touchMode === "left") {
      gesture.longPressTimer = setTimeout(() => {
        if (trackpadGesture !== gesture || gesture.moved || gesture.dragging) return;
        gesture.rightClicked = true;
        if (sendTapButtonAt(2, trackpadPos)) {
          pulseVirtualCursor("right");
        }
      }, 480);
    }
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
    touchButtons = touch ? touchModeButtonMask() : 1;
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
    if (twoFinger && activeTouches.size >= 2) {
      const m = twoFingerMetrics();
      if (!m) return;
      const dx = m.midX - twoFinger.prevMidX;
      const dy = m.midY - twoFinger.prevMidY;
      const distDelta = Math.abs(m.dist - twoFinger.startDist);
      const midDelta = Math.hypot(m.midX - twoFinger.startMidX, m.midY - twoFinger.startMidY);
      if (!twoFinger.pinched && !twoFinger.moved && distDelta > 18 && distDelta > midDelta * 1.15) {
        twoFinger.pinched = true;
      } else if (!twoFinger.pinched && twoFinger.moved && distDelta > 30 && distDelta > midDelta * 1.25) {
        twoFinger.pinched = true;
      }
      if (twoFinger.pinched) {
        const nextZoom = twoFinger.startZoom * (m.dist / twoFinger.startDist);
        setViewportZoom(nextZoom, m.midX, m.midY);
        if (viewportZoom > 1.01) panViewportBy(dx, dy);
      } else if (twoFinger.moved || midDelta > 8) {
        twoFinger.moved = true;
        if (viewportZoom > 1.05) {
          panViewportBy(dx, dy);
        } else if (active?.hostOS !== "android" && canCapture() && (dx || dy)) {
          captureInput();
          sendWheel(twoFinger.position, -dx * 1.4, -dy * 1.4);
        }
      }
      twoFinger.prevMidX = m.midX;
      twoFinger.prevMidY = m.midY;
      return;
    }
    if (twoFinger) return;
  }

  if (!captured || !event.isPrimary) {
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
  if (dragging && trackpadGesture) {
    const dx = event.clientX - trackpadGesture.lastX;
    const dy = event.clientY - trackpadGesture.lastY;
    trackpadGesture.lastX = event.clientX;
    trackpadGesture.lastY = event.clientY;
    if (!trackpadGesture.moved && Math.hypot(event.clientX - trackpadGesture.startX, event.clientY - trackpadGesture.startY) > 6) {
      trackpadGesture.moved = true;
      clearTimeout(trackpadGesture.longPressTimer);
      trackpadGesture.longPressTimer = 0;
    }
    if (trackpadGesture.moved && active?.picture) {
      const baseRect = active.picture.getBoundingClientRect();
      const scaleW = Math.max(180, baseRect.width / Math.max(1, viewportZoom));
      const scaleH = Math.max(140, baseRect.height / Math.max(1, viewportZoom));
      const speed = 1.35 / Math.max(1, viewportZoom * 0.75);
      trackpadPos = {
        x: Math.min(1, Math.max(0, trackpadPos.x + (dx / scaleW) * speed)),
        y: Math.min(1, Math.max(0, trackpadPos.y + (dy / scaleH) * speed)),
      };
      syncVirtualCursor();
      pendingMove = trackpadPos;
      const now = performance.now();
      const elapsed = now - lastMoveSent;
      if (elapsed >= 6) {
        clearTimeout(moveTimer);
        flushPendingMove();
      } else if (!moveTimer) {
        moveTimer = setTimeout(flushPendingMove, Math.max(1, Math.ceil(6 - elapsed)));
      }
    }
    return;
  }
  if (!dragging && (event.pointerType !== "mouse" || dragPointer !== null
      || viewerControl(event.target) || clipboardReading())) {
    return;
  }
  pendingMove = getPosition(event, dragging);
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
    if (elapsed >= 6) {
      clearTimeout(moveTimer);
      flushPendingMove();
    } else if (!moveTimer) {
      moveTimer = setTimeout(flushPendingMove, Math.max(1, Math.ceil(6 - elapsed)));
    }
  }
});

window.addEventListener("pointerup", (event) => {
  if (isMobileTouchUi() && event.pointerType === "touch") {
    if (finishMobileTouchPointer(event)) {
      event.preventDefault();
      return;
    }
  }
  if (event.pointerId !== dragPointer) {
    return;
  }
  if (trackpadGesture) {
    const gesture = trackpadGesture;
    clearTimeout(gesture.longPressTimer);
    if (gesture.dragging) {
      synchronizeButtons(0, trackpadPos);
    } else if (!gesture.moved && !gesture.rightClicked) {
      const btn = touchMode === "right" ? 2 : touchMode === "middle" ? 1 : 0;
      sendTapButtonAt(btn, trackpadPos);
      if (btn === 0) lastTrackpadTapAt = performance.now();
    }
    releasePointer();
    event.preventDefault();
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
    finishMobileTouchPointer(event, true);
  }
  if (event.pointerId === dragPointer) {
    releaseHeldTouchStickyMods();
    releaseInput();
  }
}

screen.addEventListener("pointercancel", cancelPointer);
screen.addEventListener("lostpointercapture", (event) => {
  // A touch target can lose its implicit capture when the screen takes over.
  if (event.target === screen && !twoFinger) cancelPointer(event);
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
  if (!captured || !position || viewerControl(event.target)) {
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

function showSwitchToast(message, isError = false) {
  if (!switchFeedback) {
    return;
  }
  clearTimeout(switchToastTimer);
  switchFeedback.textContent = message;
  switchFeedback.dataset.error = String(Boolean(isError));
  switchFeedback.hidden = !message;
  if (message) {
    switchToastTimer = setTimeout(() => {
      switchFeedback.hidden = true;
      delete switchFeedback.dataset.error;
    }, isError ? 7000 : 1800);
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

onSwitchShortcutsChange((next) => {
  switchShortcuts = next;
  if (shortcutSwitchKeys) {
    shortcutSwitchKeys.textContent = formatShortcutPair(next.prev, next.next);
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
    renderSessionTabs();
    refreshAudioLabels();
  }
});
syncNativeSwitchShortcuts(switchShortcuts);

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

function isEditableTarget(target) {
  return target instanceof Element && Boolean(target.closest("input, textarea, select, [contenteditable]"));
}

window.addEventListener("keydown", (event) => {
  const { code } = event;
  if (code === "Escape" && hudQualityPopover && !hudQualityPopover.hidden) {
    event.preventDefault();
    setQualityMenuOpen(false);
    if (hudQualityPopover.contains(event.target)) hudQualityBtn?.focus();
    return;
  }
  const isMacFullToggle = localOS === "darwin" && code === "KeyF" && event.ctrlKey && event.metaKey && !event.altKey && !event.shiftKey;
  if ((code === "F11" || isMacFullToggle) && (canView() || fullscreen.active)) {
    event.preventDefault();
    if (!event.repeat) {
      void (fullscreen.active ? fullscreen.leave() : fullscreen.enter());
    }
    return;
  }
  if (code === "F8" && (captured || fullscreen.active)) {
    event.preventDefault();
    if (fullscreen.active) {
      void fullscreen.leave();
    } else {
      releaseInput();
    }
    return;
  }
  if (!isShortcutRecording() && sessions.size > 0 && !isEditableTarget(event.target)) {
    if (!shortcutMic.hidden && code === "KeyM" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey) {
      event.preventDefault();
      if (!event.repeat) {
        toggleVoiceInput();
        renderMicHint();
      }
      return;
    }
    if (code === "End" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey
        && active?.inputSupported !== false && (active?.serviceMode || active?.hostOS === "windows")) {
      event.preventDefault();
      if (!event.repeat) {
        sendSas(active);
      }
      return;
    }
    if (matchesShortcut(event, switchShortcuts.prev)) {
      event.preventDefault();
      if (!event.repeat) {
        switchSession(-1);
      }
      return;
    }
    if (matchesShortcut(event, switchShortcuts.next)) {
      event.preventDefault();
      if (!event.repeat) {
        switchSession(1);
      }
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
  const shortcut = document.body.dataset.platform !== "android" && document.body.dataset.platform !== "ios" && clipboardShortcut({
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
  const allowRepeat = Boolean(event.repeat && !event.ctrlKey && !event.altKey && !event.metaKey);
  pressPhysicalKey(code, allowRepeat);
});

window.addEventListener("keyup", (event) => {
  if (releasePhysicalKey(event.code)) {
    event.preventDefault();
  }
});

screen.addEventListener("blur", releaseInput);
window.addEventListener("blur", releaseInput);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    releaseInput();
  }
});
window.addEventListener("pagehide", () => {
  for (const session of [...sessions.values()]) {
    endSession(session, "", false);
  }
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

initializeDesktop(
  (invite, meta) => connect(invite, meta?.presetOverride || presetField.value, meta),
  (deviceId) => {
    const existing = sessions.get(deviceId);
    if (existing) {
      activateSession(existing);
    }
  },
  {
    onDevicesUpdated: processPendingReconnects,
    onBeforeLocalRestart: saveSessionsForAutoReconnect,
  },
);
