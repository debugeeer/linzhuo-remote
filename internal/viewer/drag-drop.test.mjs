import assert from "node:assert/strict";
import test from "node:test";

import {
  createDragDepthTracker,
  encodeRelPathHeader,
  evaluateDropCapability,
  extractDroppedFiles,
  hasDraggedFiles,
  normalizeRelPath,
  snapshotDataTransfer,
} from "./web/drag-drop.js";

function makeFile(name, content = "ok", extra = {}) {
  return Object.assign(new File([content], name, { type: "text/plain" }), extra);
}

function makeFileEntry(name, fullPath, content = "hello") {
  const file = makeFile(name, content);
  return {
    isFile: true,
    isDirectory: false,
    name,
    fullPath,
    file(resolve) {
      resolve(file);
    },
  };
}

function makeDirEntry(name, fullPath, children, batchSize = 100) {
  return {
    isFile: false,
    isDirectory: true,
    name,
    fullPath,
    createReader() {
      let offset = 0;
      return {
        readEntries(resolve) {
          if (offset >= children.length) {
            resolve([]);
            return;
          }
          const slice = children.slice(offset, offset + batchSize);
          offset += slice.length;
          resolve(slice);
        },
      };
    },
  };
}

function readySession(overrides = {}) {
  return {
    name: "Studio-PC",
    hasFrame: true,
    peer: { connectionState: "connected" },
    control: { readyState: "open" },
    filesSupported: true,
    inputSupported: true,
    localViewOnly: false,
    updating: false,
    curtain: { state: "" },
    ...overrides,
  };
}

test("hasDraggedFiles accepts file drags and ignores plain text drags", () => {
  assert.equal(hasDraggedFiles(null), false);
  assert.equal(hasDraggedFiles({ types: ["text/plain", "text/html"], items: [{ kind: "string" }] }), false);
  assert.equal(hasDraggedFiles({ types: ["Files"] }), true);
  assert.equal(hasDraggedFiles({ types: [], items: [{ kind: "file" }] }), true);
  assert.equal(hasDraggedFiles({ types: [], files: [makeFile("a.txt")] }), true);
});

test("createDragDepthTracker stays stable across nested child dragenter/dragleave events", () => {
  const tracker = createDragDepthTracker();
  assert.equal(tracker.active, false);
  assert.equal(tracker.enter(false), false);
  assert.equal(tracker.depth, 0);

  assert.equal(tracker.enter(true), true);
  assert.equal(tracker.enter(true), true);
  assert.equal(tracker.enter(true), true);
  assert.equal(tracker.depth, 3);

  assert.equal(tracker.leave(), true);
  assert.equal(tracker.leave(), true);
  assert.equal(tracker.depth, 1);
  assert.equal(tracker.leave(), false);
  assert.equal(tracker.depth, 0);

  // Extra dragleave never pushes depth negative.
  assert.equal(tracker.leave(), false);
  assert.equal(tracker.depth, 0);

  tracker.enter(true);
  tracker.enter(true);
  assert.equal(tracker.reset(), false);
  assert.equal(tracker.depth, 0);
  assert.equal(tracker.active, false);
});

test("evaluateDropCapability enforces connection, view-only, curtain, update, and file capability gates", () => {
  assert.deepEqual(evaluateDropCapability(readySession()), { allowed: true, reason: "", toast: "" });
  assert.equal(evaluateDropCapability(null).reason, "inactive");
  assert.equal(evaluateDropCapability(readySession(), { remoteHidden: true }).reason, "inactive");
  assert.equal(evaluateDropCapability(readySession(), { phone: true }).reason, "unsupported-platform");

  assert.equal(evaluateDropCapability(readySession({ hasFrame: false })).reason, "not-ready");
  assert.equal(evaluateDropCapability(readySession({ peer: { connectionState: "connecting" } })).reason, "not-ready");
  assert.equal(evaluateDropCapability(readySession({ control: { readyState: "closed" } })).reason, "not-ready");
  assert.equal(evaluateDropCapability(readySession({ updating: true })).reason, "updating");

  // Pending curtain blocks drops; confirmed active curtain allows drops.
  for (const state of ["requested", "starting", "verify", "confirming", "ending"]) {
    assert.equal(evaluateDropCapability(readySession({ curtain: { state } })).reason, "curtain-pending");
  }
  assert.equal(evaluateDropCapability(readySession({ curtain: { state: "active" } })).allowed, true);

  // Local view-only lock blocks with explicit toast.
  const localLocked = evaluateDropCapability(readySession({ localViewOnly: true }));
  assert.equal(localLocked.allowed, false);
  assert.equal(localLocked.reason, "local-view-only");
  assert.equal(localLocked.toast, "当前处于仅观看模式，请先关闭仅观看后再拖放文件");

  // Host view-only blocks cleanly.
  const hostLocked = evaluateDropCapability(readySession({ inputSupported: false }));
  assert.equal(hostLocked.allowed, false);
  assert.equal(hostLocked.reason, "host-view-only");

  // Host denyFiles blocks with clear toast.
  const disabled = evaluateDropCapability(readySession({ filesSupported: false }));
  assert.equal(disabled.allowed, false);
  assert.equal(disabled.reason, "files-disabled");
  assert.match(disabled.toast, /关闭文件传输/);

  // Concurrent upload blocks cleanly.
  assert.equal(evaluateDropCapability(readySession(), { busy: true }).reason, "busy");
});

