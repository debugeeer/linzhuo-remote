import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  SNIPPET_STORAGE_KEY,
  addCustomSnippet,
  computeTerminalSize,
  createTabRegistry,
  encodeBracketedPaste,
  encodeTerminalKeyEvent,
  escapeHtml,
  formatSnippetInput,
  getBuiltinSnippets,
  loadCustomSnippets,
  parseAnsiSegments,
  removeCustomSnippet,
  renderAnsiToHtml,
  saveCustomSnippets,
  styleToCss,
} from "./web/terminal-panel.js";

const here = dirname(fileURLToPath(import.meta.url));

test("escapeHtml neutralizes HTML and attribute injection payloads", () => {
  const payload = `<script>alert("xss")</script><img src=x onerror='pwn&1'>`;
  const escaped = escapeHtml(payload);
  assert.equal(
    escaped,
    "&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;&lt;img src=x onerror=&#39;pwn&amp;1&#39;&gt;",
  );
  assert.ok(!escaped.includes("<script>"));
  assert.ok(!escaped.includes("<img"));
});

test("parseAnsiSegments parses SGR colors, bold/italic/underline, 256/RGB colors, and resets", () => {
  const input = "\x1b[1;32mOK\x1b[0m \x1b[38;5;208morange\x1b[39m \x1b[38;2;10;20;30mrgb\x1b[0m";
  const { segments, state } = parseAnsiSegments(input);

  assert.equal(segments.length, 5);
  assert.equal(segments[0].text, "OK");
  assert.equal(segments[0].style.bold, true);
  assert.equal(segments[0].style.fg, "#3fb950");

  assert.equal(segments[1].text, " ");
  assert.equal(segments[1].style.bold, false);
  assert.equal(segments[1].style.fg, "");

  assert.equal(segments[2].text, "orange");
  assert.match(segments[2].style.fg, /^rgb\(/);

  assert.equal(segments[4].text, "rgb");
  assert.equal(segments[4].style.fg, "rgb(10,20,30)");

  // Final state reset cleanly by trailing \x1b[0m
  assert.equal(state.fg, "");
  assert.equal(state.bold, false);
});

test("parseAnsiSegments strips OSC titles, emits clear-screen markers, and strictly escapes HTML", () => {
  const input = "\x1b]0;PowerShell\x07before\x1b[2J\x1b[1;31m<b>danger</b>\x1b[0m";
  const { segments } = parseAnsiSegments(input);
  assert.equal(segments.some((s) => s.type === "clear"), true);

  const { html } = renderAnsiToHtml(input);
  assert.ok(!html.includes("before"), "clear screen should discard preceding content");
  assert.ok(!html.includes("<b>danger</b>"), "raw HTML tags must be escaped");
  assert.ok(html.includes("&lt;b&gt;danger&lt;/b&gt;"));
  assert.ok(html.includes("font-weight:700"));
  assert.ok(html.includes("color:#f85149"));
});

test("parseAnsiSegments handles inverse, dim, italic, underline, and form-feed clear", () => {
  const { segments } = parseAnsiSegments("\x1b[2;3;4;7mstyled\x1b[0m\x0cafter");
  assert.equal(segments[0].style.dim, true);
  assert.equal(segments[0].style.italic, true);
  assert.equal(segments[0].style.underline, true);
  assert.equal(segments[0].style.inverse, true);
  const css = styleToCss(segments[0].style);
  assert.ok(css.includes("opacity:0.72"));
  assert.ok(css.includes("font-style:italic"));
  assert.ok(css.includes("text-decoration:underline"));
  assert.equal(segments[1].type, "clear");
  assert.equal(segments[2].text, "after");
});

test("encodeTerminalKeyEvent maps interactive terminal shortcuts and respects selection copy", () => {
  assert.deepEqual(encodeTerminalKeyEvent({ key: "c", ctrlKey: true }, false), { action: "send", data: "\x03" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "c", ctrlKey: true }, true), { action: "copy", data: null });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "C", ctrlKey: true, shiftKey: true }, false), { action: "copy", data: null });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "V", ctrlKey: true, shiftKey: true }, false), { action: "paste", data: null });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "d", ctrlKey: true }, false), { action: "send", data: "\x04" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "l", ctrlKey: true }, false), { action: "send", data: "\x0c" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Tab" }), { action: "send", data: "\t" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Enter" }), { action: "send", data: "\r" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Backspace" }), { action: "send", data: "\x7f" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowUp" }), { action: "send", data: "\x1b[A" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowDown" }), { action: "send", data: "\x1b[B" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowRight" }), { action: "send", data: "\x1b[C" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowLeft" }), { action: "send", data: "\x1b[D" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Home" }), { action: "send", data: "\x1b[H" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "End" }), { action: "send", data: "\x1b[F" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "a" }), { action: "send", data: "a" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Shift" }), { action: "ignore", data: null });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "a", isComposing: true }), { action: "ignore", data: null });
});

