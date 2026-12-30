// Multi-display hot-switching, pop-out window, and temporary resolution control.
// Resolutions changed during a session are automatically restored by the host
// when the session ends or if the host recovers after an unclean exit.

export const DISPLAY_PREF_KEY = "linzhuo.display-res.v1";

function normalizeMode(raw) {
  if (!raw || typeof raw !== "object") return null;
  const width = Math.trunc(Number(raw.width || raw.Width) || 0);
  const height = Math.trunc(Number(raw.height || raw.Height) || 0);
  const hz = Math.trunc(Number(raw.hz || raw.Hz) || 60);
  if (width < 800 || height < 600 || width % 2 !== 0 || height % 2 !== 0) return null;
  return { width, height, hz: hz >= 24 && hz <= 360 ? hz : 60 };
}

export function normalizeDisplaysMessage(message) {
  if (!message || typeof message !== "object") return null;
  const rawList = Array.isArray(message.displays) ? message.displays : [];
  const displays = [];
  for (const item of rawList) {
    if (!item || typeof item !== "object") continue;
    const id = typeof item.id === "string" ? item.id.trim() : "";
    if (!id) continue;
    const width = Math.trunc(Number(item.width) || 0);
    const height = Math.trunc(Number(item.height) || 0);
    const hz = Math.trunc(Number(item.hz) || 60);
    const modes = [];
    if (Array.isArray(item.modes)) {
      for (const m of item.modes) {
        const norm = normalizeMode(m);
        if (norm) modes.push(norm);
      }
    }
    displays.push({
      id,
      name: typeof item.name === "string" && item.name.trim() ? item.name.trim() : `显示器 ${displays.length + 1}`,
      primary: item.primary === true,
      left: Math.trunc(Number(item.left) || 0),
      top: Math.trunc(Number(item.top) || 0),
      width,
      height,
      hz: hz >= 24 ? hz : 60,
      scale: Number(item.scale) > 0 ? Number(item.scale) : 1,
      modes,
    });
  }
  const active = typeof message.active === "string" && displays.some(d => d.id === message.active)
    ? message.active
    : (displays[0]?.id || "0");
  return {
    active,
    canSwitchDisplay: message.canSwitchDisplay === true && displays.length > 1,
    canSwitchResolution: message.canSwitchResolution === true,
    resolutionModified: message.resolutionModified === true,
    original: normalizeMode(message.original),
    displays,
  };
}

export function pickBestMatchingMode(modes, viewerW, viewerH) {
  if (!Array.isArray(modes) || !modes.length || viewerW < 640 || viewerH < 480) return null;
  const wantRatio = viewerW / Math.max(viewerH, 1);
  const wantArea = viewerW * viewerH;
  let best = null;
  let bestScore = Infinity;
  for (const m of modes) {
    const norm = normalizeMode(m);
    if (!norm) continue;
    let score;
    if (norm.width === viewerW && norm.height === viewerH) {
      score = Math.abs(norm.hz - 60) * 0.001;
    } else {
      const ratioDiff = Math.abs(norm.width / norm.height - wantRatio);
      const areaDiff = Math.abs(norm.width * norm.height - wantArea) / wantArea;
      const over = norm.width > viewerW || norm.height > viewerH ? 0.25 : 0;
      score = ratioDiff * 4 + areaDiff + over;
    }
    if (score < bestScore) {
      bestScore = score;
      best = norm;
    }
  }
  return best;
}

function loadPrefs(storage = typeof localStorage !== "undefined" ? localStorage : null) {
  if (!storage) return {};
  try {
    const parsed = JSON.parse(storage.getItem(DISPLAY_PREF_KEY) || "{}");
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : {};
  } catch {
    return {};
  }
}

function savePrefs(prefs, storage = typeof localStorage !== "undefined" ? localStorage : null) {
  if (!storage) return;
  try {
    const keys = Object.keys(prefs);
    if (keys.length > 64) {
      for (const old of keys.slice(0, keys.length - 64)) delete prefs[old];
    }
    storage.setItem(DISPLAY_PREF_KEY, JSON.stringify(prefs));
  } catch {
    // Ignore storage quota errors.
  }
}

