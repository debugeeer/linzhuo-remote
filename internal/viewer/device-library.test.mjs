import test from "node:test";
import assert from "node:assert/strict";
import { readDeviceProfiles } from "./web/device-library.js";
import { streamHealth } from "./web/stream-health.js";

test("device profile cache ignores broken rows and never restores authority", () => {
  const id = "A".repeat(64);
  const rows = readDeviceProfiles(JSON.stringify([
    null, { id: "invalid", favorite: true }, { id: "b".repeat(64), favorite: "yes" },
    { id, name: "\u0000 电脑 ", mac: "01:23:45:67:89:ab", last: "bad", group: "  工作\n",
      pin: true, favorite: 1, proxyPort: 8888, paired: true, admin: true },
  ]));
  assert.deepEqual(rows, [{ id: id.toLowerCase(), name: "电脑", group: "工作", last: 0,
    address: "", mac: "", pin: true, favorite: false }]);
  for (const invalid of [null, "null", "{}", "broken", "[]"]) assert.deepEqual(readDeviceProfiles(invalid), []);
});

test("cached records and group sizes are bounded", () => {
  const rows = Array.from({ length: 140 }, (_, i) => ({
    id: i.toString(16).padStart(64, "0"), group: "a".repeat(50), last: 200,
  }));
  const saved = readDeviceProfiles(JSON.stringify(rows), 100);
  assert.equal(saved.length, 128);
  assert.equal(saved[0].group.length, 18);
  assert.equal(saved[0].last, 0);
});

test("stream health skips stale samples, negative deltas and no-packet decoder hints", () => {
  const stats = { received: 98, lost: 2, elapsed: 1, stalled: true };
  assert.deepEqual(streamHealth({ ...stats, elapsed: 8 }), {loss: null, warning: ""});
  assert.equal(streamHealth({ ...stats, lost: -1 }).loss, null);
  assert.equal(streamHealth({ ...stats, received: 0, lost: 0 }).warning, "");
  assert.equal(streamHealth(stats).loss, 2);
  assert.match(streamHealth(stats).warning, /网络/);
  assert.match(streamHealth({ ...stats, lost: 0 }).warning, /解码/);
  assert.match(streamHealth({ sender: {targetFPS: 60, txFPS: 35, gaps: 2} }).warning, /被控端/);
  assert.equal(streamHealth({ rtt: Infinity, sender: {targetFPS: NaN, txFPS: 0, gaps: 2} }).warning, "");
});
