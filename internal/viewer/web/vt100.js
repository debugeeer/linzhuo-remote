// Pure ES-module VT100 / xterm-256color cell-buffer terminal emulator.
// Zero external dependencies; embedded directly by go:embed.

export const STANDARD_COLORS = Object.freeze([
  "#1c2128", "#f85149", "#3fb950", "#d29922",
  "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
]);

export const BRIGHT_COLORS = Object.freeze([
  "#6e7681", "#ff7b72", "#56d364", "#e3b341",
  "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
]);

export const DEFAULT_STYLE = Object.freeze({
  fg: "",
  bg: "",
  bold: false,
  dim: false,
  italic: false,
  underline: false,
  inverse: false,
  hidden: false,
  strikethrough: false,
});

// DEC Special Graphics (line-drawing) charset for ESC ( 0 / ESC ) 0.
const DEC_SPECIAL_GRAPHICS = Object.freeze({
  "`": "◆",
  a: "▒",
  f: "°",
  g: "±",
  j: "┘",
  k: "┐",
  l: "┌",
  m: "└",
  n: "┼",
  o: "⎺",
  p: "⎻",
  q: "─",
  r: "⎼",
  s: "⎽",
  t: "├",
  u: "┤",
  v: "┴",
  w: "┬",
  x: "│",
  y: "≤",
  z: "≥",
  "{": "π",
  "|": "≠",
  "}": "£",
  "~": "·",
});