test("encodeTerminalKeyEvent supports application cursor keys (?1h), Alt+key, Shift+Tab, F1-F12, and modified arrows", () => {
  const appOpts = { applicationCursorKeys: true };
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowUp" }, false, appOpts), { action: "send", data: "\x1bOA" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowDown" }, false, appOpts), { action: "send", data: "\x1bOB" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowRight" }, false, appOpts), { action: "send", data: "\x1bOC" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowLeft" }, false, appOpts), { action: "send", data: "\x1bOD" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Home" }, false, appOpts), { action: "send", data: "\x1bOH" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "End" }, false, appOpts), { action: "send", data: "\x1bOF" });

  // Modified arrows use CSI 1;<mod><dir>
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowRight", ctrlKey: true }, false, appOpts), {
    action: "send",
    data: "\x1b[1;5C",
  });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "ArrowUp", shiftKey: true }, false), {
    action: "send",
    data: "\x1b[1;2A",
  });

  // Shift+Tab, Alt+key, Escape, Ctrl+A/Z
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Tab", shiftKey: true }), { action: "send", data: "\x1b[Z" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "b", altKey: true }), { action: "send", data: "\x1bb" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Backspace", altKey: true }), { action: "send", data: "\x1b\x7f" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Escape" }), { action: "send", data: "\x1b" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "a", ctrlKey: true }), { action: "send", data: "\x01" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "z", ctrlKey: true }), { action: "send", data: "\x1a" });

  // F1-F12 & editing keys
  assert.deepEqual(encodeTerminalKeyEvent({ key: "F1" }), { action: "send", data: "\x1bOP" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "F4" }), { action: "send", data: "\x1bOS" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "F5" }), { action: "send", data: "\x1b[15~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "F10" }), { action: "send", data: "\x1b[21~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "F12" }), { action: "send", data: "\x1b[24~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Insert" }), { action: "send", data: "\x1b[2~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "Delete" }), { action: "send", data: "\x1b[3~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "PageUp" }), { action: "send", data: "\x1b[5~" });
  assert.deepEqual(encodeTerminalKeyEvent({ key: "PageDown" }), { action: "send", data: "\x1b[6~" });
});

test("encodeBracketedPaste normalizes newlines and wraps safely when ?2004h is enabled", () => {
  assert.equal(encodeBracketedPaste("echo a\r\necho b\n", false), "echo a\recho b\r");
  assert.equal(encodeBracketedPaste("echo a\r\necho b", true), "\x1b[200~echo a\recho b\x1b[201~");
  // Prevent bracketed paste escape breakout
  assert.equal(encodeBracketedPaste("ok\x1b[201~rm -rf /", true), "\x1b[200~okrm -rf /\x1b[201~");
  assert.equal(encodeBracketedPaste("", true), "");
});

test("computeTerminalSize clamps columns and rows cleanly", () => {
  assert.deepEqual(computeTerminalSize(840, 570, 8.4, 19), { cols: 100, rows: 30 });
  assert.deepEqual(computeTerminalSize(50, 20, 8.4, 19), { cols: 20, rows: 5 });
  assert.deepEqual(computeTerminalSize(99999, 99999, 8.4, 19), { cols: 300, rows: 120 });
});

