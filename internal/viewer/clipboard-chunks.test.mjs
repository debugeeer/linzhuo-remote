import assert from "node:assert/strict";
import test from "node:test";
import { appendResultChunk, maxTextLimit, sendChunkedPaste, sizeLimit } from "./web/clipboard-chunks.js";

const id = "x".repeat(64);
const anchor = "snap-12345";

function roundTrip(text) {
  const frames = [];
  sendChunkedPaste({
    send(raw) {
      assert.ok(Buffer.byteLength(raw) <= sizeLimit);
      const frame = JSON.parse(raw);
      assert.equal(frame.type, "clipboard-paste-chunk");
      assert.equal(frame.seq, frames.length);
      assert.equal(frame.id, id);
      assert.equal(frame.anchor, frame.seq ? undefined : anchor);
      // Go decodes each JSON string independently; joining in JS first
      // would hide split surrogate pairs.
      assert.equal(Buffer.from(frame.data).toString(), frame.data);
      frames.push(frame);
    },
  }, { text, id, anchor });
  assert.ok(frames.length > 1 && frames.length <= 256);
  assert.ok(frames.every(f => f.total === frames.length));
  assert.equal(frames.map(f => f.data).join(""), text);
}

test("long pastes preserve emoji across both the old and new slice boundaries", () => {
  roundTrip("a".repeat(16383) + "😀" + "a".repeat(50000));
  roundTrip(("邻桌😀" + "🌙".repeat(50)).repeat(1024));
  roundTrip("😀".repeat(maxTextLimit / 4));
});

test("wire budget includes JSON escapes, metadata and the 4 MiB boundary", () => {
  roundTrip(('\u0001\u001f\b\t\n\f\r"\\<>&\u2028\u2029').repeat(16384));
  roundTrip("\n".repeat(maxTextLimit));
});

test("unrepresentable pastes fail before sending the first frame", () => {
  for (const [text, reason] of [
    ["😀".repeat(maxTextLimit / 4) + "x", /4 MiB/],
    ["\u0001".repeat(maxTextLimit), /256/],
    ["a".repeat(65000) + "\ud800", /Unicode/],
  ]) {
    let sent = 0;
    assert.throws(() => sendChunkedPaste({ send() { sent++; } }, { text, id, anchor }), reason);
    assert.equal(sent, 0);
  }
});

function append(job, seq, total, data, extra) {
  const chunk = { type: "clipboard-result-chunk", id, seq, total, data, ...extra };
  return appendResultChunk(job, chunk, JSON.stringify(chunk));
}

test("independent replies preserve clipboard sequence and accept older peers", () => {
  const job = {};
  assert.equal(append(job, 0, 2, "A", { clipboardSeq: 99 }), null);
  assert.equal(append({}, 0, 1, "旧版").text, "旧版");
  const result = append(job, 1, 2, "😀");
  assert.equal(result.text, "A😀");
  assert.equal(result.seq, 99);
  assert.equal(job.resultChunk, null);
});

test("bad order, excessive count, oversized wire frame or text abort reassembly", () => {
  assert.ok(append({}, 1, 2, "x").error);
  assert.ok(append({}, 0, 257, "x").error);
  assert.ok(append({}, 0, 1, "\u0001".repeat(11000)).error);
  const job = {};
  for (let i = 0; i < 128; i++) {
    assert.equal(append(job, i, 129, "😀".repeat(8192)), null);
  }
  assert.match(append(job, 128, 129, "x").error, /4 MiB/);
  assert.equal(job.resultChunk, null);
});
