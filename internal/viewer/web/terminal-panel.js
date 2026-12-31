import { randomUUID, timeoutSignal } from "./compat.js";
import {
  DEFAULT_STYLE,
  VT100Terminal,
  applySgrParams,
  cloneStyle,
  escapeHtml,
  styleToCss,
} from "./vt100.js";

export { escapeHtml, styleToCss };

export const SNIPPET_STORAGE_KEY = "linzhuo.terminal.snippets.v1";

/**
 * Backward-compatible linear ANSI segment parser (preserved for existing callers & tests).
 */
export function parseAnsiSegments(input, initialState = DEFAULT_STYLE) {
  const text = String(input ?? "");
  let style = cloneStyle(initialState);
  const segments = [];

  let i = 0;
  let plainStart = 0;

  const flushPlain = (end) => {
    if (end <= plainStart) return;
    const chunk = text.slice(plainStart, end);
    if (!chunk) return;
    segments.push({
      type: "text",
      text: chunk,
      html: escapeHtml(chunk),
      style: cloneStyle(style),
    });
  };

  while (i < text.length) {
    const ch = text.charCodeAt(i);
    if (ch === 0x1b) {
      flushPlain(i);
      const next = text[i + 1];
      if (next === "[") {
        let j = i + 2;
        while (j < text.length) {
          const code = text.charCodeAt(j);
          if (code >= 0x40 && code <= 0x7e) break;
          j++;
        }
        if (j < text.length) {
          const params = text.slice(i + 2, j);
          const finalByte = text[j];
          if (finalByte === "m") {
            style = applySgrParams(style, params);
          } else if (finalByte === "J" && (params === "2" || params === "3")) {
            segments.push({ type: "clear" });
          }
          i = j + 1;
          plainStart = i;
          continue;
        }
      } else if (next === "]") {
        let j = i + 2;
        while (j < text.length) {
          if (text.charCodeAt(j) === 0x07) {
            j += 1;
            break;
          }
          if (text.charCodeAt(j) === 0x1b && text[j + 1] === "\\") {
            j += 2;
            break;
          }
          j++;
        }
        i = j;
        plainStart = i;
        continue;
      } else if (next === "(" || next === ")" || next === "*" || next === "+") {
        i = Math.min(text.length, i + 3);
        plainStart = i;
        continue;
      } else {
        i = Math.min(text.length, i + 2);
        plainStart = i;
        continue;
      }
    } else if (ch === 0x0c) {
      flushPlain(i);
      segments.push({ type: "clear" });
      i += 1;
      plainStart = i;
      continue;
    } else if (ch === 0x07) {
      flushPlain(i);
      i += 1;
      plainStart = i;
      continue;
    }
    i += 1;
  }

  flushPlain(text.length);
  return { segments, state: style };
}

export function renderAnsiToHtml(input, initialState = DEFAULT_STYLE) {
  const { segments, state } = parseAnsiSegments(input, initialState);
  let html = "";
  for (const seg of segments) {
    if (seg.type === "clear") {
      html = "";
      continue;
    }
    const css = styleToCss(seg.style);
    if (css) {
      html += `<span style="${css}">${seg.html}</span>`;
    } else {
      html += seg.html;
    }
  }
  return { html, state };
}

export function computeTerminalSize(widthPx, heightPx, charWidth = 8.4, lineHeight = 19) {
  const w = Number(widthPx);
  const h = Number(heightPx);
  const cw = Number(charWidth) > 0 ? Number(charWidth) : 8.4;
  const lh = Number(lineHeight) > 0 ? Number(lineHeight) : 19;
  const rawCols = Number.isFinite(w) && w > 0 ? Math.floor(w / cw) : 100;
  const rawRows = Number.isFinite(h) && h > 0 ? Math.floor(h / lh) : 30;
  return {
    cols: Math.max(20, Math.min(300, rawCols)),
    rows: Math.max(5, Math.min(120, rawRows)),
  };
}

function xtermModifierParam(shift, alt, ctrl) {
  return 1 + (shift ? 1 : 0) + (alt ? 2 : 0) + (ctrl ? 4 : 0);
}

const FUNCTION_TILDE_CODES = Object.freeze({
  Insert: 2,
  Delete: 3,
  PageUp: 5,
  PageDown: 6,
  F5: 15,
  F6: 17,
  F7: 18,
  F8: 19,
  F9: 20,
  F10: 21,
  F11: 23,
  F12: 24,
});

const FUNCTION_SS3_CODES = Object.freeze({
  F1: "P",
  F2: "Q",
  F3: "R",
  F4: "S",
});

const CURSOR_KEY_CODES = Object.freeze({
  ArrowUp: "A",
  ArrowDown: "B",
  ArrowRight: "C",
  ArrowLeft: "D",
  Home: "H",
  End: "F",
});

/**
 * Encodes a DOM KeyboardEvent into terminal input bytes with full TUI fidelity:
 * Ctrl+A..Z, Alt+key, Application Cursor Keys (?1h/l), Shift+Tab, F1-F12,
 * Home/End/PgUp/PgDn/Insert/Delete, and smart selection-aware Ctrl+C copy.
 */
