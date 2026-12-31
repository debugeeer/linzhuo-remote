// Shared by the desktop viewer, browser and embedded mobile viewers.
import { initializeI18n } from "./i18n.js";
import { mountBrowserShare } from "./browser-share.js";
import { mountHubSettings } from "./hub-settings.js";
import { mountKvmSettings } from "./kvm-settings.js";
import { mountTerminalPanel } from "./terminal-panel.js";
import { mountHostToolsPolicy, mountTunnelSettings } from "./tunnel-settings.js";
import { mountVideoCodecSettings } from "./video-codec.js";

export function initializeInteractions(options = {}) {
  const maskLinks = [];
  for (const id of ["invite", "host-invite"]) {
    const input = document.getElementById(id);
    if (!input) continue;
    const button = document.createElement("button");
    const label = id === "invite" ? "对方配对链接" : "本机配对链接";
    button.type = "button";
    button.className = "btn-subtle code-visibility";
    button.setAttribute("aria-controls", id);
    input.parentElement.classList.add("has-visibility");
    input.after(button);
    function syncLabel() {
      const action = input.type === "password" ? "显示" : "隐藏";
      if (button.textContent === action) return;
      button.textContent = action;
      button.setAttribute("aria-label", action + label);
    }
    // Native paste and saved-device flows can re-mask the input directly.
    new MutationObserver(syncLabel).observe(input, {attributes:true, attributeFilter:["type"]});
    let timer;
    function reveal(show) {
      clearTimeout(timer);
      const type = show ? "text" : "password";
      if (input.type !== type) input.type = type;
      syncLabel();
      if (show) timer = setTimeout(() => reveal(false), 30000);
    }
    button.onclick = () => reveal(input.type === "password");
    maskLinks.push(() => reveal(false));
    reveal(false);
  }
  function maskAll() {
    for (const mask of maskLinks) mask();
  }
  document.addEventListener("visibilitychange", () => { if (document.hidden) maskAll(); });
  window.addEventListener("pagehide", maskAll);
  window.addEventListener("blur", maskAll);
  document.querySelector("#connection-form")?.addEventListener("submit", maskAll);
  document.addEventListener("toggle", event => {
    if (!event.target.open && event.target.contains?.(document.querySelector("#invite"))) maskAll();
  }, true);

  // Do not let an accidental file drop navigate away from an active session.
  // Preserve file inputs and drop zones with their own drop handlers.
  function protectSession(event) {
    if (event.defaultPrevented || !event.dataTransfer?.types.includes("Files")) return;
    if (event.target.closest?.('input[type="file"]')) return;
    event.preventDefault();
    if (event.type === "dragover") event.dataTransfer.dropEffect = "none";
  }
  window.addEventListener("dragover", protectSession);
  window.addEventListener("drop", protectSession);

  // Dialogs keep their own close/escape handlers, including shortcut recording.
  // Limit Tab to the active dialog and restore focus even after a list redraw.
  const modals = Array.from(document.querySelectorAll(".modal-backdrop"));
  for (const modal of modals) modal.dataset.viewerUi = "";
  const activeDialog = () => modals.slice().reverse().find(el => !el.hidden);
  const visible = el => el && !el.disabled && el.getClientRects().length > 0;
  const focusable = 'button, input, select, textarea, a[href], summary, [tabindex]';
  let opener;
  function remember(event) {
    if (activeDialog()) return;
    const control = event.target.closest?.(focusable);
    if (!control) return;
    const row = control.closest("li");
    opener = {control, id:control.dataset.renameDevice || row?.dataset.peerKey, mac:row?.dataset.mac};
  }
  document.addEventListener("click", remember, true);
  document.addEventListener("focusin", remember, true);
  const dialogChanges = new MutationObserver(changes => {
    if (changes.some(({target}) => target.id === "manual-backdrop" && target.hidden)) maskAll();
    const dialog = activeDialog();
    if (dialog) {
      if (!dialog.contains(document.activeElement)) {
        Array.from(dialog.querySelectorAll(focusable)).find(visible)?.focus();
      }
      return;
    }
    if (!opener || document.body.dataset.remote === "true") return;
    if (document.activeElement !== document.body && visible(document.activeElement)) return;
    let {control, id, mac} = opener;
    opener = null;
    if (!visible(control) && (id || mac)) {
      control = Array.from(document.querySelectorAll(".device-rename, .offline-rename, .device-more")).find(btn => {
        const row = btn.closest("li")?.dataset;
        return visible(btn) && (id ? (btn.dataset.renameDevice || row?.peerKey) === id : row?.mac === mac);
      }) || document.querySelector(".library-search input");
    }
    if (visible(control)) control.focus({preventScroll:true});
  });
  for (const modal of modals) dialogChanges.observe(modal, {attributes:true, attributeFilter:["hidden"]});
  document.addEventListener("keydown", event => {
    if (event.defaultPrevented || event.key !== "Tab" || event.altKey || event.ctrlKey || event.metaKey) return;
    const dialog = activeDialog();
    if (!dialog) return;
    const items = Array.from(dialog.querySelectorAll(focusable)).filter(el => el.tabIndex >= 0 && visible(el));
    const first = items[0], last = items[items.length - 1];
    if (!first) return;
    if (!dialog.contains(document.activeElement) || document.activeElement === (event.shiftKey ? first : last)) {
      event.preventDefault();
      (event.shiftKey ? last : first).focus();
    }
  });

  const hubSettings = mountHubSettings();
  const kvmSettings = mountKvmSettings();
  const hostToolsPolicy = mountHostToolsPolicy();
  const tunnelSettings = mountTunnelSettings();
  mountTerminalPanel();
  mountBrowserShare();
  const settingsBackdrop = document.querySelector("#settings-backdrop");
  const nav = document.querySelector("#settings-nav");
  if (nav) {
    const buttons = Array.from(nav.querySelectorAll("[data-settings-tab]"));
    const content = document.querySelector("#settings-modal .settings-content");
    let aiHubWasVisible = false;
    let kvmWasVisible = false;
    let hostWasVisible = false;
    let tunnelsWasVisible = false;
    function syncSelection() {
      const active = buttons.find(btn => btn.getAttribute("aria-selected") === "true");
      const aiHubVisible = Boolean(settingsBackdrop && !settingsBackdrop.hidden && active?.dataset.settingsTab === "ai-hub");
      if (aiHubVisible && !aiHubWasVisible) {
        hubSettings?.load();
      }
      aiHubWasVisible = aiHubVisible;
      const kvmVisible = Boolean(settingsBackdrop && !settingsBackdrop.hidden && active?.dataset.settingsTab === "kvm");
      if (kvmVisible !== kvmWasVisible) {
        kvmSettings?.setVisible(kvmVisible);
        kvmWasVisible = kvmVisible;
      }
      const hostVisible = Boolean(settingsBackdrop && !settingsBackdrop.hidden && active?.dataset.settingsTab === "host");
      if (hostVisible && !hostWasVisible) {
        hostToolsPolicy?.load();
      }
      hostWasVisible = hostVisible;
      const tunnelsVisible = Boolean(settingsBackdrop && !settingsBackdrop.hidden && active?.dataset.settingsTab === "tunnels");
      if (tunnelsVisible !== tunnelsWasVisible) {
        tunnelSettings?.setVisible(tunnelsVisible);
        tunnelsWasVisible = tunnelsVisible;
      }
      if (!active) return;
      for (const btn of buttons) btn.tabIndex = btn === active ? 0 : -1;
      if (!visible(active)) return;
      active.scrollIntoView({inline:"nearest", block:"nearest"});
      if (content) content.scrollTop = 0;
    }
    const observer = new MutationObserver(syncSelection);
    if (settingsBackdrop) {
      observer.observe(settingsBackdrop, {attributes:true, attributeFilter:["hidden"]});
    }
    for (const btn of buttons) {
      const key = btn.dataset.settingsTab;
      const pane = document.querySelector('[data-settings-pane="' + key + '"]');
      if (pane) {
        btn.id ||= "settings-tab-" + key;
        pane.id ||= "settings-panel-" + key;
        btn.setAttribute("aria-controls", pane.id);
        pane.setAttribute("aria-labelledby", btn.id);
        pane.setAttribute("role", "tabpanel");
      }
      observer.observe(btn, {attributes:true, attributeFilter:["aria-selected"]});
    }
    nav.addEventListener("keydown", event => {
      const items = buttons.filter(visible);
      const current = items.indexOf(event.target);
      if (current < 0 || event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return;
      let next;
      switch (event.key) {
        case "ArrowRight": case "ArrowDown": next = (current + 1) % items.length; break;
        case "ArrowLeft": case "ArrowUp": next = (current + items.length - 1) % items.length; break;
        case "Home": next = 0; break;
        case "End": next = items.length - 1; break;
        default: return;
      }
      event.preventDefault();
      items[next].focus();
      items[next].click();
    });
    syncSelection();
  }

  // Theme switcher (system / light / dark)
  const themeKey = "linzhuo.theme.v1";
  const themeButtons = Array.from(document.querySelectorAll("[data-theme-value]"));
  if (themeButtons.length) {
    const readTheme = () => {
      try {
        const value = localStorage.getItem(themeKey);
        return value === "light" || value === "dark" ? value : "system";
      } catch {
        return "system";
      }
    };
    const applyTheme = (value, persist = false) => {
      const next = value === "light" || value === "dark" ? value : "system";
      if (next === "system") delete document.documentElement.dataset.theme;
      else document.documentElement.dataset.theme = next;
      for (const btn of themeButtons) {
        btn.setAttribute("aria-checked", String(btn.dataset.themeValue === next));
      }
      if (persist) {
        try {
          if (next === "system") localStorage.removeItem(themeKey);
          else localStorage.setItem(themeKey, next);
        } catch {
          // Ignore storage write errors.
        }
      }
    };
    applyTheme(readTheme(), false);
    for (const btn of themeButtons) {
      btn.addEventListener("click", () => applyTheme(btn.dataset.themeValue, true));
    }
  }

  // Video codec preference toggles (smart H.265 + sharp text 4:4:4 + live reconnect bar)
  const videoCodec = mountVideoCodecSettings(document, globalThis.localStorage, undefined, {
    getActiveSession: options.getActiveSession,
    onReconnect: options.onReconnectVideoCodec,
    onPreferenceChange: options.onVideoCodecPreferenceChange,
  });

  // Language switcher (system / zh-CN / en)
  initializeI18n();
  return { videoCodec };
}

// Small viewers do not have the full library. Filter mounted cards without
// changing discovery, reconnect or the set of peers available to the app.
export function installDeviceSearch(list) {
  const tools = document.createElement("div");
  tools.className = "compact-device-search";
  tools.innerHTML = '<input type="search" placeholder="搜索名称、备注或 IP" aria-label="搜索附近设备" maxlength="100" autocomplete="off" spellcheck="false"><span role="status"></span><button class="link-btn" type="button">清除</button>';
  const [input, total, clear] = tools.children;
  list.before(tools);
  function filter() {
    const query = input.value.trim().toLowerCase();
    tools.hidden = !input.value && list.childElementCount < 6;
    clear.hidden = !input.value;
    let matches = 0;
    for (const row of list.children) {
      const label = row.querySelector(".device-card")?.title || "";
      row.hidden = !!query && !(label + " " + row.querySelector(".device-address")?.textContent).toLowerCase().includes(query);
      if (!row.hidden) matches++;
    }
    total.textContent = !query ? "" : matches ? matches + " 台" : "没有匹配";
  }
  input.addEventListener("input", filter);
  clear.onclick = () => { input.value = ""; filter(); if (!tools.hidden) input.focus(); };
  new MutationObserver(filter).observe(list, {childList:true});
  filter();
}
