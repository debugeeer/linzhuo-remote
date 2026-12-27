import test from "node:test";
import assert from "node:assert/strict";
import {
  allKnownGroups, canStoreProfile, changeGroupVisibility, editedProfile, libraryResults, matchesDeviceFilter,
  nextWakeHistory, parseDeviceLibrary, readDeviceProfiles, readSavedGroups, toggleLibraryFilter, uniqueLibraryRows, wakeProfile,
} from "./web/device-library.js";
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

test("editing an offline profile preserves group hiding but never stores permissions or the alias as its name", () => {
  const device = { id:"a".repeat(64), name:"原名", displayName:"备注", paired:true, admin:true };
  const prefs = {group:"办公室", hidden:true, pin:false, favorite:true};
  const before = {...prefs, hiddenTogether:true};
  const after = editedProfile(before, device, {...prefs, pin:true}, 123);
  assert.equal(after.name, "原名");
  assert.equal(after.hiddenTogether, true);
  assert.equal(after.pin, true);
  assert.equal(before.pin, false);
  assert.deepEqual(readDeviceProfiles(JSON.stringify([after]), 124), [after]);
  assert.ok(!editedProfile(before, device, {...prefs, group:"其他"}, 123).hiddenTogether);
  assert.ok(!editedProfile(before, device, {...prefs, hidden:false}, 123).hiddenTogether);
  assert.equal(editedProfile(before, device, {group:"  ", pin:false, favorite:false, hidden:false}, 123), null);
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

test("device counts deduplicate online, saved and wake identities without exposing hidden devices", () => {
  const rows = uniqueLibraryRows([
    { id: "a", mac: "1", online: true, profile: { favorite: true }, search: "main" },
    { id: "a", wake: true, mac: "2", online: false, search: "stale" },
    { id: "b", wake: true, mac: "3", online: false, profile: { hidden: true }, search: "secret" },
    { id: "b", online: false, profile: { hidden: true, favorite: true, group: "only-hidden" }, search: "secret" },
    { id: "c", wake: true, online: false, profile: { group: "lab" }, search: "wake" },
    { id: "c", online: false, profile: { group: "lab" }, search: "saved" },
    { id: "", mac: "1", wake: true, online: false, search: "old" },
  ]);
  assert.deepEqual(rows.map(item => item.search), ["main", "secret", "wake"]);
  const result = libraryResults(rows);
  assert.deepEqual(result.totals, { all: 2, fav: 1, hidden: 1 });
  assert.deepEqual([...result.groups], [["lab", 1]]);
  assert.equal(result.online, 1);
  assert.equal(libraryResults(rows, { query: "secret" }).shown.length, 0);
  assert.equal(libraryResults(rows, { tab: "hidden", status: "offline" }).shown[0].wake, undefined);
});

test("one device bar combines status and category, toggles off and preserves group on All", () => {
  const rows = [
    { online: true, profile: { group: "lab", favorite: true }, search: "work" },
    { online: false, profile: { group: "lab", favorite: true }, search: "work" },
    { online: true, profile: { group: "lab", hidden: true, favorite: true }, search: "secret" },
    { online: true, profile: {}, search: "work" },
  ];
  const base = { group: "lab", tab: "", status: "", query: "work" };
  const online = toggleLibraryFilter(base, "online");
  const favorites = toggleLibraryFilter(online, "fav");
  assert.deepEqual(libraryResults(rows, favorites).shown, [rows[0]]);
  assert.deepEqual(toggleLibraryFilter(favorites, "fav"), online);
  assert.deepEqual(toggleLibraryFilter(favorites, "online"), toggleLibraryFilter(base, "fav"));
  const offline = toggleLibraryFilter(favorites, "offline");
  assert.deepEqual(libraryResults(rows, offline).shown, [rows[1]]);
  assert.deepEqual(libraryResults(rows, offline).counts, { all: 3, online: 1, offline: 1, fav: 1, hidden: 0 });
  const hidden = toggleLibraryFilter(favorites, "hidden");
  assert.deepEqual(libraryResults(rows, hidden).shown, []);
  assert.deepEqual(libraryResults(rows, { ...hidden, query: "" }).shown, [rows[2]]);
  assert.deepEqual(toggleLibraryFilter(hidden, "all"), base);
  const hiddenOnly = libraryResults([rows[2]], base);
  assert.equal(hiddenOnly.groups.get("lab"), 0);
  assert.equal(hiddenOnly.shown.length, 0);
  assert.deepEqual(libraryResults(rows, base).shown, rows.slice(0, 2));
});

test("group and search narrow the selected list without changing category totals or batch scope", () => {
  const rows = Array.from({ length: 180 }, (_, i) => ({
    id: String(i), online: i % 2 === 0, search: "office pc " + i,
    profile: { favorite: i < 6, group: "room" + Math.floor(i / 3) },
  }));
  const found = libraryResults(rows, { tab: "fav", group: "room1", status: "offline", query: "PC  5 office" });
  assert.deepEqual(found.shown.map(item => item.id), ["5"]);
  assert.deepEqual(found.totals, { all: 180, fav: 6, hidden: 0 });
  assert.equal(found.online, 0);
  assert.equal(found.actionable, 3);
  assert.equal(found.groups.size, 2);
  assert.equal(libraryResults(rows).groups.size, 60);
  rows[3].profile.hidden = rows[4].profile.hidden = true;
  rows[3].profile.hiddenTogether = true;
  const restored = libraryResults(rows, { tab: "hidden", group: "room1" });
  assert.equal(restored.groups.get("room1"), 2);
  assert.equal(restored.actionable, 1);
});

test("the 512-device limit never discards existing hidden entries or prevents editing them", () => {
  const rows = Array.from({ length: 513 }, (_, i) => ({
    id: i.toString(16).padStart(64, "0"), group: "a".repeat(50), last: 200, hidden: i >= 128,
  }));
  const saved = readDeviceProfiles(JSON.stringify(rows), 100);
  assert.equal(saved.length, 513);
  assert.equal(saved[0].group.length, 18);
  assert.equal(saved[0].last, 0);
  assert.equal(saved[128].hidden, true);
  assert.equal(saved[512].hidden, true);
  const profiles = new Map(saved.slice(0, 511).map(d => [d.id, d]));
  assert.equal(canStoreProfile(profiles, saved[511].id), true);
  profiles.set(saved[511].id, saved[511]);
  assert.equal(canStoreProfile(profiles, saved[512].id), false);
  assert.equal(canStoreProfile(profiles, saved[511].id), true);
});

test("unreadable or oversized archives are read-only, including UTF-8 byte overflow", () => {
  assert.equal(parseDeviceLibrary(null).readOnly, false);
  assert.equal(parseDeviceLibrary("[]").readOnly, false);
  for (const bad of ["{", "null", "{}", JSON.stringify(["中".repeat(180000)])]) {
    assert.equal(parseDeviceLibrary(bad).readOnly, true);
  }
});

test("wake history skips redundant writes after discovery exceeds its capacity", () => {
  const row = n => ({ id: String(n), name: "device " + n, mac: "02:00:00:00:00:" + n.toString(16).padStart(2, "0") });
  const peers = Array.from({ length: 100 }, (_, i) => row(i));
  const first = nextWakeHistory(new Map(), new Set(), peers, 1000);
  assert.equal(first.history.size, 24);
  assert.equal(first.online.size, 100);
  assert.equal(first.changed, true);
  const again = nextWakeHistory(first.history, first.online, [...peers].reverse(), 2000);
  assert.equal(again.changed, false);
  const refreshed = nextWakeHistory(again.history, again.online, peers, 31000);
  assert.equal(refreshed.changed, true);
  const extra = row(101);
  const added = nextWakeHistory(refreshed.history, refreshed.online, [extra, ...peers], 32000);
  assert.equal(added.changed, true);
  assert.equal(added.history.size, 24);
  assert.equal(added.history.get(extra.mac).lastSeen, 32000);
  assert.equal(nextWakeHistory(added.history, added.online, [extra, ...peers], 33000).changed, false);
});

test("saved local groups sanitize, deduplicate, sort and merge with device groups", () => {
  for (const invalid of [null, "", "{}", "broken", "123"]) {
    assert.deepEqual(readSavedGroups(invalid), []);
  }
  const saved = readSavedGroups(JSON.stringify([
    "  二组\n", "", 42, "一组", "一组", "\u0000" + "x".repeat(30),
  ]));
  const collator = new Intl.Collator("zh", { numeric: true });
  assert.deepEqual(saved, ["x".repeat(18), "一组", "二组"].sort(collator.compare));
  const merged = allKnownGroups(new Set(saved), new Map([
    ["a", { group: "三组" }],
    ["b", { group: "一组" }],
    ["c", { group: "" }],
  ]));
  assert.deepEqual(merged, ["x".repeat(18), "三组", "一组", "二组"].sort(collator.compare));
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
