const screen = document.querySelector("#screen");
const hud = document.querySelector("#remote-hud");
const hudHotzone = document.querySelector("#hud-hotzone");
const shortcutFullscreen = document.querySelector("#shortcut-fullscreen");
const shortcutFullscreenLabel = document.querySelector("#shortcut-fullscreen-label");
const targetFileFeedback = document.querySelector("#target-file-feedback");

export function makeFullscreen({ canCapture, capture, release, onError }) {
  let requested = false;
  let transitioning = false;
  let documentFullscreen = false;
  let nativeFullscreen = false;
  let autoHide = false;
  let hideTimer = 0;

  function setAutoHide(enabled) {
    autoHide = enabled;
    clearTimeout(hideTimer);
    if (enabled) {
      hud.dataset.autohide = "true";
      delete hud.dataset.peek;
      if (hudHotzone) {
        hudHotzone.hidden = false;
      }
    } else {
      delete hud.dataset.autohide;
      delete hud.dataset.peek;
      if (hudHotzone) {
        hudHotzone.hidden = true;
      }
    }
  }

  function peekHud() {
    if (!autoHide) {
      return;
    }
    clearTimeout(hideTimer);
    hud.dataset.peek = "true";
  }

  function scheduleHideHud() {
    if (!autoHide || hud.dataset.menuOpen === "true" || hud.contains(document.activeElement)) {
      return;
    }
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => {
      if (autoHide && hud.dataset.menuOpen !== "true" && !hud.contains(document.activeElement)) {
        delete hud.dataset.peek;
      }
    }, 350);
  }

  function show(mode) {
    if (mode) {
      document.body.dataset.fullscreen = mode;
      if (shortcutFullscreenLabel) {
        shortcutFullscreenLabel.textContent = "退出全屏";
      }
      setAutoHide(true);
      screen.append(targetFileFeedback);
    } else {
      delete document.body.dataset.fullscreen;
      if (shortcutFullscreenLabel) {
        shortcutFullscreenLabel.textContent = "全屏";
      }
      setAutoHide(false);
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
        onError("无法退出浏览器全屏，请按 F11 重试");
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
    requested = false;
    release();
    if (!transitioning) {
      transitioning = true;
      try {
        await finishLeaving();
      } finally {
        transitioning = false;
      }
    }
  }

  async function enter() {
    if (requested || transitioning || !canCapture()) {
      return;
    }
    requested = true;
    transitioning = true;
    release();
    try {
      // Prefer native borderless monitor fullscreen in the desktop app without
      // invoking the HTML5 Fullscreen API, because Chromium/WebView2 hardcodes
      // Esc to exit HTML5 fullscreen — breaking Esc inside remote sessions.
      // Only F11 (or the HUD button / F8) exits native fullscreen.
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
        capture();
      }
    } catch (error) {
      requested = false;
      onError(error instanceof Error && error.message ? error.message : "无法进入全屏");
    } finally {
      if (!requested) {
        await finishLeaving();
      }
      transitioning = false;
    }
  }

  hudHotzone?.addEventListener("pointerenter", peekHud);
  hud?.addEventListener("focusin", peekHud);
  hud?.addEventListener("focusout", () => queueMicrotask(scheduleHideHud));
  hud?.addEventListener("mousedown", event => {
    if (event.button === 0 && hud.classList.contains("desktop-session") && document.activeElement === screen &&
        event.target.closest("#audio-toggle, #shortcut-mic, #shortcut-fullscreen")) {
      event.preventDefault();
    }
  });
  hud?.addEventListener("pointerenter", peekHud);
  hud?.addEventListener("pointerleave", scheduleHideHud);
  screen.addEventListener("pointermove", (event) => {
    if (!autoHide) {
      return;
    }
    const rect = screen.getBoundingClientRect();
    if (event.clientY - rect.top <= 4) {
      peekHud();
    } else if (hud.dataset.peek === "true" && hud.dataset.menuOpen !== "true" && !event.target.closest("#remote-hud")) {
      scheduleHideHud();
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
  return {
    get active() { return requested; },
    enter,
    leave,
    available: () => typeof screen.requestFullscreen === "function"
      || typeof window.lanremoteFullscreen === "function",
  };
}
