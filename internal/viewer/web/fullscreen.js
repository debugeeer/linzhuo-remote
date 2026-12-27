import { platformShortcuts } from "./shortcuts.js";

const screen = document.querySelector("#screen");
const hud = document.querySelector("#remote-hud");
const hudHotzone = document.querySelector("#hud-hotzone");
const hudPinBtn = document.querySelector("#hud-pin-btn");
const shortcutFullscreen = document.querySelector("#shortcut-fullscreen");
const shortcutFullscreenLabel = document.querySelector("#shortcut-fullscreen-label");
const targetFileFeedback = document.querySelector("#target-file-feedback");

const HUD_PIN_STORAGE_KEY = "linzhuo.hudPinned.v1";
const HUD_INITIAL_AUTOHIDE_MS = 2600;
const HUD_LEAVE_HIDE_MS = 380;
const HUD_PEEK_IDLE_MS = 2200;

function loadHudPinned() {
  try {
    return localStorage.getItem(HUD_PIN_STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

function saveHudPinned(pinned) {
  try {
    localStorage.setItem(HUD_PIN_STORAGE_KEY, pinned ? "1" : "0");
  } catch {
    // Ignore storage errors.
  }
}

export function makeFullscreen({ canCapture, capture, release, onError, onLog }) {
  let requested = false;
  let transitioning = false;
  let documentFullscreen = false;
  let nativeFullscreen = false;
  let pinned = loadHudPinned();
  let pointerInsideHud = false;
  let hideTimer = 0;
  let stickyUntil = 0;

  function shouldAutoHide() {
    return Boolean(requested || !pinned);
  }

  function renderPinButton() {
    if (!hudPinBtn) {
      return;
    }
    hudPinBtn.setAttribute("aria-pressed", String(pinned));
    hudPinBtn.title = pinned
      ? "取消固定侧边栏（恢复移开鼠标后自动收起）"
      : "固定侧边栏（默认移开鼠标后自动收起）";
  }

  function setCollapsedVisual(collapsed) {
    if (!hud) {
      return;
    }
    if (collapsed) {
      delete hud.dataset.peek;
    } else {
      if (hud.dataset.peek !== "true" && !hud.contains(document.activeElement)) hud.scrollTop = 0;
      hud.dataset.peek = "true";
    }
    if (hudHotzone) {
      hudHotzone.dataset.collapsed = String(collapsed);
      hudHotzone.setAttribute("aria-expanded", String(!collapsed));
    }
  }

  function keepHudOpen() {
    return pointerInsideHud || hud?.dataset.menuOpen === "true" || hud?.contains(document.activeElement);
  }

  function scheduleHideHud(delayMs = HUD_LEAVE_HIDE_MS) {
    if (!shouldAutoHide() || keepHudOpen()) {
      return;
    }
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => {
      if (shouldAutoHide() && !keepHudOpen()) {
        setCollapsedVisual(true);
      }
    }, delayMs);
  }

  function revealHud(delayMs = HUD_INITIAL_AUTOHIDE_MS) {
    if (!hud) {
      return;
    }
    if (!shouldAutoHide()) {
      clearTimeout(hideTimer);
      stickyUntil = 0;
      return;
    }
    clearTimeout(hideTimer);
    stickyUntil = Date.now() + delayMs;
    setCollapsedVisual(false);
    if (!pointerInsideHud && hud.dataset.menuOpen !== "true") {
      scheduleHideHud(delayMs);
    }
  }

  function peekHud() {
    if (!shouldAutoHide()) {
      return;
    }
    clearTimeout(hideTimer);
    stickyUntil = 0;
    setCollapsedVisual(false);
    if (!pointerInsideHud && hud?.dataset.menuOpen !== "true") {
      scheduleHideHud(HUD_PEEK_IDLE_MS);
    }
  }

  function collapseHud() {
    if (!hud) {
      return;
    }
    if (pinned && !requested) {
      pinned = false;
      saveHudPinned(false);
    }
    renderPinButton();
    pointerInsideHud = false;
    stickyUntil = 0;
    clearTimeout(hideTimer);
    hud.dataset.autohide = "true";
    if (hudHotzone) {
      hudHotzone.hidden = false;
    }
    setCollapsedVisual(true);
  }

  function applyAutoHide(peekNow = true, delayMs = HUD_INITIAL_AUTOHIDE_MS) {
    if (!hud) {
      return;
    }
    renderPinButton();
    clearTimeout(hideTimer);
    if (shouldAutoHide()) {
      hud.dataset.autohide = "true";
      if (hudHotzone) {
        hudHotzone.hidden = false;
      }
      if (peekNow) {
        revealHud(delayMs);
      } else {
        setCollapsedVisual(true);
      }
    } else {
      delete hud.dataset.autohide;
      delete hud.dataset.peek;
      if (hudHotzone) {
        hudHotzone.hidden = true;
        delete hudHotzone.dataset.collapsed;
      }
    }
  }

  function notifyMenuClosed() {
    if (shouldAutoHide() && !pointerInsideHud && hud?.dataset.menuOpen !== "true") {
      scheduleHideHud(HUD_LEAVE_HIDE_MS);
    }
  }

  function show(mode) {
    if (mode) {
      document.body.dataset.fullscreen = mode;
      if (shortcutFullscreenLabel) {
        shortcutFullscreenLabel.textContent = "退出全屏";
      }
      // Collapse immediately to the slim left-edge pill on fullscreen entry so
      // no overlay card obscures or forces extra compositing over the video.
      applyAutoHide(false);
      screen.append(targetFileFeedback);
    } else {
      delete document.body.dataset.fullscreen;
      if (shortcutFullscreenLabel) {
        shortcutFullscreenLabel.textContent = "进入全屏";
      }
      applyAutoHide(!pinned, HUD_INITIAL_AUTOHIDE_MS);
      document.body.append(targetFileFeedback);
    }
  }

  function releaseKeyboardLock() {
    if (navigator.keyboard && typeof navigator.keyboard.unlock === "function") {
      try {
        navigator.keyboard.unlock();
      } catch {
        // Ignore browser keyboard unlock errors.
      }
    }
  }

  async function restoreWindow() {
    releaseKeyboardLock();
    if (document.fullscreenElement === screen) {
      try {
        await document.exitFullscreen();
      } catch {
        onError(`无法退出浏览器全屏，请按 ${platformShortcuts().fullscreen} 重试`);
        return false;
      }
    }
    if (nativeFullscreen) {
      try {
        if (await window.lanremoteFullscreen(false) !== true) {
          throw new Error();
        }
        nativeFullscreen = false;
      } catch {
        onError("无法还原窗口，请再次尝试退出全屏");
        return false;
      }
    }
    return true;
  }

  async function finishLeaving() {
    if (await restoreWindow()) {
      show("");
    } else {
      requested = true;
      show(document.fullscreenElement === screen ? "document" : "native");
    }
  }

  async function leave() {
    if (!requested && !nativeFullscreen && document.fullscreenElement !== screen) {
      return;
    }
    const startedAt = performance.now();
    requested = false;
    release();
    if (!transitioning) {
      transitioning = true;
      try {
        await finishLeaving();
        onLog?.(`leave ms=${Math.round(performance.now() - startedAt)}`);
      } finally {
        transitioning = false;
      }
    }
  }

  async function enter() {
    if (requested || transitioning || !canCapture()) {
      return;
    }
    const startedAt = performance.now();
    requested = true;
    transitioning = true;
    release();
    try {
      // Prefer native borderless monitor fullscreen in the desktop app without
      // invoking the HTML5 Fullscreen API, because Chromium/WebView2 hardcodes
      // Esc to exit HTML5 fullscreen — breaking Esc inside remote sessions.
      if (typeof window.lanremoteFullscreen === "function") {
        nativeFullscreen = await window.lanremoteFullscreen(true) === true;
        if (!nativeFullscreen) {
          throw new Error("系统未能进入全屏");
        }
      } else if (typeof screen.requestFullscreen === "function") {
        await screen.requestFullscreen();
        if (navigator.keyboard && typeof navigator.keyboard.lock === "function") {
          try {
            await navigator.keyboard.lock(["Escape"]);
          } catch {
            // Optional browser Keyboard Lock API; fallback gracefully if unavailable.
          }
        }
      }
      if (requested) {
        const mode = nativeFullscreen ? "native" : (document.fullscreenElement === screen ? "document" : "");
        if (!mode) {
          throw new Error("当前环境无法进入全屏");
        }
        show(mode);
        capture({ deferCursorHide: true });
        onLog?.(`enter mode=${mode} ms=${Math.round(performance.now() - startedAt)}`);
      }
    } catch (error) {
      requested = false;
      const msg = error instanceof Error && error.message ? error.message : "无法进入全屏";
      onLog?.(`enter failed: ${msg}`);
      onError(msg);
    } finally {
      if (!requested) {
        await finishLeaving();
      }
      transitioning = false;
    }
  }

  hudHotzone?.addEventListener("pointerenter", event => {
    if (event.pointerType !== "touch") peekHud();
  });
  hudHotzone?.addEventListener("click", (event) => {
    event.stopPropagation();
    revealHud(HUD_INITIAL_AUTOHIDE_MS);
    if (event.detail === 0) hud?.querySelector("#hud-home-btn")?.focus();
  });
  hud?.addEventListener("focusin", () => {
    clearTimeout(hideTimer);
    if (shouldAutoHide()) setCollapsedVisual(false);
  });
  hud?.addEventListener("focusout", () => {
    queueMicrotask(() => scheduleHideHud());
  });
  hud?.addEventListener("pointerenter", () => {
    pointerInsideHud = true;
    stickyUntil = 0;
    if (shouldAutoHide()) {
      clearTimeout(hideTimer);
      setCollapsedVisual(false);
    }
  });
  hud?.addEventListener("pointerleave", event => {
    pointerInsideHud = false;
    stickyUntil = 0;
    scheduleHideHud(event.pointerType === "touch" ? HUD_INITIAL_AUTOHIDE_MS : HUD_LEAVE_HIDE_MS);
  });
  // Keep #screen keyboard focus intact when clicking sidebar controls so
  // remote input does not flicker/blur mid-click.
  hud?.addEventListener("mousedown", (event) => {
    if (event.target?.closest?.("button") && !event.target.closest("#hud-open-shortcut-settings, #hud-home-btn, #hud-disconnect-btn")) {
      event.preventDefault();
    }
  });
  hudPinBtn?.addEventListener("click", (event) => {
    event.stopPropagation();
    if (requested) {
      return;
    }
    pinned = !pinned;
    saveHudPinned(pinned);
    renderPinButton();
    if (pinned) {
      applyAutoHide(false);
    } else {
      collapseHud();
      if (event.detail === 0) hudHotzone?.focus();
    }
  });
  screen.addEventListener("pointermove", (event) => {
    if (!shouldAutoHide()) {
      return;
    }
    const rect = screen.getBoundingClientRect();
    const edgeWidth = requested ? 10 : 12;
    const relX = event.clientX - rect.left;
    const relY = event.clientY - rect.top;
    const inVerticalBand = rect.height <= 0 || (relY >= rect.height * 0.16 && relY <= rect.height * 0.84);
    if (relX >= 0 && relX <= edgeWidth && inVerticalBand) {
      peekHud();
    } else if (
      hud?.dataset.peek === "true"
      && !pointerInsideHud
      && Date.now() >= stickyUntil
      && hud.dataset.menuOpen !== "true"
      && !event.target.closest?.("#remote-hud")
    ) {
      scheduleHideHud(HUD_LEAVE_HIDE_MS);
    }
  });
  shortcutFullscreen?.addEventListener("click", () => {
    void (requested ? leave() : enter());
  });

  document.addEventListener("fullscreenchange", () => {
    const fullscreen = document.fullscreenElement === screen;
    if (!fullscreen && documentFullscreen) {
      documentFullscreen = false;
      releaseKeyboardLock();
      void leave();
    } else {
      documentFullscreen = fullscreen;
    }
  });

  window.addEventListener("linzhuo:hud-reveal", () => {
    revealHud(HUD_INITIAL_AUTOHIDE_MS);
  });

  applyAutoHide(!pinned, HUD_INITIAL_AUTOHIDE_MS);

  return {
    get active() { return requested; },
    enter,
    leave,
    revealHud,
    collapseHud,
    notifyMenuClosed,
    available: () => typeof screen.requestFullscreen === "function"
      || typeof window.lanremoteFullscreen === "function",
  };
}