export function encodeTerminalKeyEvent(event, hasSelection = false, options = {}) {
  if (!event || event.isComposing || event.key === "Process") {
    return { action: "ignore", data: null };
  }
  const key = String(event.key || "");
  const ctrl = Boolean(event.ctrlKey);
  const shift = Boolean(event.shiftKey);
  const alt = Boolean(event.altKey);
  const meta = Boolean(event.metaKey);
  const appCursor = Boolean(options?.applicationCursorKeys);

  if (
    key === "Shift" ||
    key === "Control" ||
    key === "Alt" ||
    key === "Meta" ||
    key === "CapsLock" ||
    key === "NumLock" ||
    key === "ScrollLock"
  ) {
    return { action: "ignore", data: null };
  }

  // Copy & Paste shortcuts (Ctrl+Shift+C/V on Win/Linux, Cmd+C/V on macOS, or Ctrl+C with active selection).
  if ((ctrl && shift && key.toLowerCase() === "c") || (meta && !ctrl && key.toLowerCase() === "c")) {
    return { action: "copy", data: null };
  }
  if ((ctrl && shift && key.toLowerCase() === "v") || (meta && !ctrl && key.toLowerCase() === "v")) {
    return { action: "paste", data: null };
  }
  if (ctrl && !shift && !alt && !meta && key.toLowerCase() === "c" && hasSelection) {
    return { action: "copy", data: null };
  }
  if (meta) {
    return { action: "ignore", data: null };
  }

  const mod = xtermModifierParam(shift, alt, ctrl);

  // Cursor & Home/End keys (respecting DECCKM application cursor mode).
  if (Object.prototype.hasOwnProperty.call(CURSOR_KEY_CODES, key)) {
    const code = CURSOR_KEY_CODES[key];
    if (mod > 1) {
      return { action: "send", data: `\x1b[1;${mod}${code}` };
    }
    return { action: "send", data: appCursor ? `\x1bO${code}` : `\x1b[${code}` };
  }

  // F1-F4 (SS3 when unmodified, CSI 1;mod when modified).
  if (Object.prototype.hasOwnProperty.call(FUNCTION_SS3_CODES, key)) {
    const code = FUNCTION_SS3_CODES[key];
    if (mod > 1) {
      return { action: "send", data: `\x1b[1;${mod}${code}` };
    }
    return { action: "send", data: `\x1bO${code}` };
  }

  // Insert / Delete / PageUp / PageDown / F5-F12.
  if (Object.prototype.hasOwnProperty.call(FUNCTION_TILDE_CODES, key)) {
    const num = FUNCTION_TILDE_CODES[key];
    if (mod > 1) {
      return { action: "send", data: `\x1b[${num};${mod}~` };
    }
    return { action: "send", data: `\x1b[${num}~` };
  }

  switch (key) {
    case "Enter":
      return { action: "send", data: alt && !ctrl ? "\x1b\r" : "\r" };
    case "Backspace":
      if (alt && !ctrl) return { action: "send", data: "\x1b\x7f" };
      if (ctrl && !alt) return { action: "send", data: "\x08" };
      return { action: "send", data: "\x7f" };
    case "Tab":
      if (shift && !ctrl && !alt) return { action: "send", data: "\x1b[Z" };
      return { action: "send", data: "\t" };
    case "Escape":
      return { action: "send", data: "\x1b" };
    default:
      break;
  }

  // Ctrl+A..Z and Ctrl punctuation (optionally with Alt prefix).
  if (ctrl && key.length === 1) {
    const upper = key.toUpperCase();
    const code = upper.charCodeAt(0);
    let ctrlByte = "";
    if (code >= 65 && code <= 90) {
      ctrlByte = String.fromCharCode(code - 64);
    } else if (key === "[") {
      ctrlByte = "\x1b";
    } else if (key === "\\") {
      ctrlByte = "\x1c";
    } else if (key === "]") {
      ctrlByte = "\x1d";
    } else if (key === "^" || (shift && key === "6")) {
      ctrlByte = "\x1e";
    } else if (key === "_" || key === "/" || (shift && key === "-")) {
      ctrlByte = "\x1f";
    } else if (key === " " || key === "@") {
      ctrlByte = "\x00";
    }
    if (ctrlByte) {
      return { action: "send", data: alt ? `\x1b${ctrlByte}` : ctrlByte };
    }
  }

  // Alt+key (meta prefix ESC + char for bash/zsh/emacs/vim/codex/claude).
  if (!ctrl && alt && key.length === 1) {
    return { action: "send", data: `\x1b${key}` };
  }

  // Ordinary printable character.
  if (!ctrl && !alt && key.length === 1) {
    return { action: "send", data: key };
  }

  return { action: "ignore", data: null };
}

/**
 * Normalizes clipboard text for terminal paste, wrapping in bracketed paste
 * delimiters (ESC[200~ ... ESC[201~) when the remote app enabled ?2004h.
 */