test("normalizeRelPath and encodeRelPathHeader sanitize paths and preserve slash delimiters", () => {
  assert.equal(normalizeRelPath("/notes.txt", "notes.txt"), "");
  assert.equal(normalizeRelPath("notes.txt", "notes.txt"), "");
  assert.equal(normalizeRelPath("/project/src/main.go", "main.go"), "project/src/main.go");
  assert.equal(normalizeRelPath("docs\\预算 2026\\表.xlsx", "表.xlsx"), "docs/预算 2026/表.xlsx");
  assert.equal(normalizeRelPath("../escape/a.txt", "a.txt"), "");
  assert.equal(normalizeRelPath("a/../b.txt", "b.txt"), "");
  assert.equal(encodeRelPathHeader("docs/预算 2026/表.xlsx"), "docs/%E9%A2%84%E7%AE%97%202026/%E8%A1%A8.xlsx");
});

test("extractDroppedFiles handles fallback FileList, nested folders, and Chromium 100-entry readEntries batching", async () => {
  // 1. Plain fallback FileList without webkitGetAsEntry.
  const plain = await extractDroppedFiles({
    files: [makeFile("a.txt"), makeFile("b.txt")],
  });
  assert.equal(plain.folderCount, 0);
  assert.deepEqual(plain.files.map((f) => [f.name, f.relPath]), [
    ["a.txt", ""],
    ["b.txt", ""],
  ]);

  // 2. Mixed drop: 1 loose file + 1 nested folder + 1 empty folder, with synchronous snapshot before clearing DataTransfer.
  const nestedDir = makeDirEntry("project", "/project", [
    makeFileEntry("README.md", "/project/README.md"),
    makeDirEntry("src", "/project/src", [
      makeFileEntry("app.js", "/project/src/app.js"),
    ]),
  ]);
  const emptyDir = makeDirEntry("empty", "/empty", []);
  const loose = makeFileEntry("top.pdf", "/top.pdf");

  const mutableItems = [
    { kind: "file", webkitGetAsEntry: () => loose },
    { kind: "file", webkitGetAsEntry: () => nestedDir },
    { kind: "file", webkitGetAsEntry: () => emptyDir },
  ];
  const dt = { items: mutableItems, files: [] };
  const snapshot = snapshotDataTransfer(dt);
  // Simulate browser clearing DataTransferItemList immediately after the drop handler returns.
  mutableItems.length = 0;

  const mixed = await extractDroppedFiles(snapshot);
  assert.equal(mixed.folderCount, 2);
  assert.equal(mixed.emptyFolderCount, 1);
  assert.deepEqual(mixed.files.map((f) => [f.name, f.relPath]), [
    ["top.pdf", ""],
    ["README.md", "project/README.md"],
    ["app.js", "project/src/app.js"],
  ]);

  // 3. Chromium readEntries returns at most 100 items per call; ensure loop collects all 235 entries.
  const manyChildren = Array.from({ length: 235 }, (_, i) =>
    makeFileEntry(`f${i}.txt`, `/big/f${i}.txt`),
  );
  const bigDir = makeDirEntry("big", "/big", manyChildren, 100);
  const bigResult = await extractDroppedFiles({
    items: [{ kind: "file", webkitGetAsEntry: () => bigDir }],
    files: [],
  });
  assert.equal(bigResult.folderCount, 1);
  assert.equal(bigResult.files.length, 235);
  assert.equal(bigResult.files[0].relPath, "big/f0.txt");
  assert.equal(bigResult.files[234].relPath, "big/f234.txt");

  // 4. Exceeding maxFiles fails fast with clear message.
  await assert.rejects(
    extractDroppedFiles({ items: [{ kind: "file", webkitGetAsEntry: () => bigDir }], files: [] }, { maxFiles: 20 }),
    /单次拖放文件数量超过上限（20 个）/,
  );
});