export function readPreferredResolution(fingerprint, displayId, storage) {
  if (!fingerprint || !displayId) return null;
  const entry = loadPrefs(storage)[`${fingerprint}:${displayId}`];
  if (!entry || typeof entry !== "object") return null;
  const mode = normalizeMode(entry);
  if (!mode) return null;
  return { ...mode, autoApply: entry.autoApply === true };
}

export function savePreferredResolution(fingerprint, displayId, mode, autoApply, storage) {
  if (!fingerprint || !displayId) return;
  const norm = normalizeMode(mode);
  if (!norm) return;
  const prefs = loadPrefs(storage);
  prefs[`${fingerprint}:${displayId}`] = { ...norm, autoApply: autoApply === true };
  savePrefs(prefs, storage);
}

export function clearPreferredResolution(fingerprint, displayId, storage) {
  if (!fingerprint || !displayId) return;
  const prefs = loadPrefs(storage);
  delete prefs[`${fingerprint}:${displayId}`];
  savePrefs(prefs, storage);
}

function formatModeLabel(mode) {
  return `${mode.width} × ${mode.height}${mode.hz ? ` · ${mode.hz}Hz` : ""}`;
}

export function makeDisplays({ current, send, ready, release, toast, getVideo }) {
  const section = document.getElementById("hud-display-section");
  const tabsEl = document.getElementById("hud-display-tabs");
  const refreshBtn = document.getElementById("hud-display-refresh");
  const popoutBtn = document.getElementById("hud-display-popout");
  const resSlot = document.getElementById("hud-resolution-slot");
  const resBtn = document.getElementById("hud-resolution-btn");
  const resLabel = document.getElementById("hud-resolution-label");
  const resPopover = document.getElementById("hud-resolution-popover");

  let popoutOpen = false;
  let pipWindow = null;

  function activeDisplayOf(state) {
    if (!state || !state.displays?.length) return null;
    return state.displays.find(d => d.id === state.active) || state.displays[0];
  }

  function closePopover() {
    if (!resPopover || !resBtn) return;
    resPopover.hidden = true;
    resBtn.setAttribute("aria-expanded", "false");
  }

  function requestResolution(session, displayId, mode, rememberAuto) {
    if (!session || !ready(session)) return;
    if (!send(session.control, {
      type: "resolution-set",
      display: displayId,
      width: mode.width,
      height: mode.height,
      hz: mode.hz || 60,
    })) {
      toast("发送分辨率切换指令失败", true);
      return;
    }
    if (session.fingerprint) {
      savePreferredResolution(session.fingerprint, displayId, mode, rememberAuto);
    }
    closePopover();
  }

  function requestResetResolution(session, displayId) {
    if (!session || !ready(session)) return;
    if (!send(session.control, { type: "resolution-reset", display: displayId })) {
      toast("发送恢复原分辨率指令失败", true);
      return;
    }
    if (session.fingerprint) {
      clearPreferredResolution(session.fingerprint, displayId);
    }
    closePopover();
  }

  function renderPopover(session, state, activeDisp) {
    if (!resPopover || !activeDisp) return;
    resPopover.replaceChildren();

    const pref = session.fingerprint ? readPreferredResolution(session.fingerprint, activeDisp.id) : null;
    const autoApplyChecked = Boolean(pref?.autoApply);

    const viewerW = Math.round((window.screen?.width || window.innerWidth || 0) * (window.devicePixelRatio || 1));
    const viewerH = Math.round((window.screen?.height || window.innerHeight || 0) * (window.devicePixelRatio || 1));
    const bestMatch = pickBestMatchingMode(activeDisp.modes, viewerW, viewerH);

    if (bestMatch && (bestMatch.width !== activeDisp.width || bestMatch.height !== activeDisp.height)) {
      const matchBtn = document.createElement("button");
      matchBtn.type = "button";
      matchBtn.className = "hud-quality-opt hud-res-match";
      matchBtn.setAttribute("role", "menuitem");
      matchBtn.innerHTML = `<span class="hud-quality-opt-main">匹配主控屏幕</span><span class="hud-quality-opt-sub">${formatModeLabel(bestMatch)}</span>`;
      matchBtn.onclick = () => requestResolution(session, activeDisp.id, bestMatch, autoApplyChecked);
      resPopover.append(matchBtn);
    }

    if (state.resolutionModified) {
      const resetBtn = document.createElement("button");
      resetBtn.type = "button";
      resetBtn.className = "hud-quality-opt hud-res-reset";
      resetBtn.setAttribute("role", "menuitem");
      const origText = state.original ? formatModeLabel(state.original) : "恢复连接前设置";
      resetBtn.innerHTML = `<span class="hud-quality-opt-main">恢复原分辨率</span><span class="hud-quality-opt-sub">${origText}</span>`;
      resetBtn.onclick = () => requestResetResolution(session, activeDisp.id);
      resPopover.append(resetBtn);
    }

    for (const mode of activeDisp.modes) {
      const isCurrent = mode.width === activeDisp.width && mode.height === activeDisp.height;
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "hud-quality-opt";
      btn.setAttribute("role", "menuitemradio");
      btn.setAttribute("aria-checked", String(isCurrent));
      const main = document.createElement("span");
      main.className = "hud-quality-opt-main";
      main.textContent = `${mode.width} × ${mode.height}`;
      const sub = document.createElement("span");
      sub.className = "hud-quality-opt-sub";
      sub.textContent = `${mode.hz}Hz${isCurrent ? " · 当前" : ""}`;
      btn.append(main, sub);
      btn.onclick = () => {
        if (isCurrent) {
          closePopover();
          return;
        }
        requestResolution(session, activeDisp.id, mode, autoApplyChecked);
      };
      resPopover.append(btn);
    }

    const foot = document.createElement("div");
    foot.className = "hud-res-footer";
    const note = document.createElement("span");
    note.className = "hud-res-note";
    note.textContent = "断开后自动恢复原分辨率";
    foot.append(note);
    if (session.fingerprint) {
      const lbl = document.createElement("label");
      lbl.className = "hud-res-auto";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = autoApplyChecked;
      cb.onchange = () => {
        const curMode = { width: activeDisp.width, height: activeDisp.height, hz: activeDisp.hz };
        if (cb.checked) {
          savePreferredResolution(session.fingerprint, activeDisp.id, curMode, true);
        } else {
          clearPreferredResolution(session.fingerprint, activeDisp.id);
        }
      };
      const txt = document.createElement("span");
      txt.textContent = "重连自动适配";
      lbl.append(cb, txt);
      foot.append(lbl);
    }
    resPopover.append(foot);
  }

  function render() {
    const session = current();
    const state = session?.displays;
    const activeDisp = activeDisplayOf(state);

    if (section && tabsEl) {
      const showDisplays = Boolean(state && state.displays.length > 1);
      section.hidden = !showDisplays;
      if (showDisplays) {
        tabsEl.replaceChildren();
        for (const d of state.displays) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "hud-display-btn";
          const isActive = d.id === state.active;
          btn.setAttribute("aria-pressed", String(isActive));
          btn.dataset.displayId = d.id;
          const title = document.createElement("span");
          title.className = "hud-display-name";
          title.textContent = d.name;
          const meta = document.createElement("span");
          meta.className = "hud-display-meta";
          meta.textContent = d.width > 0 && d.height > 0 ? `${d.width}×${d.height}` : "";
          btn.append(title, meta);
          btn.onclick = () => {
            if (isActive || !ready(session)) return;
            release();
            if (!send(session.control, { type: "display-set", display: d.id })) {
              toast("切换显示器指令发送失败", true);
            }
          };
          tabsEl.append(btn);
        }
      }
    }

    if (popoutBtn) {
      const video = getVideo ? getVideo(session) : null;
      const canPopout = Boolean(video && (typeof window.documentPictureInPicture?.requestWindow === "function" ||
        (document.pictureInPictureEnabled && typeof video.requestPictureInPicture === "function")));
      popoutBtn.hidden = !canPopout;
      popoutBtn.textContent = popoutOpen ? "收回窗口" : "独立窗口";
    }

    if (resSlot && resBtn && resLabel) {
      const showRes = Boolean(state && state.canSwitchResolution && activeDisp && activeDisp.modes.length > 1);
      resSlot.hidden = !showRes;
      if (showRes) {
        resLabel.textContent = `${activeDisp.width}×${activeDisp.height}`;
        resLabel.classList.toggle("is-accent", state.resolutionModified);
        if (!resPopover.hidden) {
          renderPopover(session, state, activeDisp);
        }
      } else {
        closePopover();
      }
    }
  }

  async function togglePopout() {
    const session = current();
    const video = getVideo ? getVideo(session) : null;
    if (!session || !video) return;

    if (pipWindow && !pipWindow.closed) {
      pipWindow.close();
      return;
    }
    if (document.pictureInPictureElement) {
      try {
        await document.exitPictureInPicture();
      } catch {
        // Ignore PiP exit errors.
      }
      popoutOpen = false;
      render();
      return;
    }

    if (typeof window.documentPictureInPicture?.requestWindow === "function") {
      try {
        const win = await window.documentPictureInPicture.requestWindow({
          width: Math.min(1280, Math.max(640, video.videoWidth || 960)),
          height: Math.min(720, Math.max(400, video.videoHeight || 540)),
        });
        pipWindow = win;
        popoutOpen = true;
        win.document.title = `${session.name} · 独立屏幕窗口`;
        win.document.body.style.cssText = "margin:0;background:#000;display:flex;align-items:center;justify-content:center;width:100vw;height:100vh;overflow:hidden;";
        const mirror = win.document.createElement("video");
        mirror.autoplay = true;
        mirror.playsInline = true;
        mirror.muted = true;
        mirror.srcObject = video.srcObject;
        mirror.style.cssText = "width:100%;height:100%;object-fit:contain;";
        win.document.body.append(mirror);
        win.addEventListener("pagehide", () => {
          pipWindow = null;
          popoutOpen = false;
          render();
        });
        render();
        return;
      } catch {
        // Fall back to standard video Picture-in-Picture below.
      }
    }

    if (document.pictureInPictureEnabled && typeof video.requestPictureInPicture === "function") {
      try {
        await video.requestPictureInPicture();
        popoutOpen = true;
        video.addEventListener("leavepictureinpicture", () => {
          popoutOpen = false;
          render();
        }, { once: true });
        render();
      } catch {
        toast("当前窗口环境不支持独立弹出屏幕", true);
      }
    }
  }

  if (refreshBtn) {
    refreshBtn.onclick = () => {
      const session = current();
      if (!session || !ready(session)) return;
      send(session.control, { type: "display-list" });
    };
  }
  if (popoutBtn) {
    popoutBtn.onclick = () => void togglePopout();
  }
  if (resBtn) {
    resBtn.onclick = () => {
      const session = current();
      const state = session?.displays;
      const activeDisp = activeDisplayOf(state);
      if (!state || !activeDisp) return;
      const opening = resPopover.hidden;
      if (opening) {
        release();
        renderPopover(session, state, activeDisp);
        resPopover.hidden = false;
        resBtn.setAttribute("aria-expanded", "true");
      } else {
        closePopover();
      }
    };
  }
  document.addEventListener("pointerdown", (event) => {
    if (!resPopover || resPopover.hidden) return;
    if (resSlot && !resSlot.contains(event.target)) {
      closePopover();
    }
  });

  return {
    capabilities(session, message) {
      if (!session || !message) return;
      if (message.multiDisplay === true || message.resolutionSwitch === true) {
        send(session.control, { type: "display-list" });
      }
    },
    receive(session, message) {
      if (message.type === "displays") {
        const normalized = normalizeDisplaysMessage(message);
        if (!normalized) return;
        const firstPayload = !session.displays;
        session.displays = normalized;
        if (firstPayload && normalized.canSwitchResolution && !normalized.resolutionModified && session.fingerprint) {
          const activeDisp = activeDisplayOf(normalized);
          const pref = activeDisp ? readPreferredResolution(session.fingerprint, activeDisp.id) : null;
          if (pref?.autoApply &&
              (pref.width !== activeDisp.width || pref.height !== activeDisp.height) &&
              activeDisp.modes.some(m => m.width === pref.width && m.height === pref.height)) {
            send(session.control, {
              type: "resolution-set",
              display: activeDisp.id,
              width: pref.width,
              height: pref.height,
              hz: pref.hz,
            });
          }
        }
        if (session === current()) render();
        return;
      }
      if (message.type === "display-result" && typeof message.message === "string" && message.message) {
        if (session === current()) {
          toast(message.message, message.ok !== true);
        }
      }
    },
    render,
    dispose(session) {
      if (session === current()) {
        closePopover();
        if (pipWindow && !pipWindow.closed) {
          pipWindow.close();
          pipWindow = null;
          popoutOpen = false;
        }
      }
    },
  };
}