export function encodeBracketedPaste(text, bracketedPaste = false) {
  const raw = String(text ?? "");
  if (!raw) return "";
  const normalized = raw.replace(/\r\n/g, "\r").replace(/\n/g, "\r");
  if (!bracketedPaste) return normalized;
  const safe = normalized.replace(/\x1b\[201~/g, "");
  return `\x1b[200~${safe}\x1b[201~`;
}

// --- Quick Command Snippets (Built-in + LocalStorage Persistence) ---

export function getBuiltinSnippets(os = "") {
  const isWin = /^win(?:dows|32|64)?\b/i.test(String(os || "").trim());
  return [
    {
      id: "builtin-ctrl-c",
      name: "Ctrl+C",
      command: "\x03",
      raw: true,
      builtin: true,
      kind: "danger",
      title: "发送中断信号 (Ctrl+C)",
    },
    {
      id: "builtin-clear",
      name: "清屏",
      command: "\x0c",
      raw: true,
      builtin: true,
      kind: "control",
      title: "向终端发送清屏/重绘 (Ctrl+L)",
    },
    {
      id: "builtin-ps",
      name: "查看进程",
      command: isWin
        ? "Get-Process | Sort-Object CPU -Descending | Select-Object -First 15"
        : "ps aux | head -n 20",
      raw: false,
      builtin: true,
      kind: "command",
      title: isWin ? "查看占用最高的进程 (PowerShell)" : "查看前 20 个运行进程",
    },
    {
      id: "builtin-disk",
      name: "磁盘空间",
      command: isWin ? "Get-PSDrive -PSProvider FileSystem" : "df -h",
      raw: false,
      builtin: true,
      kind: "command",
      title: isWin ? "查看各磁盘分区剩余空间" : "查看磁盘挂载与可用空间 (df -h)",
    },
  ];
}

export function formatSnippetInput(snippet) {
  if (!snippet || typeof snippet.command !== "string" || snippet.command.length === 0) {
    return "";
  }
  if (snippet.raw) return snippet.command;
  const normalized = snippet.command.replace(/\r\n/g, "\r").replace(/\n/g, "\r");
  return normalized.endsWith("\r") ? normalized : `${normalized}\r`;
}

function defaultStorage() {
  try {
    return typeof localStorage !== "undefined" ? localStorage : null;
  } catch {
    return null;
  }
}

export function loadCustomSnippets(storage = defaultStorage()) {
  if (!storage || typeof storage.getItem !== "function") return [];
  try {
    const raw = storage.getItem(SNIPPET_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const out = [];
    const seen = new Set();
    for (const item of parsed) {
      if (!item || typeof item !== "object") continue;
      const name = String(item.name || "").trim().slice(0, 32);
      const command = String(item.command || "").trim().slice(0, 512);
      if (!name || !command) continue;
      const id = String(item.id || "").trim() || `snip-${randomUUID()}`;
      if (seen.has(id)) continue;
      seen.add(id);
      out.push({ id, name, command, raw: false, builtin: false, kind: "custom" });
      if (out.length >= 40) break;
    }
    return out;
  } catch {
    return [];
  }
}

export function saveCustomSnippets(snippets, storage = defaultStorage()) {
  if (!storage || typeof storage.setItem !== "function") return false;
  try {
    const payload = (Array.isArray(snippets) ? snippets : [])
      .filter((s) => s && !s.builtin && String(s.name || "").trim() && String(s.command || "").trim())
      .slice(0, 40)
      .map((s) => ({
        id: String(s.id || `snip-${randomUUID()}`),
        name: String(s.name).trim().slice(0, 32),
        command: String(s.command).trim().slice(0, 512),
      }));
    storage.setItem(SNIPPET_STORAGE_KEY, JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function addCustomSnippet(snippets, input) {
  const list = Array.isArray(snippets) ? snippets.slice() : [];
  const name = String(input?.name || "").trim().slice(0, 32);
  const command = String(input?.command || "").trim().slice(0, 512);
  if (!name) {
    return { ok: false, error: "请输入快捷命令名称", snippets: list };
  }
  if (!command) {
    return { ok: false, error: "请输入要执行的命令内容", snippets: list };
  }
  if (list.length >= 40) {
    return { ok: false, error: "最多可收藏 40 条常用命令，请先删除旧条目", snippets: list };
  }
  const snippet = {
    id: `snip-${randomUUID()}`,
    name,
    command,
    raw: false,
    builtin: false,
    kind: "custom",
  };
  list.push(snippet);
  return { ok: true, snippet, snippets: list };
}

export function removeCustomSnippet(snippets, id) {
  const target = String(id || "");
  return (Array.isArray(snippets) ? snippets : []).filter((item) => item && item.id !== target);
}

// --- Pure Multi-Tab Registry (Shared between UI & unit tests) ---

export function createTabRegistry() {
  let tabs = [];
  let activeId = "";
  let tabSeq = 0;
  const deviceCounters = new Map();

  function deviceDisplayName(device) {
    return String(device?.displayName || device?.name || device?.id?.slice(0, 12) || "终端");
  }

  return {
    list() {
      return tabs.slice();
    },
    size() {
      return tabs.length;
    },
    get(id) {
      return tabs.find((t) => t.id === id) || null;
    },
    getActiveId() {
      return activeId;
    },
    getActive() {
      return tabs.find((t) => t.id === activeId) || null;
    },
    createTab(device, extra = {}) {
      tabSeq += 1;
      const devKey = String(device?.id || "unknown");
      const devNum = (deviceCounters.get(devKey) || 0) + 1;
      deviceCounters.set(devKey, devNum);
      const baseLabel = deviceDisplayName(device);
      const tab = {
        id: `tab-${tabSeq}`,
        device,
        baseLabel,
        seqOnDevice: devNum,
        oscTitle: "",
        sessionId: "",
        status: "connecting",
        statusLabel: "连接中…",
        bannerMessage: "",
        bannerDisabled: false,
        hasUnread: false,
        autoFollow: true,
        scrollTop: 0,
        lastSentCols: 0,
        lastSentRows: 0,
        connectSeq: 0,
        sseAbort: null,
        inputQueue: Promise.resolve(),
        ...extra,
      };
      tabs.push(tab);
      activeId = tab.id;
      return tab;
    },
    selectTab(id) {
      const target = tabs.find((t) => t.id === id) || null;
      if (!target) return null;
      activeId = target.id;
      target.hasUnread = false;
      return target;
    },
    removeTab(id) {
      const idx = tabs.findIndex((t) => t.id === id);
      if (idx === -1) return { removed: null, nextActive: this.getActive() };
      const [removed] = tabs.splice(idx, 1);
      if (activeId === id) {
        const next = tabs[Math.min(idx, tabs.length - 1)] || null;
        activeId = next ? next.id : "";
        if (next) next.hasUnread = false;
      }
      return { removed, nextActive: this.getActive() };
    },
    clearAll() {
      const prev = tabs;
      tabs = [];
      activeId = "";
      deviceCounters.clear();
      return prev;
    },
    formatTabTitle(tab) {
      if (!tab) return "";
      if (tab.oscTitle) return tab.oscTitle;
      const sameDeviceCount = tabs.filter((t) => t.device?.id === tab.device?.id).length;
      if (sameDeviceCount > 1 || tab.seqOnDevice > 1) {
        return `${tab.baseLabel} #${tab.seqOnDevice}`;
      }
      return tab.baseLabel;
    },
  };
}

// --- Network Transport ---

function terminalAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function terminalRequest(path, payload, signal) {
  const key = terminalAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload !== undefined && payload !== null) {
    headers["Content-Type"] = "application/json";
  }
  const resp = await fetch("/api/terminal/" + path, {
    method: "POST",
    headers,
    body: JSON.stringify(payload ?? {}),
    signal,
  });
  let body = null;
  try {
    body = await resp.json();
  } catch {
    body = null;
  }
  if (!resp.ok) {
    const err = new Error(body?.error || "远程终端请求失败。");
    err.status = resp.status;
    err.code = body?.code || "";
    throw err;
  }
  return body;
}

// --- Terminal Modal Controller ---

let panelController = null;

export function mountTerminalPanel() {
  if (panelController) return panelController;
  if (typeof document === "undefined") return null;

  const backdrop = document.querySelector("#terminal-backdrop");
  const modal = document.querySelector("#terminal-modal");
  if (!backdrop || !modal) return null;

  const titleNameEl = modal.querySelector("#terminal-device-name");
  const statusDot = modal.querySelector("#terminal-status-dot");
  const statusText = modal.querySelector("#terminal-status-text");
  const clearBtn = modal.querySelector("#terminal-clear");
  const reconnectBtn = modal.querySelector("#terminal-reconnect");
  const closeBtn = modal.querySelector("#terminal-close");

  const tabsEl = modal.querySelector("#terminal-tabs");
  const newTabBtn = modal.querySelector("#terminal-new-tab");

  const snippetsListEl = modal.querySelector("#terminal-snippets-list");
  const snippetAddToggleBtn = modal.querySelector("#terminal-snippet-add-toggle");
  const snippetFormEl = modal.querySelector("#terminal-snippet-form");
  const snippetNameInput = modal.querySelector("#terminal-snippet-name");
  const snippetCmdInput = modal.querySelector("#terminal-snippet-cmd");
  const snippetCancelBtn = modal.querySelector("#terminal-snippet-cancel");
  const snippetErrorEl = modal.querySelector("#terminal-snippet-error");

  const bannerEl = modal.querySelector("#terminal-banner");
  const bannerTextEl = modal.querySelector("#terminal-banner-text");
  const bannerRetryBtn = modal.querySelector("#terminal-banner-retry");
  const viewportEl = modal.querySelector("#terminal-viewport");
  const outputEl = modal.querySelector("#terminal-output");
  const probeEl = modal.querySelector("#terminal-measure-probe");
  const scrollBottomBtn = modal.querySelector("#terminal-scroll-bottom");
  const imeInput = modal.querySelector("#terminal-ime-input");
  const modeBadgesEl = modal.querySelector("#terminal-mode-badges");

  const registry = createTabRegistry();
  let customSnippets = loadCustomSnippets();
  let lastDevice = null;
  let terminalFocused = false;
  let renderPending = false;
  let resizeTimer = 0;
  let resizeObserver = null;

  function isNearBottom() {
    if (!viewportEl) return true;
    return viewportEl.scrollHeight - viewportEl.scrollTop - viewportEl.clientHeight <= 28;
  }

  function updateScrollBottomHint() {
    if (!scrollBottomBtn || !viewportEl) return;
    const active = registry.getActive();
    const show = Boolean(active && !active.vt.isAltScreen && !isNearBottom());
    scrollBottomBtn.hidden = !show;
  }

  function updateModeBadges() {
    if (!modeBadgesEl) return;
    const active = registry.getActive();
    if (!active?.vt) {
      modeBadgesEl.replaceChildren();
      return;
    }
    const frag = document.createDocumentFragment();
    const sizePill = document.createElement("span");
    sizePill.className = "terminal-mode-pill";
    sizePill.setAttribute("data-i18n-ignore", "");
    sizePill.textContent = `${active.vt.cols}×${active.vt.rows}`;
    frag.append(sizePill);

    if (active.vt.isAltScreen) {
      const tuiPill = document.createElement("span");
      tuiPill.className = "terminal-mode-pill is-tui";
      tuiPill.textContent = "全屏应用";
      frag.append(tuiPill);
    }
    if (active.vt.bracketedPaste) {
      const pastePill = document.createElement("span");
      pastePill.className = "terminal-mode-pill";
      pastePill.textContent = "粘贴保护";
      frag.append(pastePill);
    }
    modeBadgesEl.replaceChildren(frag);
  }

  function syncHeaderAndBanner() {
    const active = registry.getActive();
    if (!active) {
      if (titleNameEl) titleNameEl.textContent = "";
      if (statusDot) statusDot.dataset.state = "offline";
      if (statusText) statusText.textContent = "已断开";
      if (bannerEl) bannerEl.hidden = true;
      updateModeBadges();
      return;
    }
    if (titleNameEl) titleNameEl.textContent = active.baseLabel;
    if (statusDot) statusDot.dataset.state = active.status;
    if (statusText) statusText.textContent = active.statusLabel;
    if (bannerEl) {
      bannerEl.hidden = !active.bannerMessage;
      bannerEl.dataset.disabled = String(Boolean(active.bannerDisabled));
      if (bannerTextEl) bannerTextEl.textContent = active.bannerMessage;
    }
    updateModeBadges();
  }

  function renderTabs() {
    if (!tabsEl) return;
    const list = registry.list();
    const activeId = registry.getActiveId();
    const frag = document.createDocumentFragment();

    for (const tab of list) {
      const tabEl = document.createElement("div");
      tabEl.className = tab.id === activeId ? "terminal-tab is-active" : "terminal-tab";
      tabEl.setAttribute("role", "tab");
      tabEl.setAttribute("aria-selected", String(tab.id === activeId));
      tabEl.dataset.tabId = tab.id;
      tabEl.title = tab.oscTitle ? `${tab.baseLabel} · ${tab.oscTitle}` : registry.formatTabTitle(tab);

      const dot = document.createElement("span");
      dot.className = "terminal-tab-dot";
      dot.dataset.state = tab.status;
      dot.setAttribute("aria-hidden", "true");
      tabEl.append(dot);

      const label = document.createElement("span");
      label.className = "terminal-tab-label";
      label.setAttribute("data-i18n-ignore", "");
      label.textContent = registry.formatTabTitle(tab);
      tabEl.append(label);

      if (tab.hasUnread && tab.id !== activeId) {
        const unread = document.createElement("span");
        unread.className = "terminal-tab-unread";
        unread.setAttribute("aria-hidden", "true");
        tabEl.append(unread);
      }

      const closeTabBtn = document.createElement("button");
      closeTabBtn.type = "button";
      closeTabBtn.className = "terminal-tab-close";
      closeTabBtn.setAttribute("aria-label", "关闭标签页");
      closeTabBtn.title = "关闭标签页";
      closeTabBtn.textContent = "×";
      closeTabBtn.addEventListener("click", (event) => {
        event.stopPropagation();
        void closeTab(tab.id);
      });
      tabEl.append(closeTabBtn);

      tabEl.addEventListener("click", () => {
        switchToTab(tab.id);
      });

      frag.append(tabEl);
    }

    tabsEl.replaceChildren(frag);
  }

  function renderSnippets() {
    if (!snippetsListEl) return;
    const active = registry.getActive();
    const builtins = getBuiltinSnippets(active?.device?.os || lastDevice?.os || "");
    const frag = document.createDocumentFragment();

    for (const snip of builtins) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "terminal-snippet-chip";
      btn.dataset.kind = snip.kind;
      btn.title = snip.title || snip.command;
      btn.textContent = snip.name;
      btn.addEventListener("click", () => {
        runSnippet(snip);
      });
      frag.append(btn);
    }

    for (const snip of customSnippets) {
      const group = document.createElement("span");
      group.className = "terminal-snippet-group";

      const runBtn = document.createElement("button");
      runBtn.type = "button";
      runBtn.className = "terminal-snippet-chip";
      runBtn.dataset.kind = "custom";
      runBtn.setAttribute("data-i18n-ignore", "");
      runBtn.title = snip.command;
      runBtn.textContent = snip.name;
      runBtn.addEventListener("click", () => {
        runSnippet(snip);
      });

      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "terminal-snippet-del";
      delBtn.setAttribute("aria-label", "删除收藏命令");
      delBtn.title = "删除收藏命令";
      delBtn.textContent = "×";
      delBtn.addEventListener("click", (event) => {
        event.stopPropagation();
        customSnippets = removeCustomSnippet(customSnippets, snip.id);
        saveCustomSnippets(customSnippets);
        renderSnippets();
        focusTerminal();
      });

      group.append(runBtn, delBtn);
      frag.append(group);
    }

    snippetsListEl.replaceChildren(frag);
  }

  function runSnippet(snippet) {
    const active = registry.getActive();
    if (!active || !active.sessionId) {
      focusTerminal();
      return;
    }
    const payload = formatSnippetInput(snippet);
    if (payload) {
      active.autoFollow = true;
      sendTabInput(active, payload);
    }
    focusTerminal();
  }

  function setSnippetFormOpen(open) {
    if (!snippetFormEl) return;
    const show = Boolean(open);
    snippetFormEl.hidden = !show;
    if (snippetErrorEl) {
      snippetErrorEl.hidden = true;
      snippetErrorEl.textContent = "";
    }
    if (show) {
      if (snippetNameInput) snippetNameInput.value = "";
      if (snippetCmdInput) snippetCmdInput.value = "";
      snippetNameInput?.focus({ preventScroll: true });
    } else {
      focusTerminal();
    }
  }

  function scheduleRender() {
    if (renderPending || !outputEl) return;
    renderPending = true;
    const raf = typeof requestAnimationFrame === "function" ? requestAnimationFrame : (fn) => setTimeout(fn, 16);
    raf(() => {
      renderPending = false;
      renderActiveTab();
    });
  }

  function renderActiveTab() {
    if (!outputEl) return;
    const active = registry.getActive();
    if (!active?.vt) {
      outputEl.replaceChildren();
      return;
    }
    const wasFollowing = active.vt.isAltScreen || active.autoFollow || isNearBottom();
    active.vt.renderToDom(outputEl, {
      focused: terminalFocused,
      includeScrollback: true,
    });
    if (viewportEl) {
      viewportEl.dataset.altScreen = String(Boolean(active.vt.isAltScreen));
      if (active.vt.isAltScreen) {
        viewportEl.scrollTop = 0;
      } else if (wasFollowing) {
        viewportEl.scrollTop = viewportEl.scrollHeight;
        active.autoFollow = true;
      }
    }
    updateModeBadges();
    updateScrollBottomHint();
  }

  function measureSize() {
    if (!viewportEl) return { cols: 100, rows: 30 };
    const rect = viewportEl.getBoundingClientRect();
    const cs = typeof getComputedStyle === "function" ? getComputedStyle(viewportEl) : null;
    const padX = cs ? (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0) : 28;
    const padY = cs ? (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0) : 20;
    const fontSize = cs ? (parseFloat(cs.fontSize) || 13) : 13;
    let charWidth = fontSize * 0.61;
    let lineHeight = cs ? (parseFloat(cs.lineHeight) || fontSize * 1.46) : 19;

    if (probeEl) {
      const probeRect = probeEl.getBoundingClientRect();
      if (probeRect.width > 10) {
        charWidth = probeRect.width / 10;
      }
      if (probeRect.height > 6) {
        lineHeight = probeRect.height;
      }
    }

    // Reserve 10px horizontally for scrollbar gutter so lines never trigger accidental h-scroll.
    return computeTerminalSize(
      Math.max(160, rect.width - padX - 10),
      Math.max(120, rect.height - padY),
      charWidth,
      lineHeight,
    );
  }

  function sendTabInput(tab, data) {
    if (!tab || !tab.sessionId || !data) return;
    const targetSession = tab.sessionId;
    tab.inputQueue = tab.inputQueue.then(async () => {
      if (tab.sessionId !== targetSession) return;
      try {
        await terminalRequest("input", { id: targetSession, data }, timeoutSignal(4000));
      } catch {
        // Disconnect state will surface via SSE stream exit.
      }
    });
  }

  function sendTabResize(tab, force = false) {
    if (!tab || backdrop.hidden) return;
    const { cols, rows } = measureSize();
    tab.vt.resize(cols, rows);
    if (tab.id === registry.getActiveId()) {
      scheduleRender();
    }
    if (!tab.sessionId) return;
    if (!force && cols === tab.lastSentCols && rows === tab.lastSentRows) return;
    tab.lastSentCols = cols;
    tab.lastSentRows = rows;
    const targetSession = tab.sessionId;
    void terminalRequest("resize", { id: targetSession, cols, rows }, timeoutSignal(4000)).catch(() => {});
  }

  function resizeAllTabs(force = false) {
    for (const tab of registry.list()) {
      sendTabResize(tab, force);
    }
  }

  async function stopTabSession(tab, { notifyServer = true } = {}) {
    if (!tab) return;
    if (tab.sseAbort) {
      tab.sseAbort.abort();
      tab.sseAbort = null;
    }
    const prevId = tab.sessionId;
    tab.sessionId = "";
    tab.lastSentCols = 0;
    tab.lastSentRows = 0;
    if (notifyServer && prevId) {
      try {
        await terminalRequest("close", { id: prevId }, timeoutSignal(3000));
      } catch {
        // Ignore close errors if already exited.
      }
    }
  }

  async function streamTabEvents(tab, id) {
    const controller = new AbortController();
    tab.sseAbort = controller;
    const key = terminalAuthKey();
    try {
      const response = await fetch(`/api/terminal/events?id=${encodeURIComponent(id)}`, {
        method: "GET",
        headers: {
          ...(key ? { "X-LanRemote-Desktop": key } : {}),
          Accept: "text/event-stream",
        },
        signal: controller.signal,
      });
      if (!response.ok || !response.body) {
        throw new Error(`HTTP ${response.status}`);
      }
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buf = "";
      while (tab.sessionId === id && !controller.signal.aborted) {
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
          if (dataLines.length === 0) continue;
          let ev;
          try {
            ev = JSON.parse(dataLines.join("\n"));
          } catch {
            continue;
          }
          if (ev.type === "stdout" && typeof ev.data === "string") {
            tab.vt.write(ev.data);
            if (tab.id === registry.getActiveId()) {
              scheduleRender();
            } else if (!tab.hasUnread) {
              tab.hasUnread = true;
              renderTabs();
            }
          } else if (ev.type === "exit") {
            const msg = ev.error
              ? `\r\n[终端会话已结束：${ev.error}]\r\n`
              : `\r\n[进程已退出，退出码 ${Number(ev.code || 0)}]\r\n`;
            tab.vt.write(msg);
            if (tab.sessionId === id) {
              tab.sessionId = "";
              tab.status = "offline";
              tab.statusLabel = "已断开";
              renderTabs();
              if (tab.id === registry.getActiveId()) {
                syncHeaderAndBanner();
                scheduleRender();
              }
            }
            return;
          }
        }
      }
      if (tab.sessionId === id) {
        tab.sessionId = "";
        tab.status = "offline";
        tab.statusLabel = "已断开";
        renderTabs();
        if (tab.id === registry.getActiveId()) {
          syncHeaderAndBanner();
        }
      }
    } catch (err) {
      if (controller.signal.aborted) return;
      if (tab.sessionId === id) {
        tab.sessionId = "";
        tab.status = "offline";
        tab.statusLabel = "已断开";
        tab.vt.write(`\r\n[终端连接已中断：${err?.message || "连接关闭"}]\r\n`);
        renderTabs();
        if (tab.id === registry.getActiveId()) {
          syncHeaderAndBanner();
          scheduleRender();
        }
      }
    } finally {
      if (tab.sseAbort === controller) tab.sseAbort = null;
    }
  }

  async function connectTab(tab) {
    if (!tab?.device?.id) return;
    const seq = (tab.connectSeq || 0) + 1;
    tab.connectSeq = seq;
    await stopTabSession(tab, { notifyServer: true });
    if (tab.connectSeq !== seq || !registry.get(tab.id)) return;
    tab.vt.reset();
    tab.oscTitle = "";
    tab.bannerMessage = "";
    tab.bannerDisabled = false;
    tab.status = "connecting";
    tab.statusLabel = "连接中…";
    renderTabs();
    if (tab.id === registry.getActiveId()) {
      syncHeaderAndBanner();
      renderActiveTab();
    }

    const { cols, rows } = measureSize();
    tab.vt.resize(cols, rows);
    tab.lastSentCols = cols;
    tab.lastSentRows = rows;

    try {
      const opened = await terminalRequest("open", { deviceId: tab.device.id, cols, rows }, timeoutSignal(8000));
      // If modal was closed, tab was removed, or a newer reconnect started while dialing, close the newly opened backend session cleanly.
      if (backdrop.hidden || !registry.get(tab.id) || tab.connectSeq !== seq) {
        if (opened?.sessionId) {
          void terminalRequest("close", { id: opened.sessionId }, timeoutSignal(2500)).catch(() => {});
        }
        return;
      }
      tab.sessionId = opened.sessionId;
      tab.status = "ok";
      tab.statusLabel = "已连接";
      renderTabs();
      if (tab.id === registry.getActiveId()) {
        syncHeaderAndBanner();
        focusTerminal();
      }
      void streamTabEvents(tab, tab.sessionId);
    } catch (err) {
      if (!registry.get(tab.id) || tab.connectSeq !== seq) return;
      const disabled = err?.code === "terminal_disabled" || err?.status === 403;
      tab.status = "offline";
      tab.statusLabel = disabled ? "未开启" : "连接失败";
      tab.bannerMessage = err?.message || "无法连接远程终端，请检查设备状态。";
      tab.bannerDisabled = disabled;
      renderTabs();
      if (tab.id === registry.getActiveId()) {
        syncHeaderAndBanner();
      }
    }
  }

  function createAndConnectTab(device) {
    if (!device?.id) return null;
    lastDevice = device;
    const { cols, rows } = measureSize();
    const tab = registry.createTab(device, { vt: null });
    tab.vt = new VT100Terminal({
      cols,
      rows,
      maxScrollback: 2000,
      onTitleChange: (title) => {
        tab.oscTitle = title;
        renderTabs();
      },
      onResponse: (seq) => {
        sendTabInput(tab, seq);
      },
    });
    renderTabs();
    renderSnippets();
    syncHeaderAndBanner();
    renderActiveTab();
    void connectTab(tab);
    return tab;
  }

  function switchToTab(tabId) {
    const prev = registry.getActive();
    if (prev && viewportEl) {
      prev.scrollTop = viewportEl.scrollTop;
      prev.autoFollow = prev.vt.isAltScreen || isNearBottom();
    }
    const next = registry.selectTab(tabId);
    if (!next) return;
    renderTabs();
    renderSnippets();
    syncHeaderAndBanner();
    sendTabResize(next, false);
    renderActiveTab();
    if (viewportEl && !next.vt.isAltScreen) {
      viewportEl.scrollTop = next.autoFollow ? viewportEl.scrollHeight : next.scrollTop;
      updateScrollBottomHint();
    }
    focusTerminal();
  }

  async function closeTab(tabId) {
    const { removed, nextActive } = registry.removeTab(tabId);
    if (!removed) return;
    await stopTabSession(removed, { notifyServer: true });
    if (!nextActive) {
      closeModal();
      return;
    }
    renderTabs();
    renderSnippets();
    syncHeaderAndBanner();
    renderActiveTab();
    if (viewportEl && !nextActive.vt.isAltScreen) {
      viewportEl.scrollTop = nextActive.autoFollow ? viewportEl.scrollHeight : nextActive.scrollTop;
      updateScrollBottomHint();
    }
    focusTerminal();
  }

  function closeModal() {
    clearTimeout(resizeTimer);
    backdrop.hidden = true;
    terminalFocused = false;
    if (snippetFormEl) snippetFormEl.hidden = true;
    const allTabs = registry.clearAll();
    if (outputEl) {
      delete outputEl._vtRenderState;
      outputEl.replaceChildren();
    }
    renderTabs();
    syncHeaderAndBanner();
    for (const tab of allTabs) {
      void stopTabSession(tab, { notifyServer: true });
    }
  }

  async function copySelection() {
    const sel = typeof window !== "undefined" ? String(window.getSelection?.() || "") : "";
    if (!sel) return false;
    try {
      const key = terminalAuthKey();
      if (key && typeof window.lanremoteClipboard === "function") {
        await window.lanremoteClipboard("write", sel, key);
      } else if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(sel);
      }
      return true;
    } catch {
      return false;
    }
  }

  function sendPasteText(rawText) {
    const active = registry.getActive();
    if (!active || !active.sessionId || !rawText) return;
    const encoded = encodeBracketedPaste(rawText, active.vt.bracketedPaste);
    if (encoded) {
      active.autoFollow = true;
      sendTabInput(active, encoded);
    }
  }

  async function pasteFromClipboard() {
    const active = registry.getActive();
    if (!active || !active.sessionId) return;
    let text = "";
    try {
      const key = terminalAuthKey();
      if (key && typeof window.lanremoteClipboard === "function") {
        text = String((await window.lanremoteClipboard("read", "", key)) || "");
      } else if (navigator.clipboard?.readText) {
        text = String((await navigator.clipboard.readText()) || "");
      }
    } catch {
      text = "";
    }
    if (text) sendPasteText(text);
  }

  function focusTerminal() {
    if (imeInput) {
      imeInput.focus({ preventScroll: true });
    } else {
      viewportEl?.focus({ preventScroll: true });
    }
  }

  function setFocusedState(isFocused) {
    if (terminalFocused === isFocused) return;
    terminalFocused = isFocused;
    scheduleRender();
  }

  function handleKeyDown(event) {
    if (backdrop.hidden) return;
    const active = registry.getActive();
    const sel = typeof window !== "undefined" ? String(window.getSelection?.() || "") : "";
    const encoded = encodeTerminalKeyEvent(event, sel.length > 0, {
      applicationCursorKeys: Boolean(active?.vt?.applicationCursorKeys),
    });
    if (encoded.action === "ignore") return;
    if (encoded.action === "copy") {
      event.preventDefault();
      event.stopPropagation();
      void copySelection();
      return;
    }
    if (encoded.action === "paste") {
      event.preventDefault();
      event.stopPropagation();
      void pasteFromClipboard();
      return;
    }
    if (encoded.action === "send" && encoded.data) {
      event.preventDefault();
      event.stopPropagation();
      if (active) {
        active.autoFollow = true;
        sendTabInput(active, encoded.data);
      }
    }
  }

  viewportEl?.addEventListener("click", () => {
    const sel = typeof window !== "undefined" ? String(window.getSelection?.() || "") : "";
    if (!sel) focusTerminal();
  });
  viewportEl?.addEventListener("contextmenu", (event) => {
    event.preventDefault();
    const sel = typeof window !== "undefined" ? String(window.getSelection?.() || "") : "";
    if (sel) {
      void copySelection();
      window.getSelection?.()?.removeAllRanges?.();
    } else {
      void pasteFromClipboard();
    }
  });
  viewportEl?.addEventListener("scroll", () => {
    const active = registry.getActive();
    if (active && !active.vt.isAltScreen) {
      active.autoFollow = isNearBottom();
      active.scrollTop = viewportEl.scrollTop;
    }
    updateScrollBottomHint();
  });
  scrollBottomBtn?.addEventListener("click", () => {
    const active = registry.getActive();
    if (active && viewportEl) {
      active.autoFollow = true;
      viewportEl.scrollTop = viewportEl.scrollHeight;
      updateScrollBottomHint();
    }
    focusTerminal();
  });

  viewportEl?.addEventListener("keydown", handleKeyDown);
  viewportEl?.addEventListener("focus", () => setFocusedState(true));
  viewportEl?.addEventListener("blur", () => {
    if (document.activeElement !== imeInput) setFocusedState(false);
  });

  imeInput?.addEventListener("keydown", handleKeyDown);
  imeInput?.addEventListener("focus", () => setFocusedState(true));
  imeInput?.addEventListener("blur", () => {
    if (document.activeElement !== viewportEl) setFocusedState(false);
  });
  imeInput?.addEventListener("compositionend", () => {
    const val = imeInput.value;
    imeInput.value = "";
    const active = registry.getActive();
    if (val && active) {
      active.autoFollow = true;
      sendTabInput(active, val);
    }
  });
  imeInput?.addEventListener("input", (event) => {
    if (event.isComposing) return;
    const val = imeInput.value;
    imeInput.value = "";
    const active = registry.getActive();
    if (val && active) {
      active.autoFollow = true;
      sendTabInput(active, val);
    }
  });

  modal.addEventListener("paste", (event) => {
    // Never hijack paste inside the inline snippet editor form.
    if (event.target && typeof event.target.closest === "function" && event.target.closest("#terminal-snippet-form")) {
      return;
    }
    const active = registry.getActive();
    if (!active || !active.sessionId) return;
    const text = event.clipboardData?.getData("text/plain");
    if (text) {
      event.preventDefault();
      sendPasteText(text);
    }
  });

  newTabBtn?.addEventListener("click", () => {
    const targetDevice = registry.getActive()?.device || lastDevice;
    if (targetDevice) createAndConnectTab(targetDevice);
  });

  snippetAddToggleBtn?.addEventListener("click", () => {
    if (!snippetFormEl) return;
    setSnippetFormOpen(snippetFormEl.hidden);
  });

  snippetCancelBtn?.addEventListener("click", () => {
    setSnippetFormOpen(false);
  });

  snippetFormEl?.addEventListener("submit", (event) => {
    event.preventDefault();
    const res = addCustomSnippet(customSnippets, {
      name: snippetNameInput?.value || "",
      command: snippetCmdInput?.value || "",
    });
    if (!res.ok) {
      if (snippetErrorEl) {
        snippetErrorEl.textContent = res.error;
        snippetErrorEl.hidden = false;
      }
      return;
    }
    customSnippets = res.snippets;
    saveCustomSnippets(customSnippets);
    renderSnippets();
    setSnippetFormOpen(false);
  });

  clearBtn?.addEventListener("click", () => {
    const active = registry.getActive();
    if (active?.vt) {
      active.vt.clearScreenAndScrollback();
      renderActiveTab();
    }
    focusTerminal();
  });
  reconnectBtn?.addEventListener("click", () => {
    const active = registry.getActive();
    if (active) void connectTab(active);
  });
  bannerRetryBtn?.addEventListener("click", () => {
    const active = registry.getActive();
    if (active) void connectTab(active);
  });

  closeBtn?.addEventListener("click", closeModal);
  backdrop.addEventListener("click", (event) => {
    if (event.target === backdrop) closeModal();
  });

  if (typeof ResizeObserver === "function" && viewportEl) {
    resizeObserver = new ResizeObserver(() => {
      if (backdrop.hidden || registry.size() === 0) return;
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => resizeAllTabs(false), 100);
    });
    resizeObserver.observe(viewportEl);
  }

  window.addEventListener("linzhuo:config-imported", () => {
    customSnippets = loadCustomSnippets();
    renderSnippets();
  });

  window.addEventListener("pagehide", () => {
    const allTabs = registry.clearAll();
    for (const tab of allTabs) {
      void stopTabSession(tab, { notifyServer: true });
    }
  });

  panelController = {
    open(device) {
      if (!device?.id) return;
      backdrop.hidden = false;
      createAndConnectTab(device);
    },
    openNewTab(device) {
      const target = device || registry.getActive()?.device || lastDevice;
      if (!target?.id) return;
      backdrop.hidden = false;
      createAndConnectTab(target);
    },
    close: closeModal,
    isOpen() {
      return !backdrop.hidden;
    },
  };
  return panelController;
}

export function openRemoteTerminal(device) {
  const ctrl = mountTerminalPanel();
  ctrl?.open(device);
}
