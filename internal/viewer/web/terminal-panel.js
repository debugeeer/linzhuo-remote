import { timeoutSignal } from "./compat.js";

const STANDARD_COLORS = Object.freeze([
  "#1c2128", "#f85149", "#3fb950", "#d29922",
  "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
]);

const BRIGHT_COLORS = Object.freeze([
  "#6e7681", "#ff7b72", "#56d364", "#e3b341",
  "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
]);

const DEFAULT_STYLE = Object.freeze({
  fg: "",
  bg: "",
  bold: false,
  dim: false,
  italic: false,
  underline: false,
  inverse: false,
});

export function escapeHtml(text) {
  return String(text ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function ansi256ToHex(index) {
  const n = Number(index);
  if (!Number.isInteger(n) || n < 0 || n > 255) return "";
  if (n < 8) return STANDARD_COLORS[n];
  if (n < 16) return BRIGHT_COLORS[n - 8];
  if (n < 232) {
    const idx = n - 16;
    const r = Math.floor(idx / 36);
    const g = Math.floor((idx % 36) / 6);
    const b = idx % 6;
    const levels = [0, 95, 135, 175, 215, 255];
    return `rgb(${levels[r]},${levels[g]},${levels[b]})`;
  }
  const gray = 8 + (n - 232) * 10;
  return `rgb(${gray},${gray},${gray})`;
}

function cloneStyle(style) {
  return {
    fg: style?.fg || "",
    bg: style?.bg || "",
    bold: Boolean(style?.bold),
    dim: Boolean(style?.dim),
    italic: Boolean(style?.italic),
    underline: Boolean(style?.underline),
    inverse: Boolean(style?.inverse),
  };
}

function applySgrParams(style, paramStr) {
  const next = cloneStyle(style);
  const raw = paramStr === "" ? ["0"] : paramStr.split(";");
  const codes = raw.map((part) => {
    const n = Number.parseInt(part, 10);
    return Number.isNaN(n) ? 0 : n;
  });

  for (let i = 0; i < codes.length; i++) {
    const code = codes[i];
    if (code === 0) {
      next.fg = "";
      next.bg = "";
      next.bold = false;
      next.dim = false;
      next.italic = false;
      next.underline = false;
      next.inverse = false;
    } else if (code === 1) {
      next.bold = true;
    } else if (code === 2) {
      next.dim = true;
    } else if (code === 3) {
      next.italic = true;
    } else if (code === 4) {
      next.underline = true;
    } else if (code === 7) {
      next.inverse = true;
    } else if (code === 22) {
      next.bold = false;
      next.dim = false;
    } else if (code === 23) {
      next.italic = false;
    } else if (code === 24) {
      next.underline = false;
    } else if (code === 27) {
      next.inverse = false;
    } else if (code >= 30 && code <= 37) {
      next.fg = STANDARD_COLORS[code - 30];
    } else if (code === 39) {
      next.fg = "";
    } else if (code >= 40 && code <= 47) {
      next.bg = STANDARD_COLORS[code - 40];
    } else if (code === 49) {
      next.bg = "";
    } else if (code >= 90 && code <= 97) {
      next.fg = BRIGHT_COLORS[code - 90];
    } else if (code >= 100 && code <= 107) {
      next.bg = BRIGHT_COLORS[code - 100];
    } else if (code === 38 || code === 48) {
      const isBg = code === 48;
      const mode = codes[i + 1];
      if (mode === 5 && i + 2 < codes.length) {
        const color = ansi256ToHex(codes[i + 2]);
        if (color) {
          if (isBg) next.bg = color;
          else next.fg = color;
        }
        i += 2;
      } else if (mode === 2 && i + 4 < codes.length) {
        const r = Math.max(0, Math.min(255, codes[i + 2]));
        const g = Math.max(0, Math.min(255, codes[i + 3]));
        const b = Math.max(0, Math.min(255, codes[i + 4]));
        const color = `rgb(${r},${g},${b})`;
        if (isBg) next.bg = color;
        else next.fg = color;
        i += 4;
      }
    }
  }
  return next;
}

export function styleToCss(style) {
  if (!style) return "";
  const parts = [];
  const fg = style.inverse ? (style.bg || "#0d1117") : style.fg;
  const bg = style.inverse ? (style.fg || "#e6edf3") : style.bg;
  if (fg) parts.push(`color:${fg}`);
  if (bg) parts.push(`background-color:${bg}`);
  if (style.bold) parts.push("font-weight:700");
  if (style.dim) parts.push("opacity:0.72");
  if (style.italic) parts.push("font-style:italic");
  if (style.underline) parts.push("text-decoration:underline");
  return parts.join(";");
}

/**
 * Parses ANSI escape codes into strictly HTML-escaped styled segments and
 * clear-screen markers while stripping OSC titles and unsupported CSI codes.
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
        // CSI sequence: ESC [ <params> <final byte 0x40..0x7E>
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
        // OSC sequence: ESC ] ... (BEL or ST)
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
      // Form feed (Ctrl+L) triggers clear screen.
      flushPlain(i);
      segments.push({ type: "clear" });
      i += 1;
      plainStart = i;
      continue;
    } else if (ch === 0x07) {
      // Strip bare BEL characters.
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

export function encodeTerminalKeyEvent(event, hasSelection = false) {
  if (!event || event.isComposing || event.key === "Process") {
    return { action: "ignore", data: null };
  }
  const key = String(event.key || "");
  const ctrl = Boolean(event.ctrlKey);
  const shift = Boolean(event.shiftKey);
  const alt = Boolean(event.altKey);
  const meta = Boolean(event.metaKey);

  if (key === "Shift" || key === "Control" || key === "Alt" || key === "Meta" || key === "CapsLock") {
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

  if (ctrl && !alt) {
    if (key.length === 1) {
      const upper = key.toUpperCase();
      const code = upper.charCodeAt(0);
      if (code >= 65 && code <= 90) {
        return { action: "send", data: String.fromCharCode(code - 64) };
      }
      if (key === "[") return { action: "send", data: "\x1b" };
      if (key === "\\") return { action: "send", data: "\x1c" };
      if (key === "]") return { action: "send", data: "\x1d" };
      if (key === " ") return { action: "send", data: "\x00" };
    }
  }

  switch (key) {
    case "Enter":
      return { action: "send", data: "\r" };
    case "Backspace":
      return { action: "send", data: "\x7f" };
    case "Tab":
      return { action: "send", data: "\t" };
    case "Escape":
      return { action: "send", data: "\x1b" };
    case "ArrowUp":
      return { action: "send", data: "\x1b[A" };
    case "ArrowDown":
      return { action: "send", data: "\x1b[B" };
    case "ArrowRight":
      return { action: "send", data: "\x1b[C" };
    case "ArrowLeft":
      return { action: "send", data: "\x1b[D" };
    case "Home":
      return { action: "send", data: "\x1b[H" };
    case "End":
      return { action: "send", data: "\x1b[F" };
    case "Delete":
      return { action: "send", data: "\x1b[3~" };
    case "Insert":
      return { action: "send", data: "\x1b[2~" };
    case "PageUp":
      return { action: "send", data: "\x1b[5~" };
    case "PageDown":
      return { action: "send", data: "\x1b[6~" };
    default:
      break;
  }

  if (!ctrl && !alt && key.length === 1) {
    return { action: "send", data: key };
  }
  return { action: "ignore", data: null };
}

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

const MAX_TERMINAL_LINES = 1500;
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
  const bannerEl = modal.querySelector("#terminal-banner");
  const bannerTextEl = modal.querySelector("#terminal-banner-text");
  const bannerRetryBtn = modal.querySelector("#terminal-banner-retry");
  const viewportEl = modal.querySelector("#terminal-viewport");
  const outputEl = modal.querySelector("#terminal-output");
  const imeInput = modal.querySelector("#terminal-ime-input");

  let activeDevice = null;
  let sessionId = "";
  let sseAbort = null;
  let ansiState = cloneStyle(DEFAULT_STYLE);
  let lines = [[]]; // Array of lines, each line is an array of { text, style }
  let cursorAtLineStart = false;
  let resizeTimer = 0;
  let lastSentCols = 0;
  let lastSentRows = 0;
  let renderPending = false;
  let inputQueue = Promise.resolve();
  let resizeObserver = null;

  function setStatus(state, label) {
    if (statusDot) statusDot.dataset.state = state;
    if (statusText) statusText.textContent = label;
  }

  function showBanner(message = "", isDisabled = false) {
    if (!bannerEl) return;
    bannerEl.hidden = !message;
    bannerEl.dataset.disabled = String(Boolean(isDisabled));
    if (bannerTextEl) bannerTextEl.textContent = message;
  }

  function scheduleRender() {
    if (renderPending || !outputEl) return;
    renderPending = true;
    const raf = typeof requestAnimationFrame === "function" ? requestAnimationFrame : (fn) => setTimeout(fn, 16);
    raf(() => {
      renderPending = false;
      renderBuffer();
    });
  }

  function renderBuffer() {
    if (!outputEl) return;
    const frag = document.createDocumentFragment();
    for (let i = 0; i < lines.length; i++) {
      const lineDiv = document.createElement("div");
      lineDiv.className = "terminal-line";
      const segs = lines[i];
      if (!segs || segs.length === 0) {
        lineDiv.textContent = "\u200b";
      } else {
        for (const seg of segs) {
          const css = styleToCss(seg.style);
          if (css) {
            const span = document.createElement("span");
            span.setAttribute("style", css);
            span.textContent = seg.text;
            lineDiv.append(span);
          } else {
            lineDiv.append(document.createTextNode(seg.text));
          }
        }
      }
      frag.append(lineDiv);
    }
    outputEl.replaceChildren(frag);
    if (viewportEl) {
      viewportEl.scrollTop = viewportEl.scrollHeight;
    }
  }

  function resetBuffer() {
    lines = [[]];
    ansiState = cloneStyle(DEFAULT_STYLE);
    cursorAtLineStart = false;
    renderBuffer();
  }

  function appendStyledText(text, style) {
    let i = 0;
    while (i < text.length) {
      const ch = text[i];
      if (ch === "\r") {
        if (text[i + 1] === "\n") {
          lines.push([]);
          cursorAtLineStart = false;
          i += 2;
        } else {
          cursorAtLineStart = true;
          i += 1;
        }
        continue;
      }
      if (ch === "\n") {
        lines.push([]);
        cursorAtLineStart = false;
        i += 1;
        continue;
      }
      if (ch === "\b") {
        const cur = lines[lines.length - 1];
        if (cur.length > 0) {
          const last = cur[cur.length - 1];
          const chars = Array.from(last.text);
          chars.pop();
          if (chars.length === 0) cur.pop();
          else last.text = chars.join("");
        }
        i += 1;
        continue;
      }

      // Collect a contiguous run of ordinary characters.
      let j = i + 1;
      while (j < text.length && text[j] !== "\r" && text[j] !== "\n" && text[j] !== "\b") {
        j++;
      }
      const run = text.slice(i, j);
      if (cursorAtLineStart) {
        lines[lines.length - 1] = [];
        cursorAtLineStart = false;
      }
      const cur = lines[lines.length - 1];
      const prev = cur[cur.length - 1];
      if (prev && styleToCss(prev.style) === styleToCss(style)) {
        prev.text += run;
      } else {
        cur.push({ text: run, style: cloneStyle(style) });
      }
      i = j;
    }

    if (lines.length > MAX_TERMINAL_LINES) {
      lines = lines.slice(lines.length - MAX_TERMINAL_LINES);
    }
  }

  function appendOutput(rawText) {
    const parsed = parseAnsiSegments(rawText, ansiState);
    ansiState = parsed.state;
    for (const seg of parsed.segments) {
      if (seg.type === "clear") {
        lines = [[]];
        cursorAtLineStart = false;
        continue;
      }
      appendStyledText(seg.text, seg.style);
    }
    scheduleRender();
  }

  function measureSize() {
    if (!viewportEl) return { cols: 100, rows: 30 };
    const rect = viewportEl.getBoundingClientRect();
    const cs = typeof getComputedStyle === "function" ? getComputedStyle(viewportEl) : null;
    const padX = cs ? (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0) : 24;
    const padY = cs ? (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0) : 20;
    const fontSize = cs ? (parseFloat(cs.fontSize) || 13) : 13;
    const lineHeight = cs ? (parseFloat(cs.lineHeight) || fontSize * 1.45) : 19;
    return computeTerminalSize(
      Math.max(160, rect.width - padX),
      Math.max(120, rect.height - padY),
      fontSize * 0.61,
      lineHeight,
    );
  }

  function sendInput(data) {
    if (!sessionId || !data) return;
    const targetSession = sessionId;
    inputQueue = inputQueue.then(async () => {
      if (sessionId !== targetSession) return;
      try {
        await terminalRequest("input", { id: targetSession, data }, timeoutSignal(4000));
      } catch {
        // Disconnect state will surface via SSE stream exit.
      }
    });
  }

  function sendResize(force = false) {
    if (!sessionId || backdrop.hidden) return;
    const { cols, rows } = measureSize();
    if (!force && cols === lastSentCols && rows === lastSentRows) return;
    lastSentCols = cols;
    lastSentRows = rows;
    const targetSession = sessionId;
    void terminalRequest("resize", { id: targetSession, cols, rows }, timeoutSignal(4000)).catch(() => {});
  }

  async function stopSession({ notifyServer = true } = {}) {
    clearTimeout(resizeTimer);
    if (sseAbort) {
      sseAbort.abort();
      sseAbort = null;
    }
    const prevId = sessionId;
    sessionId = "";
    lastSentCols = 0;
    lastSentRows = 0;
    if (notifyServer && prevId) {
      try {
        await terminalRequest("close", { id: prevId }, timeoutSignal(3000));
      } catch {
        // Ignore close errors if already exited.
      }
    }
  }

  async function streamEvents(id) {
    const controller = new AbortController();
    sseAbort = controller;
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
      while (sessionId === id && !controller.signal.aborted) {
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
            appendOutput(ev.data);
          } else if (ev.type === "exit") {
            const msg = ev.error
              ? `\r\n[终端会话已结束：${ev.error}]\r\n`
              : `\r\n[进程已退出，退出码 ${Number(ev.code || 0)}]\r\n`;
            appendOutput(msg);
            if (sessionId === id) {
              sessionId = "";
              setStatus("offline", "已断开");
            }
            return;
          }
        }
      }
      if (sessionId === id) {
        sessionId = "";
        setStatus("offline", "已断开");
      }
    } catch (err) {
      if (controller.signal.aborted) return;
      if (sessionId === id) {
        sessionId = "";
        setStatus("offline", "已断开");
        appendOutput(`\r\n[终端连接已中断：${err?.message || "连接关闭"}]\r\n`);
      }
    } finally {
      if (sseAbort === controller) sseAbort = null;
    }
  }

  async function connectDevice(device) {
    if (!device?.id) return;
    activeDevice = device;
    await stopSession({ notifyServer: true });
    resetBuffer();
    showBanner("");
    if (titleNameEl) {
      titleNameEl.textContent = device.displayName || device.name || device.id.slice(0, 12);
    }
    setStatus("connecting", "连接中…");

    const { cols, rows } = measureSize();
    lastSentCols = cols;
    lastSentRows = rows;
    try {
      const opened = await terminalRequest("open", { deviceId: device.id, cols, rows }, timeoutSignal(8000));
      if (backdrop.hidden || activeDevice?.id !== device.id) {
        if (opened?.sessionId) {
          void terminalRequest("close", { id: opened.sessionId }, timeoutSignal(2500)).catch(() => {});
        }
        return;
      }
      sessionId = opened.sessionId;
      setStatus("ok", "已连接");
      focusTerminal();
      void streamEvents(sessionId);
    } catch (err) {
      const disabled = err?.code === "terminal_disabled" || err?.status === 403;
      setStatus("offline", disabled ? "未开启" : "连接失败");
      showBanner(err?.message || "无法连接远程终端，请检查设备状态。", disabled);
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

  async function pasteFromClipboard() {
    if (!sessionId) return;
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
    if (text) {
      sendInput(text.replace(/\r?\n/g, "\r"));
    }
  }

  function focusTerminal() {
    if (imeInput) {
      imeInput.focus({ preventScroll: true });
    } else {
      viewportEl?.focus({ preventScroll: true });
    }
  }

  function handleKeyDown(event) {
    if (backdrop.hidden) return;
    const sel = typeof window !== "undefined" ? String(window.getSelection?.() || "") : "";
    const encoded = encodeTerminalKeyEvent(event, sel.length > 0);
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
      sendInput(encoded.data);
    }
  }

  viewportEl?.addEventListener("mousedown", () => {
    // Allow users to drag-select text to copy without losing selection.
  });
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
  viewportEl?.addEventListener("keydown", handleKeyDown);
  imeInput?.addEventListener("keydown", handleKeyDown);
  imeInput?.addEventListener("compositionend", () => {
    const val = imeInput.value;
    imeInput.value = "";
    if (val) sendInput(val);
  });
  imeInput?.addEventListener("input", (event) => {
    if (event.isComposing) return;
    const val = imeInput.value;
    imeInput.value = "";
    if (val) sendInput(val);
  });
  modal.addEventListener("paste", (event) => {
    if (!sessionId) return;
    const text = event.clipboardData?.getData("text/plain");
    if (text) {
      event.preventDefault();
      sendInput(text.replace(/\r?\n/g, "\r"));
    }
  });

  clearBtn?.addEventListener("click", () => {
    resetBuffer();
    focusTerminal();
  });
  reconnectBtn?.addEventListener("click", () => {
    if (activeDevice) void connectDevice(activeDevice);
  });
  bannerRetryBtn?.addEventListener("click", () => {
    if (activeDevice) void connectDevice(activeDevice);
  });

  function closeModal() {
    backdrop.hidden = true;
    void stopSession({ notifyServer: true });
  }

  closeBtn?.addEventListener("click", closeModal);
  backdrop.addEventListener("click", (event) => {
    if (event.target === backdrop) closeModal();
  });

  if (typeof ResizeObserver === "function" && viewportEl) {
    resizeObserver = new ResizeObserver(() => {
      if (backdrop.hidden || !sessionId) return;
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => sendResize(false), 120);
    });
    resizeObserver.observe(viewportEl);
  }

  window.addEventListener("pagehide", () => {
    void stopSession({ notifyServer: true });
  });

  panelController = {
    open(device) {
      if (!device?.id) return;
      backdrop.hidden = false;
      void connectDevice(device);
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
