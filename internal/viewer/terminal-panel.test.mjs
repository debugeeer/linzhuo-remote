import assert from "node:assert/strict";
import test from "node:test";

import {
  computeTerminalSize,
  encodeTerminalKeyEvent,
  escapeHtml,
  parseAnsiSegments,
  renderAnsiToHtml,
  styleToCss,
} from "./web/terminal-panel.js";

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

test("computeTerminalSize clamps columns and rows cleanly", () => {
  assert.deepEqual(computeTerminalSize(840, 570, 8.4, 19), { cols: 100, rows: 30 });
  assert.deepEqual(computeTerminalSize(50, 20, 8.4, 19), { cols: 20, rows: 5 });
  assert.deepEqual(computeTerminalSize(99999, 99999, 8.4, 19), { cols: 300, rows: 120 });
});