export function escapeHtml(text) {
  return String(text ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function ansi256ToHex(index) {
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

export function cloneStyle(style) {
  return {
    fg: style?.fg || "",
    bg: style?.bg || "",
    bold: Boolean(style?.bold),
    dim: Boolean(style?.dim),
    italic: Boolean(style?.italic),
    underline: Boolean(style?.underline),
    inverse: Boolean(style?.inverse),
    hidden: Boolean(style?.hidden),
    strikethrough: Boolean(style?.strikethrough),
  };
}

function clampByte(n) {
  const v = Number.isFinite(n) ? Math.trunc(n) : 0;
  return Math.max(0, Math.min(255, v));
}

function applyColonExtendedColor(next, isBg, subParts) {
  const mode = Number.parseInt(subParts[1], 10);
  if (mode === 5 && subParts.length >= 3) {
    const color = ansi256ToHex(Number.parseInt(subParts[2], 10));
    if (color) {
      if (isBg) next.bg = color;
      else next.fg = color;
    }
    return;
  }
  if (mode === 2) {
    // Supports both ITU T.416 `38:2:cs:r:g:b` (6+ parts) and short `38:2:r:g:b` (5 parts).
    const offset = subParts.length >= 6 ? 3 : 2;
    if (subParts.length >= offset + 3) {
      const r = clampByte(Number.parseInt(subParts[offset], 10));
      const g = clampByte(Number.parseInt(subParts[offset + 1], 10));
      const b = clampByte(Number.parseInt(subParts[offset + 2], 10));
      const color = `rgb(${r},${g},${b})`;
      if (isBg) next.bg = color;
      else next.fg = color;
    }
  }
}

export function applySgrParams(style, paramStr) {
  const next = cloneStyle(style);
  const raw = paramStr === "" ? ["0"] : String(paramStr).split(";");

  for (let i = 0; i < raw.length; i++) {
    const part = raw[i];
    if (part.includes(":")) {
      const sub = part.split(":");
      const head = Number.parseInt(sub[0], 10);
      if (head === 38 || head === 48) {
        applyColonExtendedColor(next, head === 48, sub);
      } else if (head === 4) {
        const subMode = Number.parseInt(sub[1], 10);
        next.underline = subMode !== 0;
      }
      continue;
    }

    const code = part === "" ? 0 : Number.parseInt(part, 10);
    if (Number.isNaN(code)) continue;

    if (code === 0) {
      next.fg = "";
      next.bg = "";
      next.bold = false;
      next.dim = false;
      next.italic = false;
      next.underline = false;
      next.inverse = false;
      next.hidden = false;
      next.strikethrough = false;
    } else if (code === 1) {
      next.bold = true;
    } else if (code === 2) {
      next.dim = true;
    } else if (code === 3) {
      next.italic = true;
    } else if (code === 4 || code === 21) {
      next.underline = true;
    } else if (code === 7) {
      next.inverse = true;
    } else if (code === 8) {
      next.hidden = true;
    } else if (code === 9) {
      next.strikethrough = true;
    } else if (code === 22) {
      next.bold = false;
      next.dim = false;
    } else if (code === 23) {
      next.italic = false;
    } else if (code === 24) {
      next.underline = false;
    } else if (code === 27) {
      next.inverse = false;
    } else if (code === 28) {
      next.hidden = false;
    } else if (code === 29) {
      next.strikethrough = false;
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
      const mode = Number.parseInt(raw[i + 1], 10);
      if (mode === 5 && i + 2 < raw.length) {
        const color = ansi256ToHex(Number.parseInt(raw[i + 2], 10));
        if (color) {
          if (isBg) next.bg = color;
          else next.fg = color;
        }
        i += 2;
      } else if (mode === 2 && i + 4 < raw.length) {
        const r = clampByte(Number.parseInt(raw[i + 2], 10));
        const g = clampByte(Number.parseInt(raw[i + 3], 10));
        const b = clampByte(Number.parseInt(raw[i + 4], 10));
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
  const rawFg = style.inverse ? (style.bg || "#0d1117") : style.fg;
  const fg = style.hidden ? "transparent" : rawFg;
  const bg = style.inverse ? (style.fg || "#e6edf3") : style.bg;
  if (fg) parts.push(`color:${fg}`);
  if (bg) parts.push(`background-color:${bg}`);
  if (style.bold) parts.push("font-weight:700");
  if (style.dim) parts.push("opacity:0.72");
  if (style.italic) parts.push("font-style:italic");
  if (style.underline && style.strikethrough) {
    parts.push("text-decoration:underline line-through");
  } else if (style.underline) {
    parts.push("text-decoration:underline");
  } else if (style.strikethrough) {
    parts.push("text-decoration:line-through");
  }
  return parts.join(";");
}

/**
 * Returns terminal column width for a Unicode code point:
 * 0 for combining/zero-width marks, 2 for East Asian Wide / Fullwidth / Emoji, 1 otherwise.
 */
export function charDisplayWidth(cp) {
  if (!Number.isInteger(cp) || cp < 0) return 0;
  if (cp === 0) return 0;
  if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0)) return 0;

  // Common combining marks & zero-width format characters.
  if (
    (cp >= 0x0300 && cp <= 0x036f) ||
    (cp >= 0x1ab0 && cp <= 0x1aff) ||
    (cp >= 0x1dc0 && cp <= 0x1dff) ||
    (cp >= 0x200b && cp <= 0x200f) ||
    (cp >= 0x202a && cp <= 0x202e) ||
    (cp >= 0x20d0 && cp <= 0x20ff) ||
    (cp >= 0xfe00 && cp <= 0xfe0f) ||
    (cp >= 0xfe20 && cp <= 0xfe2f) ||
    cp === 0xfeff
  ) {
    return 0;
  }

  // East Asian Wide, Fullwidth, Hangul, CJK, and common Emoji blocks.
  if (
    (cp >= 0x1100 && cp <= 0x115f) ||
    cp === 0x2329 ||
    cp === 0x232a ||
    (cp >= 0x2e80 && cp <= 0x303e) ||
    (cp >= 0x3040 && cp <= 0xa4cf) ||
    (cp >= 0xa960 && cp <= 0xa97c) ||
    (cp >= 0xac00 && cp <= 0xd7a3) ||
    (cp >= 0xf900 && cp <= 0xfaff) ||
    (cp >= 0xfe10 && cp <= 0xfe19) ||
    (cp >= 0xfe30 && cp <= 0xfe6f) ||
    (cp >= 0xff00 && cp <= 0xff60) ||
    (cp >= 0xffe0 && cp <= 0xffe6) ||
    (cp >= 0x1f300 && cp <= 0x1f9ff) ||
    (cp >= 0x1fa00 && cp <= 0x1faff) ||
    (cp >= 0x20000 && cp <= 0x2fffd) ||
    (cp >= 0x30000 && cp <= 0x3fffd)
  ) {
    return 2;
  }

  return 1;
}

export function isWideChar(ch) {
  if (!ch) return false;
  const cp = ch.codePointAt(0);
  return cp !== undefined && charDisplayWidth(cp) === 2;
}

function makeBlankCell(bg = "") {
  return {
    ch: " ",
    width: 1,
    fg: "",
    bg,
    bold: false,
    dim: false,
    italic: false,
    underline: false,
    inverse: false,
    hidden: false,
    strikethrough: false,
  };
}

function makeCell(ch, width, style) {
  return {
    ch,
    width,
    fg: style.fg || "",
    bg: style.bg || "",
    bold: Boolean(style.bold),
    dim: Boolean(style.dim),
    italic: Boolean(style.italic),
    underline: Boolean(style.underline),
    inverse: Boolean(style.inverse),
    hidden: Boolean(style.hidden),
    strikethrough: Boolean(style.strikethrough),
  };
}

function makeBlankRow(cols, bg = "") {
  const row = new Array(cols);
  for (let i = 0; i < cols; i++) {
    row[i] = makeBlankCell(bg);
  }
  return row;
}

function sameCellStyle(a, b) {
  return (
    a.fg === b.fg &&
    a.bg === b.bg &&
    a.bold === b.bold &&
    a.dim === b.dim &&
    a.italic === b.italic &&
    a.underline === b.underline &&
    a.inverse === b.inverse &&
    a.hidden === b.hidden &&
    a.strikethrough === b.strikethrough
  );
}

function hasVisibleEmptyStyle(cell) {
  return Boolean(cell.bg || cell.inverse || cell.underline || cell.strikethrough);
}

/**
 * O(1) circular ring buffer for primary terminal scrollback lines.
 */
class ScrollbackRing {
  constructor(capacity = 2000) {
    this.capacity = Math.max(0, Math.trunc(capacity));
    this._buf = new Array(this.capacity);
    this._head = 0;
    this._size = 0;
    this.totalPushed = 0;
    this.clearCount = 0;
  }

  get length() {
    return this._size;
  }

  push(row) {
    if (this.capacity === 0) return;
    if (this._size < this.capacity) {
      this._buf[(this._head + this._size) % this.capacity] = row;
      this._size++;
    } else {
      this._buf[this._head] = row;
      this._head = (this._head + 1) % this.capacity;
    }
    this.totalPushed++;
  }

  get(index) {
    if (index < 0 || index >= this._size) return null;
    return this._buf[(this._head + index) % this.capacity];
  }

  clear() {
    if (this._size === 0) return;
    this._buf = new Array(this.capacity);
    this._head = 0;
    this._size = 0;
    this.clearCount++;
  }

  toArray() {
    const out = new Array(this._size);
    for (let i = 0; i < this._size; i++) {
      out[i] = this._buf[(this._head + i) % this.capacity];
    }
    return out;
  }
}

function createScreenBuffer(cols, rows) {
  const grid = new Array(rows);
  for (let r = 0; r < rows; r++) {
    grid[r] = makeBlankRow(cols);
  }
  return {
    grid,
    rowStamps: new Uint32Array(rows),
    cursorRow: 0,
    cursorCol: 0,
    wrapPending: false,
    scrollTop: 0,
    scrollBottom: rows - 1,
    saved: null,
  };
}

function repairWideBoundary(row, col) {
  if (!row || col < 0 || col >= row.length) return;
  const cell = row[col];
  if (!cell) return;
  if (cell.width === 0 && col > 0) {
    row[col - 1] = makeBlankCell(row[col - 1]?.bg || "");
    row[col] = makeBlankCell(cell.bg || "");
  } else if (cell.width === 2 && col + 1 < row.length) {
    row[col + 1] = makeBlankCell(row[col + 1]?.bg || "");
    row[col] = makeBlankCell(cell.bg || "");
  }
}

export function rowToPlainText(row) {
  if (!row) return "";
  let end = row.length;
  while (end > 0) {
    const c = row[end - 1];
    if (c && c.width === 1 && c.ch === " ") {
      end--;
    } else {
      break;
    }
  }
  let out = "";
  for (let i = 0; i < end; i++) {
    const c = row[i];
    if (!c || c.width === 0) continue;
    out += c.ch;
  }
  return out;
}

/**
 * Groups consecutive cells on a row with identical style into runs,
 * separating the active cursor cell when present.
 */
export function buildRowRuns(row, cursorCol = -1) {
  if (!row || row.length === 0) return [];

  // Trim trailing default-styled empty spaces past the cursor column.
  let limit = row.length;
  while (limit > 0) {
    const idx = limit - 1;
    if (idx === cursorCol) break;
    const c = row[idx];
    if (c && c.width === 1 && c.ch === " " && !hasVisibleEmptyStyle(c)) {
      limit--;
    } else {
      break;
    }
  }

  // If cursor sits on the continuation half of a wide char, anchor it to the lead cell.
  let effectiveCursor = cursorCol;
  if (effectiveCursor > 0 && effectiveCursor < row.length && row[effectiveCursor]?.width === 0) {
    effectiveCursor -= 1;
  }

  const runs = [];
  for (let i = 0; i < limit; i++) {
    const cell = row[i];
    if (!cell || cell.width === 0) continue;
    const isCursor = i === effectiveCursor;
    const prev = runs[runs.length - 1];
    if (prev && !prev.isCursor && !isCursor && sameCellStyle(prev.style, cell)) {
      prev.text += cell.ch;
    } else {
      runs.push({
        text: cell.ch,
        style: cell,
        isCursor,
      });
    }
  }
  return runs;
}

function buildStyleAttrHtml(style) {
  const css = styleToCss(style);
  return css ? ` style="${css}"` : "";
}

function renderRowHtml(row, cursorCol = -1, focused = true) {
  const runs = buildRowRuns(row, cursorCol);
  if (runs.length === 0) {
    return `<div class="terminal-line vt-line">\u200b</div>`;
  }
  let inner = "";
  for (let i = 0; i < runs.length; i++) {
    const run = runs[i];
    const escaped = escapeHtml(run.text);
    if (run.isCursor) {
      const cls = focused ? "vt-cursor vt-cursor-focused" : "vt-cursor vt-cursor-unfocused";
      inner += `<span class="${cls}"${buildStyleAttrHtml(run.style)}>${escaped}</span>`;
    } else {
      const attr = buildStyleAttrHtml(run.style);
      if (attr) {
        inner += `<span${attr}>${escaped}</span>`;
      } else {
        inner += escaped;
      }
    }
  }
  return `<div class="terminal-line vt-line">${inner}</div>`;
}

function buildLineDomElement(doc, row, cursorCol = -1, focused = true) {
  const div = doc.createElement("div");
  div.className = "terminal-line vt-line";
  const runs = buildRowRuns(row, cursorCol);
  if (runs.length === 0) {
    div.textContent = "\u200b";
    return div;
  }
  for (let i = 0; i < runs.length; i++) {
    const run = runs[i];
    const st = run.style;
    const hasStyling =
      run.isCursor ||
      st.fg ||
      st.bg ||
      st.bold ||
      st.dim ||
      st.italic ||
      st.underline ||
      st.inverse ||
      st.hidden ||
      st.strikethrough;

    if (!hasStyling) {
      div.append(doc.createTextNode(run.text));
      continue;
    }

    const span = doc.createElement("span");
    const classes = [];
    if (run.isCursor) {
      classes.push("vt-cursor", focused ? "vt-cursor-focused" : "vt-cursor-unfocused");
    }
    if (st.bold) classes.push("vt-bold");
    if (st.dim) classes.push("vt-dim");
    if (st.italic) classes.push("vt-italic");
    if (st.underline && st.strikethrough) {
      classes.push("vt-underline-strike");
    } else if (st.underline) {
      classes.push("vt-underline");
    } else if (st.strikethrough) {
      classes.push("vt-strike");
    }
    if (st.hidden) classes.push("vt-hidden");
    if (classes.length > 0) {
      span.className = classes.join(" ");
    }

    // Use CSSOM properties rather than setAttribute("style", ...) so strict
    // CSP (default-src 'self' without 'unsafe-inline') never strips ANSI colors.
    if (!run.isCursor || !focused) {
      const fg = st.inverse ? (st.bg || "#0d1117") : st.fg;
      const bg = st.inverse ? (st.fg || "#e6edf3") : st.bg;
      if (fg && !st.hidden) span.style.color = fg;
      if (bg) span.style.backgroundColor = bg;
    }

    span.textContent = run.text;
    div.append(span);
  }
  return div;
}

const PARSER_GROUND = 0;
const PARSER_ESC = 1;
const PARSER_ESC_INTERMEDIATE = 2;
const PARSER_CSI = 3;
const PARSER_OSC = 4;
const PARSER_OSC_ESC = 5;
const PARSER_STRING_IGNORE = 6;
const PARSER_STRING_IGNORE_ESC = 7;

const MAX_CSI_LEN = 256;
const MAX_OSC_LEN = 4096;
const MAX_IGNORE_LEN = 16384;

export class VT100Terminal {
  constructor(options = {}) {
    this.cols = Math.max(2, Math.min(500, Math.trunc(Number(options.cols) || 100)));
    this.rows = Math.max(1, Math.min(200, Math.trunc(Number(options.rows) || 30)));
    this.maxScrollback = Math.max(0, Math.trunc(options.maxScrollback ?? 2000));

    this.onTitleChange = typeof options.onTitleChange === "function" ? options.onTitleChange : null;
    this.onResponse = typeof options.onResponse === "function" ? options.onResponse : null;
    this.onBell = typeof options.onBell === "function" ? options.onBell : null;

    this.scrollback = new ScrollbackRing(this.maxScrollback);
    this.primary = createScreenBuffer(this.cols, this.rows);
    this.alternate = createScreenBuffer(this.cols, this.rows);
    this.isAltScreen = false;

    this.style = cloneStyle(DEFAULT_STYLE);
    this.title = "";

    // Terminal modes.
    this.autoWrap = true;
    this.originMode = false;
    this.cursorVisible = true;
    this.applicationCursorKeys = false;
    this.bracketedPaste = false;
    this.newLineMode = false;
    this.mouseTrackingMode = 0;

    // Charset state (G0/G1).
    this.charsetG0 = "B";
    this.charsetG1 = "B";
    this.useG1 = false;

    // Custom tab stops (default every 8 columns).
    this.tabStops = new Set();
    this._initDefaultTabStops();

    // Streaming parser state.
    this._parserState = PARSER_GROUND;
    this._escIntermediate = "";
    this._csiBuf = "";
    this._oscBuf = "";
    this._ignoreLen = 0;
    this._highSurrogate = "";
    this._lastPrintedChar = "";

    // Incremental stamp counter for fast DOM updates.
    this._stampSeq = 1;
    this._markAllRowsDirty();
  }

  get buffer() {
    return this.isAltScreen ? this.alternate : this.primary;
  }

  get cursorRow() {
    return this.buffer.cursorRow;
  }

  get cursorCol() {
    return this.buffer.cursorCol;
  }

  get grid() {
    return this.buffer.grid;
  }

  _initDefaultTabStops() {
    this.tabStops.clear();
    for (let c = 8; c < this.cols; c += 8) {
      this.tabStops.add(c);
    }
  }

  _nextStamp() {
    this._stampSeq = (this._stampSeq + 1) >>> 0;
    if (this._stampSeq === 0) this._stampSeq = 1;
    return this._stampSeq;
  }

  _markRowDirty(rowIdx, buf = this.buffer) {
    if (rowIdx >= 0 && rowIdx < buf.rowStamps.length) {
      buf.rowStamps[rowIdx] = this._nextStamp();
    }
  }

  _markAllRowsDirty(buf = this.buffer) {
    const stamp = this._nextStamp();
    buf.rowStamps.fill(stamp);
  }

  reset() {
    this.scrollback.clear();
    this.primary = createScreenBuffer(this.cols, this.rows);
    this.alternate = createScreenBuffer(this.cols, this.rows);
    this.isAltScreen = false;
    this.style = cloneStyle(DEFAULT_STYLE);
    this.title = "";
    this.autoWrap = true;
    this.originMode = false;
    this.cursorVisible = true;
    this.applicationCursorKeys = false;
    this.bracketedPaste = false;
    this.newLineMode = false;
    this.mouseTrackingMode = 0;
    this.charsetG0 = "B";
    this.charsetG1 = "B";
    this.useG1 = false;
    this._parserState = PARSER_GROUND;
    this._escIntermediate = "";
    this._csiBuf = "";
    this._oscBuf = "";
    this._ignoreLen = 0;
    this._highSurrogate = "";
    this._lastPrintedChar = "";
    this._initDefaultTabStops();
    this._markAllRowsDirty(this.primary);
    this._markAllRowsDirty(this.alternate);
  }

  clearScreenAndScrollback() {
    if (!this.isAltScreen) {
      this.scrollback.clear();
    }
    const buf = this.buffer;
    for (let r = 0; r < this.rows; r++) {
      buf.grid[r] = makeBlankRow(this.cols);
    }
    buf.cursorRow = 0;
    buf.cursorCol = 0;
    buf.wrapPending = false;
    this._markAllRowsDirty(buf);
  }

  resize(newCols, newRows) {
    const cols = Math.max(2, Math.min(500, Math.trunc(Number(newCols) || this.cols)));
    const rows = Math.max(1, Math.min(200, Math.trunc(Number(newRows) || this.rows)));
    if (cols === this.cols && rows === this.rows) return;

    this._resizeBuffer(this.primary, cols, rows, true);
    this._resizeBuffer(this.alternate, cols, rows, false);

    this.cols = cols;
    this.rows = rows;
    this._initDefaultTabStops();
  }

  _resizeBuffer(buf, newCols, newRows, pushOverflowToScrollback) {
    const oldRows = buf.grid.length;

    // 1. Adjust row widths cleanly, repairing split wide characters on truncation.
    for (let r = 0; r < oldRows; r++) {
      const row = buf.grid[r];
      if (row.length < newCols) {
        const extra = newCols - row.length;
        for (let i = 0; i < extra; i++) row.push(makeBlankCell());
      } else if (row.length > newCols) {
        row.length = newCols;
        const last = row[newCols - 1];
        if (last && last.width === 2) {
          row[newCols - 1] = makeBlankCell(last.bg || "");
        }
      }
    }

    // 2. Adjust row count while preserving visible lines & cursor visibility.
    if (newRows > oldRows) {
      for (let i = oldRows; i < newRows; i++) {
        buf.grid.push(makeBlankRow(newCols));
      }
    } else if (newRows < oldRows) {
      const overflow = buf.cursorRow - (newRows - 1);
      if (overflow > 0) {
        const toEvict = Math.min(overflow, oldRows - newRows);
        for (let i = 0; i < toEvict; i++) {
          const evicted = buf.grid.shift();
          if (pushOverflowToScrollback && evicted) {
            this.scrollback.push(evicted);
          }
        }
        buf.cursorRow -= toEvict;
      }
      if (buf.grid.length > newRows) {
        buf.grid.length = newRows;
      }
    }

    buf.rowStamps = new Uint32Array(newRows);
    buf.scrollTop = 0;
    buf.scrollBottom = newRows - 1;
    buf.cursorRow = Math.max(0, Math.min(newRows - 1, buf.cursorRow));
    buf.cursorCol = Math.max(0, Math.min(newCols - 1, buf.cursorCol));
    buf.wrapPending = false;
    if (buf.saved) {
      buf.saved.row = Math.max(0, Math.min(newRows - 1, buf.saved.row));
      buf.saved.col = Math.max(0, Math.min(newCols - 1, buf.saved.col));
      buf.saved.wrapPending = false;
    }
    this._markAllRowsDirty(buf);
  }

  write(data) {
    if (data == null) return;
    let str = String(data);
    if (!str) return;

    if (this._highSurrogate) {
      str = this._highSurrogate + str;
      this._highSurrogate = "";
    }

    const len = str.length;
    for (let i = 0; i < len; i++) {
      const code = str.charCodeAt(i);

      // Handle UTF-16 surrogate pairs cleanly across chunk boundaries.
      if (code >= 0xd800 && code <= 0xdbff) {
        if (i + 1 >= len) {
          this._highSurrogate = str[i];
          break;
        }
        const nextCode = str.charCodeAt(i + 1);
        if (nextCode >= 0xdc00 && nextCode <= 0xdfff) {
          const ch = str.slice(i, i + 2);
          const cp = ch.codePointAt(0);
          i++;
          this._processCodePoint(ch, cp);
          continue;
        }
      }

      this._processCodePoint(str[i], code);
    }
  }

  _processCodePoint(ch, cp) {
    switch (this._parserState) {
      case PARSER_GROUND:
        this._handleGround(ch, cp);
        break;
      case PARSER_ESC:
        this._handleEsc(ch, cp);
        break;
      case PARSER_ESC_INTERMEDIATE:
        this._handleEscIntermediate(ch, cp);
        break;
      case PARSER_CSI:
        this._handleCsi(ch, cp);
        break;
      case PARSER_OSC:
        this._handleOsc(ch, cp);
        break;
      case PARSER_OSC_ESC:
        if (ch === "\\") {
          this._dispatchOsc(this._oscBuf);
          this._oscBuf = "";
          this._parserState = PARSER_GROUND;
        } else {
          // Malformed ESC inside OSC: close OSC and process new ESC byte.
          this._oscBuf = "";
          this._parserState = PARSER_ESC;
          this._handleEsc(ch, cp);
        }
        break;
      case PARSER_STRING_IGNORE:
        if (cp === 0x1b) {
          this._parserState = PARSER_STRING_IGNORE_ESC;
        } else if (cp === 0x07 || cp === 0x18 || cp === 0x1a) {
          this._ignoreLen = 0;
          this._parserState = PARSER_GROUND;
        } else {
          this._ignoreLen++;
          if (this._ignoreLen > MAX_IGNORE_LEN) {
            this._ignoreLen = 0;
            this._parserState = PARSER_GROUND;
          }
        }
        break;
      case PARSER_STRING_IGNORE_ESC:
        if (ch === "\\") {
          this._ignoreLen = 0;
          this._parserState = PARSER_GROUND;
        } else if (cp === 0x1b) {
          // Stay in escape wait.
        } else {
          this._parserState = PARSER_STRING_IGNORE;
        }
        break;
      default:
        this._parserState = PARSER_GROUND;
        break;
    }
  }

  _handleGround(ch, cp) {
    if (cp === 0x1b) {
      this._parserState = PARSER_ESC;
      return;
    }
    if (cp < 0x20 || cp === 0x7f) {
      this._handleC0(cp);
      return;
    }
    this._putChar(ch, cp);
  }

  _handleC0(cp) {
    const buf = this.buffer;
    switch (cp) {
      case 0x07: // BEL
        this.onBell?.();
        break;
      case 0x08: // BS
        buf.wrapPending = false;
        if (buf.cursorCol > 0) {
          buf.cursorCol--;
        }
        break;
      case 0x09: // HT (Tab)
        this._tabForward(1);
        break;
      case 0x0a: // LF
      case 0x0b: // VT
      case 0x0c: // FF
        this._lineFeed();
        if (this.newLineMode) {
          buf.cursorCol = 0;
        }
        break;
      case 0x0d: // CR
        buf.cursorCol = 0;
        buf.wrapPending = false;
        break;
      case 0x0e: // SO (shift out to G1)
        this.useG1 = true;
        break;
      case 0x0f: // SI (shift in to G0)
        this.useG1 = false;
        break;
      default:
        break;
    }
  }

  _handleEsc(ch, cp) {
    if (cp === 0x1b) return;
    if (cp === 0x18 || cp === 0x1a) {
      this._parserState = PARSER_GROUND;
      return;
    }

    switch (ch) {
      case "[":
        this._csiBuf = "";
        this._parserState = PARSER_CSI;
        return;
      case "]":
        this._oscBuf = "";
        this._parserState = PARSER_OSC;
        return;
      case "P": // DCS
      case "_": // APC
      case "^": // PM
      case "X": // SOS
        this._ignoreLen = 0;
        this._parserState = PARSER_STRING_IGNORE;
        return;
      case "(":
      case ")":
      case "*":
      case "+":
      case "-":
      case ".":
      case "/":
      case "#":
      case "%":
      case " ":
        this._escIntermediate = ch;
        this._parserState = PARSER_ESC_INTERMEDIATE;
        return;
      case "7": // DECSC
        this._saveCursor();
        this._parserState = PARSER_GROUND;
        return;
      case "8": // DECRC
        this._restoreCursor();
        this._parserState = PARSER_GROUND;
        return;
      case "D": // IND
        this._lineFeed();
        this._parserState = PARSER_GROUND;
        return;
      case "M": // RI
        this._reverseIndex();
        this._parserState = PARSER_GROUND;
        return;
      case "E": // NEL
        this.buffer.cursorCol = 0;
        this._lineFeed();
        this._parserState = PARSER_GROUND;
        return;
      case "H": // HTS
        this.tabStops.add(this.buffer.cursorCol);
        this._parserState = PARSER_GROUND;
        return;
      case "c": // RIS
        this.reset();
        return;
      case "=": // DECKPAM
      case ">": // DECKPNM
      case "\\": // ST
      default:
        this._parserState = PARSER_GROUND;
        return;
    }
  }

  _handleEscIntermediate(ch, cp) {
    if (cp >= 0x20 && cp <= 0x2f) {
      // Additional intermediate bytes.
      if (this._escIntermediate.length < 8) {
        this._escIntermediate += ch;
      }
      return;
    }
    if (this._escIntermediate === "(") {
      this.charsetG0 = ch;
    } else if (this._escIntermediate === ")") {
      this.charsetG1 = ch;
    }
    this._escIntermediate = "";
    this._parserState = PARSER_GROUND;
  }

  _handleCsi(ch, cp) {
    if (cp === 0x1b) {
      this._csiBuf = "";
      this._parserState = PARSER_ESC;
      return;
    }
    if (cp === 0x18 || cp === 0x1a) {
      this._csiBuf = "";
      this._parserState = PARSER_GROUND;
      return;
    }
    // Execute embedded C0 controls inside CSI as VT100 allows.
    if (cp < 0x20) {
      this._handleC0(cp);
      return;
    }
    if (cp >= 0x40 && cp <= 0x7e) {
      const seq = this._csiBuf;
      this._csiBuf = "";
      this._parserState = PARSER_GROUND;
      this._dispatchCsi(seq, ch);
      return;
    }
    if (this._csiBuf.length < MAX_CSI_LEN) {
      this._csiBuf += ch;
    } else {
      this._csiBuf = "";
      this._parserState = PARSER_GROUND;
    }
  }

  _handleOsc(ch, cp) {
    if (cp === 0x07) {
      this._dispatchOsc(this._oscBuf);
      this._oscBuf = "";
      this._parserState = PARSER_GROUND;
      return;
    }
    if (cp === 0x1b) {
      this._parserState = PARSER_OSC_ESC;
      return;
    }
    if (cp === 0x18 || cp === 0x1a) {
      this._oscBuf = "";
      this._parserState = PARSER_GROUND;
      return;
    }
    if (this._oscBuf.length < MAX_OSC_LEN) {
      this._oscBuf += ch;
    }
  }

  _dispatchOsc(raw) {
    const sep = raw.indexOf(";");
    if (sep === -1) return;
    const code = raw.slice(0, sep);
    const payload = raw.slice(sep + 1);
    if (code === "0" || code === "2") {
      const clean = payload.trim();
      if (clean !== this.title) {
        this.title = clean;
        this.onTitleChange?.(clean);
      }
    }
  }

  _dispatchCsi(rawParams, finalByte) {
    // Parse optional private prefix (?, >, <, =), parameter bytes, and intermediate bytes (0x20..0x2F).
    let prefix = "";
    let idx = 0;
    if (rawParams.length > 0 && "?>=<".includes(rawParams[0])) {
      prefix = rawParams[0];
      idx = 1;
    }
    let intermediate = "";
    let endParam = rawParams.length;
    while (endParam > idx) {
      const c = rawParams.charCodeAt(endParam - 1);
      if (c >= 0x20 && c <= 0x2f) {
        intermediate = rawParams[endParam - 1] + intermediate;
        endParam--;
      } else {
        break;
      }
    }
    const paramStr = rawParams.slice(idx, endParam);

    // Handle DEC private modes (?...) first.
    if (prefix === "?") {
      if (finalByte === "h" || finalByte === "l") {
        this._setPrivateModes(paramStr, finalByte === "h");
      }
      return;
    }
    // Ignore secondary/tertiary DA or Kitty/ConPTY prefixed extensions cleanly.
    if (prefix !== "" || intermediate !== "") {
      return;
    }

    const numParam = (pos, fallback) => {
      if (!paramStr) return fallback;
      const parts = paramStr.split(";");
      const raw = parts[pos];
      if (raw === undefined || raw === "") return fallback;
      const n = Number.parseInt(raw, 10);
      return Number.isNaN(n) ? fallback : n;
    };
    const countParam = (pos = 0) => {
      const n = numParam(pos, 1);
      return n <= 0 ? 1 : n;
    };

    const buf = this.buffer;

    switch (finalByte) {
      case "m": // SGR
        this.style = applySgrParams(this.style, paramStr);
        break;

      case "A": { // CUU - Cursor Up
        const n = countParam(0);
        const minRow = buf.cursorRow >= buf.scrollTop ? buf.scrollTop : 0;
        buf.cursorRow = Math.max(minRow, buf.cursorRow - n);
        buf.wrapPending = false;
        break;
      }
      case "B": { // CUD - Cursor Down
        const n = countParam(0);
        const maxRow = buf.cursorRow <= buf.scrollBottom ? buf.scrollBottom : this.rows - 1;
        buf.cursorRow = Math.min(maxRow, buf.cursorRow + n);
        buf.wrapPending = false;
        break;
      }
      case "C": { // CUF - Cursor Forward
        const n = countParam(0);
        buf.cursorCol = Math.min(this.cols - 1, buf.cursorCol + n);
        buf.wrapPending = false;
        break;
      }
      case "D": { // CUB - Cursor Backward
        const n = countParam(0);
        buf.cursorCol = Math.max(0, buf.cursorCol - n);
        buf.wrapPending = false;
        break;
      }
      case "E": { // CNL - Cursor Next Line
        const n = countParam(0);
        const maxRow = buf.cursorRow <= buf.scrollBottom ? buf.scrollBottom : this.rows - 1;
        buf.cursorRow = Math.min(maxRow, buf.cursorRow + n);
        buf.cursorCol = 0;
        buf.wrapPending = false;
        break;
      }
      case "F": { // CPL - Cursor Previous Line
        const n = countParam(0);
        const minRow = buf.cursorRow >= buf.scrollTop ? buf.scrollTop : 0;
        buf.cursorRow = Math.max(minRow, buf.cursorRow - n);
        buf.cursorCol = 0;
        buf.wrapPending = false;
        break;
      }
      case "G": // CHA - Cursor Character Absolute
      case "`": { // HPA
        const col = countParam(0) - 1;
        buf.cursorCol = Math.max(0, Math.min(this.cols - 1, col));
        buf.wrapPending = false;
        break;
      }
      case "d": { // VPA - Vertical Position Absolute
        const base = this.originMode ? buf.scrollTop : 0;
        const maxRow = this.originMode ? buf.scrollBottom : this.rows - 1;
        const row = base + countParam(0) - 1;
        buf.cursorRow = Math.max(base, Math.min(maxRow, row));
        buf.wrapPending = false;
        break;
      }
      case "H": // CUP - Cursor Position
      case "f": { // HVP
        const base = this.originMode ? buf.scrollTop : 0;
        const maxRow = this.originMode ? buf.scrollBottom : this.rows - 1;
        const row = base + countParam(0) - 1;
        const col = countParam(1) - 1;
        buf.cursorRow = Math.max(base, Math.min(maxRow, row));
        buf.cursorCol = Math.max(0, Math.min(this.cols - 1, col));
        buf.wrapPending = false;
        break;
      }
      case "I": // CHT - Cursor Forward Tabulation
        this._tabForward(countParam(0));
        break;
      case "Z": // CBT - Cursor Backward Tabulation
        this._tabBackward(countParam(0));
        break;
      case "J": // ED - Erase in Display
        this._eraseDisplay(numParam(0, 0));
        break;
      case "K": // EL - Erase in Line
        this._eraseLine(numParam(0, 0));
        break;
      case "X": // ECH - Erase Characters
        this._eraseChars(countParam(0));
        break;
      case "@": // ICH - Insert Blank Characters
        this._insertChars(countParam(0));
        break;
      case "P": // DCH - Delete Characters
        this._deleteChars(countParam(0));
        break;
      case "L": // IL - Insert Lines
        this._insertLines(countParam(0));
        break;
      case "M": // DL - Delete Lines
        this._deleteLines(countParam(0));
        break;
      case "S": // SU - Scroll Up
        this._scrollUp(countParam(0));
        break;
      case "T": // SD - Scroll Down
        this._scrollDown(countParam(0));
        break;
      case "r": { // DECSTBM - Set Top and Bottom Margins
        const top = Math.max(1, numParam(0, 1)) - 1;
        const bottom = Math.min(this.rows, numParam(1, this.rows)) - 1;
        if (top >= 0 && bottom < this.rows && top < bottom) {
          buf.scrollTop = top;
          buf.scrollBottom = bottom;
        } else {
          buf.scrollTop = 0;
          buf.scrollBottom = this.rows - 1;
        }
        buf.cursorRow = this.originMode ? buf.scrollTop : 0;
        buf.cursorCol = 0;
        buf.wrapPending = false;
        break;
      }
      case "s": // SCOSC - Save Cursor Position
        if (!paramStr) this._saveCursor();
        break;
      case "u": // SCORC - Restore Cursor Position
        if (!paramStr) this._restoreCursor();
        break;
      case "b": { // REP - Repeat Preceding Graphic Character
        if (this._lastPrintedChar) {
          const n = Math.min(this.cols * this.rows, countParam(0));
          const cp = this._lastPrintedChar.codePointAt(0);
          for (let i = 0; i < n; i++) {
            this._putChar(this._lastPrintedChar, cp);
          }
        }
        break;
      }
      case "g": { // TBC - Tab Clear
        const mode = numParam(0, 0);
        if (mode === 0) this.tabStops.delete(buf.cursorCol);
        else if (mode === 3) this.tabStops.clear();
        break;
      }
      case "h": // SM - Set Mode
      case "l": { // RM - Reset Mode
        const enable = finalByte === "h";
        const parts = paramStr ? paramStr.split(";") : [];
        for (const p of parts) {
          const m = Number.parseInt(p, 10);
          if (m === 20) this.newLineMode = enable;
        }
        break;
      }
      case "n": { // DSR - Device Status Report
        const code = numParam(0, 0);
        if (code === 6) {
          const reportRow = (this.originMode ? buf.cursorRow - buf.scrollTop : buf.cursorRow) + 1;
          const reportCol = buf.cursorCol + 1;
          this.onResponse?.(`\x1b[${reportRow};${reportCol}R`);
        } else if (code === 5) {
          this.onResponse?.("\x1b[0n");
        }
        break;
      }
      case "c": { // DA1 - Primary Device Attributes
        if (!paramStr || numParam(0, 0) === 0) {
          this.onResponse?.("\x1b[?62;c");
        }
        break;
      }
      default:
        break;
    }
  }

  _setPrivateModes(paramStr, enable) {
    if (!paramStr) return;
    const modes = paramStr.split(";");
    for (let i = 0; i < modes.length; i++) {
      const mode = Number.parseInt(modes[i], 10);
      if (Number.isNaN(mode)) continue;
      switch (mode) {
        case 1: // DECCKM - Application Cursor Keys
          this.applicationCursorKeys = enable;
          break;
        case 6: { // DECOM - Origin Mode
          this.originMode = enable;
          const buf = this.buffer;
          buf.cursorRow = enable ? buf.scrollTop : 0;
          buf.cursorCol = 0;
          buf.wrapPending = false;
          break;
        }
        case 7: // DECAWM - Auto-Wrap Mode
          this.autoWrap = enable;
          break;
        case 25: // DECTCEM - Show/Hide Cursor
          this.cursorVisible = enable;
          break;
        case 47: // Alternate screen buffer (legacy)
          this._switchAltScreen(enable, { saveCursor: false, clearAlt: false });
          break;
        case 1047: // Alternate screen buffer (clear alt on leave/enter)
          this._switchAltScreen(enable, { saveCursor: false, clearAlt: true });
          break;
        case 1048: // Save/Restore cursor
          if (enable) this._saveCursor();
          else this._restoreCursor();
          break;
        case 1049: // Save cursor + switch to cleared alt screen / restore on exit
          this._switchAltScreen(enable, { saveCursor: true, clearAlt: true });
          break;
        case 2004: // Bracketed paste mode
          this.bracketedPaste = enable;
          break;
        case 1000:
        case 1002:
        case 1003:
        case 1006:
          this.mouseTrackingMode = enable ? mode : 0;
          break;
        default:
          break;
      }
    }
  }

  _switchAltScreen(enable, { saveCursor, clearAlt }) {
    if (enable) {
      if (saveCursor) this._saveCursor(this.primary);
      if (!this.isAltScreen) {
        this.isAltScreen = true;
      }
      if (clearAlt) {
        for (let r = 0; r < this.rows; r++) {
          this.alternate.grid[r] = makeBlankRow(this.cols);
        }
        this.alternate.cursorRow = 0;
        this.alternate.cursorCol = 0;
        this.alternate.wrapPending = false;
        this.alternate.scrollTop = 0;
        this.alternate.scrollBottom = this.rows - 1;
        this._markAllRowsDirty(this.alternate);
      }
    } else {
      if (this.isAltScreen) {
        if (clearAlt) {
          for (let r = 0; r < this.rows; r++) {
            this.alternate.grid[r] = makeBlankRow(this.cols);
          }
          this._markAllRowsDirty(this.alternate);
        }
        this.isAltScreen = false;
      }
      if (saveCursor) this._restoreCursor(this.primary);
      this._markAllRowsDirty(this.primary);
    }
  }

  _saveCursor(buf = this.buffer) {
    buf.saved = {
      row: buf.cursorRow,
      col: buf.cursorCol,
      wrapPending: buf.wrapPending,
      style: cloneStyle(this.style),
      originMode: this.originMode,
      charsetG0: this.charsetG0,
      charsetG1: this.charsetG1,
      useG1: this.useG1,
    };
  }

  _restoreCursor(buf = this.buffer) {
    if (!buf.saved) return;
    buf.cursorRow = Math.max(0, Math.min(this.rows - 1, buf.saved.row));
    buf.cursorCol = Math.max(0, Math.min(this.cols - 1, buf.saved.col));
    buf.wrapPending = Boolean(buf.saved.wrapPending);
    this.style = cloneStyle(buf.saved.style);
    this.originMode = Boolean(buf.saved.originMode);
    this.charsetG0 = buf.saved.charsetG0 || "B";
    this.charsetG1 = buf.saved.charsetG1 || "B";
    this.useG1 = Boolean(buf.saved.useG1);
  }

  _putChar(rawCh, cp) {
    const width = charDisplayWidth(cp);
    if (width === 0) return;

    let ch = rawCh;
    const activeCharset = this.useG1 ? this.charsetG1 : this.charsetG0;
    if (activeCharset === "0" && Object.prototype.hasOwnProperty.call(DEC_SPECIAL_GRAPHICS, ch)) {
      ch = DEC_SPECIAL_GRAPHICS[ch];
    }

    this._lastPrintedChar = ch;
    const buf = this.buffer;

    if (buf.wrapPending) {
      buf.wrapPending = false;
      if (this.autoWrap) {
        buf.cursorCol = 0;
        this._lineFeed();
      }
    }

    // Wide character at the final column cannot fit without wrapping.
    if (width === 2 && buf.cursorCol === this.cols - 1) {
      if (this.autoWrap && this.cols >= 2) {
        const prevRow = buf.grid[buf.cursorRow];
        repairWideBoundary(prevRow, this.cols - 1);
        prevRow[this.cols - 1] = makeBlankCell(this.style.bg);
        this._markRowDirty(buf.cursorRow, buf);
        buf.cursorCol = 0;
        this._lineFeed();
      } else {
        return;
      }
    }

    const row = buf.grid[buf.cursorRow];
    const col = buf.cursorCol;

    // Repair any wide characters overlapped by this write.
    repairWideBoundary(row, col);
    if (width === 2 && col + 1 < this.cols) {
      repairWideBoundary(row, col + 1);
    }

    row[col] = makeCell(ch, width, this.style);
    if (width === 2 && col + 1 < this.cols) {
      row[col + 1] = makeCell("", 0, this.style);
    }
    this._markRowDirty(buf.cursorRow, buf);

    const nextCol = col + width;
    if (nextCol >= this.cols) {
      buf.cursorCol = this.cols - 1;
      if (this.autoWrap) {
        buf.wrapPending = true;
      }
    } else {
      buf.cursorCol = nextCol;
    }
  }

  _lineFeed() {
    const buf = this.buffer;
    buf.wrapPending = false;
    if (buf.cursorRow === buf.scrollBottom) {
      this._scrollUp(1);
    } else if (buf.cursorRow < this.rows - 1) {
      buf.cursorRow++;
    }
  }

  _reverseIndex() {
    const buf = this.buffer;
    buf.wrapPending = false;
    if (buf.cursorRow === buf.scrollTop) {
      this._scrollDown(1);
    } else if (buf.cursorRow > 0) {
      buf.cursorRow--;
    }
  }

  _scrollUp(lines = 1) {
    const buf = this.buffer;
    const top = buf.scrollTop;
    const bottom = buf.scrollBottom;
    const regionHeight = bottom - top + 1;
    const count = Math.min(Math.max(1, lines), regionHeight);
    const pushToScrollback = !this.isAltScreen && top === 0 && bottom === this.rows - 1;
    const bceBg = this.style.bg;

    for (let i = 0; i < count; i++) {
      const removed = buf.grid.splice(top, 1)[0];
      if (pushToScrollback && removed) {
        this.scrollback.push(removed);
      }
      buf.grid.splice(bottom, 0, makeBlankRow(this.cols, bceBg));
    }
    for (let r = top; r <= bottom; r++) {
      this._markRowDirty(r, buf);
    }
  }

  _scrollDown(lines = 1) {
    const buf = this.buffer;
    const top = buf.scrollTop;
    const bottom = buf.scrollBottom;
    const regionHeight = bottom - top + 1;
    const count = Math.min(Math.max(1, lines), regionHeight);
    const bceBg = this.style.bg;

    for (let i = 0; i < count; i++) {
      buf.grid.splice(bottom, 1);
      buf.grid.splice(top, 0, makeBlankRow(this.cols, bceBg));
    }
    for (let r = top; r <= bottom; r++) {
      this._markRowDirty(r, buf);
    }
  }

  _insertLines(lines = 1) {
    const buf = this.buffer;
    if (buf.cursorRow < buf.scrollTop || buf.cursorRow > buf.scrollBottom) return;
    const maxCount = buf.scrollBottom - buf.cursorRow + 1;
    const count = Math.min(Math.max(1, lines), maxCount);
    const bceBg = this.style.bg;
    buf.wrapPending = false;
    buf.cursorCol = 0;

    for (let i = 0; i < count; i++) {
      buf.grid.splice(buf.scrollBottom, 1);
      buf.grid.splice(buf.cursorRow, 0, makeBlankRow(this.cols, bceBg));
    }
    for (let r = buf.cursorRow; r <= buf.scrollBottom; r++) {
      this._markRowDirty(r, buf);
    }
  }

  _deleteLines(lines = 1) {
    const buf = this.buffer;
    if (buf.cursorRow < buf.scrollTop || buf.cursorRow > buf.scrollBottom) return;
    const maxCount = buf.scrollBottom - buf.cursorRow + 1;
    const count = Math.min(Math.max(1, lines), maxCount);
    const bceBg = this.style.bg;
    buf.wrapPending = false;
    buf.cursorCol = 0;

    for (let i = 0; i < count; i++) {
      buf.grid.splice(buf.cursorRow, 1);
      buf.grid.splice(buf.scrollBottom, 0, makeBlankRow(this.cols, bceBg));
    }
    for (let r = buf.cursorRow; r <= buf.scrollBottom; r++) {
      this._markRowDirty(r, buf);
    }
  }

  _insertChars(count = 1) {
    const buf = this.buffer;
    const row = buf.grid[buf.cursorRow];
    const col = buf.cursorCol;
    const n = Math.min(Math.max(1, count), this.cols - col);
    const bceBg = this.style.bg;
    buf.wrapPending = false;

    repairWideBoundary(row, col);
    const blanks = new Array(n);
    for (let i = 0; i < n; i++) blanks[i] = makeBlankCell(bceBg);
    row.splice(col, 0, ...blanks);
    row.length = this.cols;
    const last = row[this.cols - 1];
    if (last && last.width === 2) {
      row[this.cols - 1] = makeBlankCell(last.bg || "");
    }
    this._markRowDirty(buf.cursorRow, buf);
  }

  _deleteChars(count = 1) {
    const buf = this.buffer;
    const row = buf.grid[buf.cursorRow];
    const col = buf.cursorCol;
    const n = Math.min(Math.max(1, count), this.cols - col);
    const bceBg = this.style.bg;
    buf.wrapPending = false;

    repairWideBoundary(row, col);
    if (col + n < this.cols) {
      repairWideBoundary(row, col + n);
    }
    row.splice(col, n);
    for (let i = 0; i < n; i++) {
      row.push(makeBlankCell(bceBg));
    }
    this._markRowDirty(buf.cursorRow, buf);
  }

  _eraseChars(count = 1) {
    const buf = this.buffer;
    const row = buf.grid[buf.cursorRow];
    const col = buf.cursorCol;
    const end = Math.min(this.cols, col + Math.max(1, count));
    const bceBg = this.style.bg;
    buf.wrapPending = false;

    repairWideBoundary(row, col);
    if (end < this.cols) repairWideBoundary(row, end);
    for (let c = col; c < end; c++) {
      row[c] = makeBlankCell(bceBg);
    }
    this._markRowDirty(buf.cursorRow, buf);
  }

  _eraseLine(mode) {
    const buf = this.buffer;
    const row = buf.grid[buf.cursorRow];
    const bceBg = this.style.bg;
    buf.wrapPending = false;

    if (mode === 0) {
      repairWideBoundary(row, buf.cursorCol);
      for (let c = buf.cursorCol; c < this.cols; c++) {
        row[c] = makeBlankCell(bceBg);
      }
    } else if (mode === 1) {
      repairWideBoundary(row, buf.cursorCol);
      for (let c = 0; c <= buf.cursorCol; c++) {
        row[c] = makeBlankCell(bceBg);
      }
    } else if (mode === 2) {
      buf.grid[buf.cursorRow] = makeBlankRow(this.cols, bceBg);
    }
    this._markRowDirty(buf.cursorRow, buf);
  }

  _eraseDisplay(mode) {
    const buf = this.buffer;
    const bceBg = this.style.bg;
    buf.wrapPending = false;

    if (mode === 0) {
      this._eraseLine(0);
      for (let r = buf.cursorRow + 1; r < this.rows; r++) {
        buf.grid[r] = makeBlankRow(this.cols, bceBg);
        this._markRowDirty(r, buf);
      }
    } else if (mode === 1) {
      for (let r = 0; r < buf.cursorRow; r++) {
        buf.grid[r] = makeBlankRow(this.cols, bceBg);
        this._markRowDirty(r, buf);
      }
      this._eraseLine(1);
    } else if (mode === 2) {
      for (let r = 0; r < this.rows; r++) {
        buf.grid[r] = makeBlankRow(this.cols, bceBg);
      }
      this._markAllRowsDirty(buf);
    } else if (mode === 3) {
      if (!this.isAltScreen) {
        this.scrollback.clear();
      }
    }
  }

  _tabForward(count = 1) {
    const buf = this.buffer;
    buf.wrapPending = false;
    for (let step = 0; step < count; step++) {
      let next = this.cols - 1;
      for (let c = buf.cursorCol + 1; c < this.cols; c++) {
        if (this.tabStops.has(c)) {
          next = c;
          break;
        }
      }
      buf.cursorCol = next;
    }
  }

  _tabBackward(count = 1) {
    const buf = this.buffer;
    buf.wrapPending = false;
    for (let step = 0; step < count; step++) {
      let prev = 0;
      for (let c = buf.cursorCol - 1; c >= 0; c--) {
        if (this.tabStops.has(c)) {
          prev = c;
          break;
        }
      }
      buf.cursorCol = prev;
    }
  }

  getLineText(rowIndex) {
    return rowToPlainText(this.buffer.grid[rowIndex]);
  }

  getScreenLines() {
    const grid = this.buffer.grid;
    const out = new Array(grid.length);
    for (let r = 0; r < grid.length; r++) {
      out[r] = rowToPlainText(grid[r]);
    }
    return out;
  }

  getScrollbackLines() {
    const rows = this.scrollback.toArray();
    return rows.map(rowToPlainText);
  }

  getAllLines() {
    if (this.isAltScreen) return this.getScreenLines();
    return this.getScrollbackLines().concat(this.getScreenLines());
  }

  /**
   * Renders scrollback (on primary screen) + active screen grid as strictly
   * HTML-escaped markup with grouped styled spans and cursor indicator.
   */
  renderHtml({ focused = true, includeScrollback = true } = {}) {
    const parts = [];
    if (includeScrollback && !this.isAltScreen) {
      const sbLen = this.scrollback.length;
      for (let i = 0; i < sbLen; i++) {
        parts.push(renderRowHtml(this.scrollback.get(i), -1, false));
      }
    }
    const buf = this.buffer;
    for (let r = 0; r < this.rows; r++) {
      const cursorCol = this.cursorVisible && r === buf.cursorRow ? buf.cursorCol : -1;
      parts.push(renderRowHtml(buf.grid[r], cursorCol, focused));
    }
    return parts.join("");
  }

  /**
   * Incrementally syncs scrollback + active grid rows into a DOM container
   * using CSS classes and CSSOM style properties (100% CSP-safe, zero innerHTML).
   */
  renderToDom(container, { focused = true, includeScrollback = true } = {}) {
    if (!container || !container.ownerDocument) return;
    const doc = container.ownerDocument;
    const buf = this.buffer;

    let state = container._vtRenderState;
    if (!state || state.terminal !== this) {
      const sbWrap = doc.createElement("div");
      sbWrap.className = "vt-scrollback";
      const screenWrap = doc.createElement("div");
      screenWrap.className = "vt-screen";
      container.replaceChildren(sbWrap, screenWrap);
      state = {
        terminal: this,
        sbWrap,
        screenWrap,
        sbTotalPushed: -1,
        sbClearCount: -1,
        sbVisible: null,
        screenStamps: [],
        lastCursorRow: -1,
        lastCursorCol: -1,
        lastCursorVisible: false,
        lastFocused: null,
        lastAltScreen: null,
      };
      container._vtRenderState = state;
    }

    const showScrollback = Boolean(includeScrollback && !this.isAltScreen);
    if (!showScrollback) {
      if (state.sbVisible !== false) {
        state.sbWrap.replaceChildren();
        state.sbWrap.hidden = true;
        state.sbVisible = false;
        state.sbTotalPushed = -1;
        state.sbClearCount = -1;
      }
    } else {
      if (state.sbVisible !== true) {
        state.sbWrap.hidden = false;
        state.sbVisible = true;
      }
      const sbLen = this.scrollback.length;
      const needFullSbSync =
        state.sbTotalPushed === -1 ||
        state.sbClearCount !== this.scrollback.clearCount ||
        this.scrollback.totalPushed < state.sbTotalPushed ||
        this.scrollback.totalPushed - state.sbTotalPushed >= sbLen;

      if (needFullSbSync) {
        const frag = doc.createDocumentFragment();
        for (let i = 0; i < sbLen; i++) {
          frag.append(buildLineDomElement(doc, this.scrollback.get(i), -1, false));
        }
        state.sbWrap.replaceChildren(frag);
        state.sbTotalPushed = this.scrollback.totalPushed;
        state.sbClearCount = this.scrollback.clearCount;
      } else if (this.scrollback.totalPushed > state.sbTotalPushed) {
        const delta = this.scrollback.totalPushed - state.sbTotalPushed;
        const frag = doc.createDocumentFragment();
        for (let i = sbLen - delta; i < sbLen; i++) {
          frag.append(buildLineDomElement(doc, this.scrollback.get(i), -1, false));
        }
        state.sbWrap.append(frag);
        while (state.sbWrap.childNodes.length > this.scrollback.capacity) {
          state.sbWrap.firstChild.remove();
        }
        state.sbTotalPushed = this.scrollback.totalPushed;
      }
    }

    const altSwitched = state.lastAltScreen !== this.isAltScreen;
    const cursorChanged =
      state.lastCursorRow !== buf.cursorRow ||
      state.lastCursorCol !== buf.cursorCol ||
      state.lastCursorVisible !== this.cursorVisible ||
      state.lastFocused !== focused;

    // Resize screenWrap child count if rows changed.
    const screenWrap = state.screenWrap;
    while (screenWrap.childNodes.length > this.rows) {
      screenWrap.lastChild.remove();
      state.screenStamps.pop();
    }
    while (screenWrap.childNodes.length < this.rows) {
      const placeholder = doc.createElement("div");
      placeholder.className = "terminal-line vt-line";
      placeholder.textContent = "\u200b";
      screenWrap.append(placeholder);
      state.screenStamps.push(0);
    }

    for (let r = 0; r < this.rows; r++) {
      const needsCursorRedraw =
        cursorChanged && (r === buf.cursorRow || r === state.lastCursorRow);
      const stamp = buf.rowStamps[r];
      if (!altSwitched && !needsCursorRedraw && state.screenStamps[r] === stamp) {
        continue;
      }
      const cursorCol = this.cursorVisible && r === buf.cursorRow ? buf.cursorCol : -1;
      const nextNode = buildLineDomElement(doc, buf.grid[r], cursorCol, focused);
      screenWrap.replaceChild(nextNode, screenWrap.childNodes[r]);
      state.screenStamps[r] = stamp;
    }

    state.lastCursorRow = buf.cursorRow;
    state.lastCursorCol = buf.cursorCol;
    state.lastCursorVisible = this.cursorVisible;
    state.lastFocused = focused;
    state.lastAltScreen = this.isAltScreen;
  }
}
