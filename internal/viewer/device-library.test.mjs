import test from "node:test";
import assert from "node:assert/strict";
import { changeGroupVisibility, matchesDeviceFilter, readDeviceProfiles, wakeProfile } from "./web/device-library.js";
import { streamHealth } from "./web/stream-health.js";

test("device profile cache ignores broken rows and never restores authority", () => {
  const id = "A".repeat(64);
  const rows = readDeviceProfiles(JSON.stringify([
    null, { id: "invalid", favorite: true }, { id: "b".repeat(64), favorite: "yes" },
    { id, name: "\u0000 电脑 ", mac: "01:23:45:67:89:ab", last: "bad", group: "  工作\n",
      pin: true, favorite: 1, proxyPort: 8888, paired: true, admin: true },
  ]));
  assert.deepEqual(rows, [{ id: id.toLowerCase(), name: "电脑", group: "工作", last: 0,
    address: "", mac: "", pin: true, favorite: false, hidden: false }]);
  for (const invalid of [null, "null", "{}", "broken", "[]"]) assert.deepEqual(readDeviceProfiles(invalid), []);
});

test("hidden devices survive reload and only show in the hidden filter", () => {
  const id = "c".repeat(64);
  const [row, ...rejected] = readDeviceProfiles(JSON.stringify([
    { id, hidden: true }, { id: "d".repeat(64), hidden: "false" },
  ]));
  assert.equal(row.id, id);
  assert.equal(rejected.length, 0);
  const grouped = { ...row, group: "办公室", favorite: true, pin: true };
  for (const selection of ["", "fav", "g:办公室", "g:其他"]) {
    assert.equal(matchesDeviceFilter(grouped, selection), false);
  }
  assert.equal(matchesDeviceFilter(grouped, "hidden"), true);
  const restored = { ...grouped, hidden: false };
  assert.equal(matchesDeviceFilter(restored, "hidden"), false);
  for (const selection of ["", "fav", "g:办公室"]) {
    assert.equal(matchesDeviceFilter(restored, selection), true);
  }
  assert.equal(matchesDeviceFilter({ pin: true }, "fav"), false);
  assert.equal(matchesDeviceFilter(undefined, "hidden"), false);
  assert.equal(matchesDeviceFilter(undefined, ""), true);
});

test("restoring a hidden group leaves individually hidden devices and other groups alone", () => {
  const rows = [
    { id: "a".repeat(64), group: "一组", pin: true },
    { id: "b".repeat(64), group: "一组", hidden: true },
    { id: "c".repeat(64), group: "二组", favorite: true },
  ];
  changeGroupVisibility(rows, "g:一组");
  const saved = readDeviceProfiles(JSON.stringify(rows));
  assert.deepEqual(saved.map(d => matchesDeviceFilter(d, "hidden")), [true, true, false]);
  assert.deepEqual(saved.map(d => matchesDeviceFilter(d, "h:一组")), [true, false, false]);
  changeGroupVisibility(saved, "h:一组");
  assert.deepEqual(saved.map(d => matchesDeviceFilter(d, "")), [true, false, true]);
  assert.equal(saved[0].pin, true);
  assert.equal(saved[2].favorite, true);
});

test("wake records prefer a fingerprint over a reused hardware address", () => {
  const mac = "02:01:02:03:04:05";
  const hidden = { id: "a".repeat(64), hidden: true, mac };
  const other = { id: "b".repeat(64), favorite: true, mac };
  const records = new Map([[hidden.id, hidden], [other.id, other]]);
  assert.equal(wakeProfile(records, "", mac), hidden);
  assert.equal(wakeProfile(records, "", ""), undefined);
  assert.equal(wakeProfile(records, hidden.id, ""), hidden);
  assert.equal(wakeProfile(records, other.id, mac), other);
  assert.equal(wakeProfile(records, "c".repeat(64), mac), undefined);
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