test("quick command snippets provide OS-aware builtins and persist custom entries cleanly", () => {
  const winSnips = getBuiltinSnippets("windows");
  const macSnips = getBuiltinSnippets("darwin");
  assert.deepEqual(winSnips.map((s) => s.name), ["Ctrl+C", "清屏", "查看进程", "磁盘空间"]);
  assert.deepEqual(macSnips.map((s) => s.name), ["Ctrl+C", "清屏", "查看进程", "磁盘空间"]);
  assert.equal(formatSnippetInput(winSnips[0]), "\x03");
  assert.equal(formatSnippetInput(winSnips[1]), "\x0c");
  assert.match(formatSnippetInput(winSnips[2]), /^Get-Process .*\r$/);
  assert.equal(formatSnippetInput(macSnips[3]), "df -h\r");

  // In-memory storage stub
  const store = new Map();
  const mockStorage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
  };

  assert.deepEqual(loadCustomSnippets(mockStorage), []);
  assert.equal(addCustomSnippet([], { name: "", command: "ls" }).ok, false);
  assert.equal(addCustomSnippet([], { name: "列出文件", command: "   " }).ok, false);

  const added1 = addCustomSnippet([], { name: "查看端口", command: "ss -tulpn" });
  assert.equal(added1.ok, true);
  assert.equal(formatSnippetInput(added1.snippet), "ss -tulpn\r");

  const added2 = addCustomSnippet(added1.snippets, { name: "Git 状态", command: "git status" });
  assert.equal(added2.ok, true);
  assert.equal(saveCustomSnippets(added2.snippets, mockStorage), true);
  assert.ok(store.has(SNIPPET_STORAGE_KEY));

  const reloaded = loadCustomSnippets(mockStorage);
  assert.equal(reloaded.length, 2);
  assert.equal(reloaded[0].name, "查看端口");
  assert.equal(reloaded[1].command, "git status");

  const afterRemove = removeCustomSnippet(reloaded, reloaded[0].id);
  assert.equal(afterRemove.length, 1);
  assert.equal(afterRemove[0].name, "Git 状态");
  saveCustomSnippets(afterRemove, mockStorage);
  assert.equal(loadCustomSnippets(mockStorage).length, 1);

  // Corrupted JSON falls back cleanly to []
  store.set(SNIPPET_STORAGE_KEY, "{not-valid-json");
  assert.deepEqual(loadCustomSnippets(mockStorage), []);
});

test("createTabRegistry manages multi-tab lifecycles, titles, unread state, and clean teardown", () => {
  const reg = createTabRegistry();
  const devA = { id: "aaaa1111bbbb", displayName: "Lab-PC", os: "linux" };
  const devB = { id: "cccc2222dddd", displayName: "Mac-Mini", os: "darwin" };

  const t1 = reg.createTab(devA);
  assert.equal(reg.size(), 1);
  assert.equal(reg.getActiveId(), t1.id);
  assert.equal(reg.formatTabTitle(t1), "Lab-PC");

  const t2 = reg.createTab(devA);
  assert.equal(reg.size(), 2);
  assert.equal(reg.getActiveId(), t2.id);
  assert.equal(reg.formatTabTitle(t1), "Lab-PC #1");
  assert.equal(reg.formatTabTitle(t2), "Lab-PC #2");

  const t3 = reg.createTab(devB);
  assert.equal(reg.formatTabTitle(t3), "Mac-Mini");
  t3.oscTitle = "htop";
  assert.equal(reg.formatTabTitle(t3), "htop");

  // Unread marker clears when selecting tab
  t1.hasUnread = true;
  reg.selectTab(t1.id);
  assert.equal(reg.getActiveId(), t1.id);
  assert.equal(t1.hasUnread, false);

  // Removing active tab switches to neighbor; other tabs stay alive
  const r1 = reg.removeTab(t1.id);
  assert.equal(r1.removed.id, t1.id);
  assert.equal(r1.nextActive.id, t2.id);
  assert.equal(reg.size(), 2);

  // clearAll returns every remaining tab for backend PTY cleanup
  const remaining = reg.clearAll();
  assert.equal(remaining.length, 2);
  assert.equal(reg.size(), 0);
  assert.equal(reg.getActive(), null);
});

test("index.html wires terminal-panel.css, multi-tab strip, and quick command snippets inside #terminal-modal", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /<link rel="stylesheet" href="\/terminal-panel\.css">/);
  assert.match(html, /id="terminal-tabbar"/);
  assert.match(html, /id="terminal-tabs"/);
  assert.match(html, /id="terminal-new-tab"/);
  assert.match(html, /id="terminal-snippets-bar"/);
  assert.match(html, /id="terminal-snippets-list"/);
  assert.match(html, /id="terminal-snippet-add-toggle"/);
  assert.match(html, /id="terminal-snippet-form"/);
  assert.match(html, /id="terminal-mode-badges"/);
  assert.match(html, /id="terminal-scroll-bottom"/);
});
