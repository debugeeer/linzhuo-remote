import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  BATCH_UPLOAD_CONCURRENCY,
  CARD_BADGE_CLEAR_MS,
  DEFAULT_WALL_TOTAL_BUDGET_KBPS,
  WALL_DENSITY_PRESETS,
  WALL_DENSITY_STORAGE_KEY,
  buildBatchFileQueue,
  computeAutoWallColumns,
  computeWallBandwidthBudget,
  evaluateWallCardDrop,
  formatBatchTaskBadge,
  formatWallBatchDropPrompt,
  formatWallBudgetLabel,
  formatWallCardDropPrompt,
  isBatchTargetEligible,
  loadWallDensity,
  normalizeWallDensity,
  runBatchFileQueue,
  saveWallDensity,
  selectConnectableDiscoveredDevices,
  selectConnectablePairedDevices,
  summarizeBatchQueue,
} from "./web/desk-wall.js";
import { extractDroppedFiles, snapshotDataTransfer } from "./web/drag-drop.js";
import { ZH_TO_EN, translateText } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

test("computeWallBandwidthBudget scales FPS, bitrate, and width while never exceeding total budget", () => {
  // 1-2 cards -> 15 FPS / 1500 kbps
  const b1 = computeWallBandwidthBudget(1);
  assert.deepEqual(b1, {
    fps: 15,
    perSessionKbps: 1500,
    maxWidth: 1280,
    totalBudgetKbps: DEFAULT_WALL_TOTAL_BUDGET_KBPS,
  });
  const b2 = computeWallBandwidthBudget(2);
  assert.equal(b2.fps, 15);
  assert.equal(b2.perSessionKbps, 1500);
  assert.equal(b2.maxWidth, 1280);

  // 3-4 cards -> 15 FPS / 1200-1500 kbps
  const b3 = computeWallBandwidthBudget(3);
  const b4 = computeWallBandwidthBudget(4);
  assert.equal(b3.fps, 15);
  assert.ok(b3.perSessionKbps >= 1200 && b3.perSessionKbps <= 1500);
  assert.equal(b4.fps, 15);
  assert.ok(b4.perSessionKbps >= 1200 && b4.perSessionKbps <= 1500);
  assert.equal(b4.maxWidth, 960);

  // 5-8 cards -> 10-12 FPS / 750-1000 kbps
  const b5 = computeWallBandwidthBudget(5);
  const b8 = computeWallBandwidthBudget(8);
  assert.ok(b5.fps >= 10 && b5.fps <= 12);
  assert.ok(b5.perSessionKbps >= 750 && b5.perSessionKbps <= 1000);
  assert.ok(b8.fps >= 10 && b8.fps <= 12);
  assert.equal(b8.perSessionKbps, 750);

  // 9+ cards -> 8 FPS / <= 500 kbps
  const b9 = computeWallBandwidthBudget(9);
  const b12 = computeWallBandwidthBudget(12);
  assert.equal(b9.fps, 8);
  assert.equal(b9.perSessionKbps, 500);
  assert.equal(b12.fps, 8);
  assert.equal(b12.perSessionKbps, 500);

  // Strict total budget invariant across counts and custom budgets
  for (const total of [2400, 4500, 6000, 10000]) {
    for (const count of [1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 16, 25]) {
      const budget = computeWallBandwidthBudget(count, total);
      assert.ok(
        budget.perSessionKbps * count <= budget.totalBudgetKbps,
        `budget exceeded for count=${count} total=${total}: ${budget.perSessionKbps * count} > ${budget.totalBudgetKbps}`,
      );
      assert.ok(budget.fps >= 5 && budget.fps <= 20);
      assert.ok(budget.maxWidth >= 320 && budget.maxWidth <= 1920);
    }
  }

  // Zero/invalid inputs fall back cleanly
  assert.equal(computeWallBandwidthBudget(0).fps, 15);
  assert.equal(computeWallBandwidthBudget(-2, -100).totalBudgetKbps, DEFAULT_WALL_TOTAL_BUDGET_KBPS);
  assert.equal(formatWallBudgetLabel(b1), "总预算 6 Mbps · 15 FPS");
  assert.equal(formatWallBudgetLabel(computeWallBandwidthBudget(5, 4500)), "总预算 4.5 Mbps · 12 FPS");
});

test("buildBatchFileQueue filters safely, deduplicates targets, and tracks skipped reasons", () => {
  const targets = [
    { key: "pc-1", name: "PC-1", control: { readyState: "open" }, filesSupported: true },
    { key: "pc-2", name: "PC-2", control: { readyState: "connecting" }, filesSupported: true },
    { key: "pc-3", name: "PC-3", control: { readyState: "open" }, filesSupported: false },
    { key: "pc-4", name: "PC-4", control: { readyState: "open" }, recoveryTimer: 123, filesSupported: true },
    { key: "pc-1", name: "PC-1 dup", control: { readyState: "open" }, filesSupported: true },
    { key: "pc-5", name: "PC-5", connected: true, filesSupported: true },
  ];
  const files = [
    { name: "report.pdf", size: 1024 },
    { file: { name: "patch.zip", size: 2048 }, name: "patch.zip", relPath: "builds/patch.zip" },
  ];

  const queue = buildBatchFileQueue(targets, files);
  assert.equal(queue.totalFiles, 2);
  assert.deepEqual(queue.tasks.map((t) => t.key), ["pc-1", "pc-5"]);
  assert.deepEqual(queue.skipped, [
    { key: "pc-2", name: "PC-2", reason: "disconnected" },
    { key: "pc-3", name: "PC-3", reason: "files-unsupported" },
    { key: "pc-4", name: "PC-4", reason: "disconnected" },
  ]);
  assert.equal(queue.tasks[0].status, "pending");
  assert.equal(queue.tasks[0].totalFiles, 2);
  assert.equal(queue.tasks[0].files[1].relPath, "builds/patch.zip");

  // Empty files yields zero tasks
  const emptyQueue = buildBatchFileQueue(targets, []);
  assert.equal(emptyQueue.tasks.length, 0);
  assert.equal(emptyQueue.totalFiles, 0);
});

test("summarizeBatchQueue and formatBatchTaskBadge reflect every lifecycle state", () => {
  const tasks = [
    { key: "a", status: "pending", totalFiles: 2, currentFileIndex: 0 },
    { key: "b", status: "uploading", totalFiles: 2, currentFileIndex: 0 },
    { key: "c", status: "uploading", totalFiles: 2, currentFileIndex: 1 },
    { key: "d", status: "done", totalFiles: 2, currentFileIndex: 1 },
    { key: "e", status: "error", totalFiles: 2, currentFileIndex: 0 },
    { key: "f", status: "canceled", totalFiles: 2, currentFileIndex: 0 },
  ];

  assert.equal(formatBatchTaskBadge(tasks[0]), "排队中");
  assert.equal(formatBatchTaskBadge(tasks[1]), "发送中 1/2");
  assert.equal(formatBatchTaskBadge(tasks[2]), "发送中 2/2");
  assert.equal(formatBatchTaskBadge(tasks[3]), "已送达");
  assert.equal(formatBatchTaskBadge(tasks[4]), "失败");
  assert.equal(formatBatchTaskBadge(tasks[5]), "已取消");

  assert.deepEqual(summarizeBatchQueue(tasks), {
    total: 6,
    pending: 1,
    uploading: 2,
    done: 1,
    error: 1,
    canceled: 1,
    finished: 3,
    active: true,
    allDone: false,
  });

  assert.equal(summarizeBatchQueue([{ status: "done" }, { status: "done" }]).allDone, true);
  assert.equal(summarizeBatchQueue([]).allDone, false);
});

test("runBatchFileQueue enforces bounded concurrency = 2 and isolates single-device errors", async () => {
  const targets = ["a", "b", "c", "d", "e"].map((key) => ({
    key,
    name: `Host-${key.toUpperCase()}`,
    connected: true,
    filesSupported: true,
  }));
  const queue = buildBatchFileQueue(targets, [
    { name: "f1.bin", size: 10 },
    { name: "f2.bin", size: 20 },
  ]);

  let inFlight = 0;
  let maxInFlight = 0;
  const seenBadges = [];

  const summary = await runBatchFileQueue(
    queue,
    async (task, _signal, reportProgress) => {
      inFlight += 1;
      maxInFlight = Math.max(maxInFlight, inFlight);
      reportProgress("正在发送 1/2 f1.bin · 50%");
      await new Promise((r) => setTimeout(r, 15));
      if (task.key === "b") {
        inFlight -= 1;
        throw new Error("network reset");
      }
      reportProgress("正在发送 2/2 f2.bin · 90%");
      await new Promise((r) => setTimeout(r, 10));
      inFlight -= 1;
    },
    {
      concurrency: BATCH_UPLOAD_CONCURRENCY,
      onUpdate: (task) => {
        if (task.key === "a") {
          seenBadges.push(formatBatchTaskBadge(task));
        }
      },
    },
  );

  assert.equal(maxInFlight, 2);
  assert.equal(summary.total, 5);
  assert.equal(summary.done, 4);
  assert.equal(summary.error, 1);
  assert.equal(summary.canceled, 0);
  assert.equal(summary.active, false);
  assert.ok(seenBadges.includes("发送中 1/2"));
  assert.ok(seenBadges.includes("发送中 2/2"));
  assert.ok(seenBadges.includes("已送达"));
  assert.equal(queue.tasks.find((t) => t.key === "b").error, "network reset");
});

test("runBatchFileQueue cancels in-flight and queued tasks cleanly on abort", async () => {
  const targets = ["a", "b", "c", "d"].map((key) => ({
    key,
    name: `Host-${key}`,
    connected: true,
    filesSupported: true,
  }));
  const queue = buildBatchFileQueue(targets, [{ name: "big.iso", size: 999 }]);
  const controller = new AbortController();

  const summary = await runBatchFileQueue(
    queue,
    async (_task, signal) => {
      await new Promise((resolve, reject) => {
        const timer = setTimeout(resolve, 200);
        signal.addEventListener("abort", () => {
          clearTimeout(timer);
          reject(new Error("aborted"));
        }, { once: true });
        if (queue.tasks.filter((t) => t.status === "uploading").length >= 2) {
          controller.abort();
        }
      });
    },
    { concurrency: 2, signal: controller.signal },
  );

  assert.equal(summary.active, false);
  assert.equal(summary.done, 0);
  assert.equal(summary.error, 0);
  assert.equal(summary.canceled, 4);
});

test("selectConnectablePairedDevices and discovered filter exclude already-connected sessions", () => {
  const discovered = [
    { id: "dev-1", name: "Studio", paired: true },
    { id: "dev-2", name: "Guest", paired: false },
    { id: "dev-3", name: "RenderNode", paired: true },
    { id: "dev-4", name: "MacMini", paired: true },
  ];
  const sessions = new Map([
    ["dev-1", { key: "dev-1", deviceId: "dev-1" }],
    ["fp-custom", { key: "fp-custom", deviceId: "dev-4" }],
  ]);

  assert.deepEqual(
    selectConnectablePairedDevices(discovered, sessions).map((d) => d.id),
    ["dev-3"],
  );
  assert.deepEqual(
    selectConnectableDiscoveredDevices(discovered, sessions).map((d) => d.id),
    ["dev-3", "dev-2"],
  );
});

test("DeskHub Wall density presets, auto-columns, and density-coupled bandwidth budgets", () => {
  assert.deepEqual(WALL_DENSITY_PRESETS, ["auto", "large", "medium", "compact"]);
  assert.equal(normalizeWallDensity("COMPACT"), "compact");
  assert.equal(normalizeWallDensity("unknown"), "auto");

  const store = new Map();
  const storage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
  };
  assert.equal(loadWallDensity(storage), "auto");
  saveWallDensity("large", storage);
  assert.equal(store.get(WALL_DENSITY_STORAGE_KEY), "large");
  assert.equal(loadWallDensity(storage), "large");
  saveWallDensity("compact", storage);
  assert.equal(loadWallDensity(storage), "compact");

  assert.equal(computeAutoWallColumns(1), 1);
  assert.equal(computeAutoWallColumns(2), 2);
  assert.equal(computeAutoWallColumns(4), 2);
  assert.equal(computeAutoWallColumns(5), 3);
  assert.equal(computeAutoWallColumns(6), 3);
  assert.equal(computeAutoWallColumns(7), 4);
  assert.equal(computeAutoWallColumns(12), 4);

  // Compact density caps width/FPS even for small counts to save GPU decode & LAN
  const compact2 = computeWallBandwidthBudget(2, DEFAULT_WALL_TOTAL_BUDGET_KBPS, "compact");
  assert.equal(compact2.fps, 10);
  assert.equal(compact2.maxWidth, 640);
  assert.ok(compact2.perSessionKbps <= 900);

  const compact8 = computeWallBandwidthBudget(8, DEFAULT_WALL_TOTAL_BUDGET_KBPS, "compact");
  assert.equal(compact8.fps, 8);
  assert.equal(compact8.maxWidth, 480);
  assert.ok(compact8.perSessionKbps * 8 <= DEFAULT_WALL_TOTAL_BUDGET_KBPS);

  // Large density keeps higher sharpness for 1-4 visible cards while honoring total budget
  const large2 = computeWallBandwidthBudget(2, DEFAULT_WALL_TOTAL_BUDGET_KBPS, "large");
  assert.equal(large2.fps, 15);
  assert.equal(large2.maxWidth, 1280);
  assert.ok(large2.perSessionKbps * 2 <= DEFAULT_WALL_TOTAL_BUDGET_KBPS);

  for (const density of WALL_DENSITY_PRESETS) {
    for (const count of [1, 2, 4, 6, 9, 16]) {
      const b = computeWallBandwidthBudget(count, DEFAULT_WALL_TOTAL_BUDGET_KBPS, density);
      assert.ok(b.perSessionKbps * count <= b.totalBudgetKbps);
    }
  }
});

test("DeskHub Wall labels and templates have complete English i18n translations and DOM mounts", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="view-switcher"/);
  assert.match(html, /id="nav-home-btn"/);
  assert.match(html, /id="topbar-session-divider"/);
  assert.match(html, /id="desk-wall-toggle"/);
  assert.match(html, /id="desk-wall-view"/);

  for (const key of [
    "主视图切换",
    "桌面墙",
    "画面尺寸",
    "大图",
    "标准",
    "紧凑",
    "全选已连接",
    "取消全选",
    "批量发送文件…",
    "取消批量发送",
    "退出桌面墙",
    "一键连接所有已配对",
    "连接已发现设备",
    "排队中",
    "已送达",
    "失败",
    "已取消",
    "点击进入全屏控制",
    "暂无已连接设备",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing ZH_TO_EN key: ${key}`);
    assert.notEqual(translateText(key, "en"), key, `Untranslated key: ${key}`);
  }

  assert.equal(translateText("总预算 6 Mbps · 15 FPS", "en"), "Budget 6 Mbps · 15 FPS");
  assert.equal(translateText("发送中 1/2", "en"), "Sending 1/2");
  assert.equal(translateText("3 台已连接", "en"), "3 Connected");
  assert.equal(translateText("8 台已连接 · 视口 4 台", "en"), "8 Connected · 4 Visible");
  assert.equal(translateText("批量发送文件 (3)…", "en"), "Batch Send Files (3)…");
  assert.equal(translateText("批量发送：已送达 2/3 · 发送中 1", "en"), "Batch send: 2/3 delivered · 1 sending");
  assert.equal(translateText("批量发送完成：已送达 3 台", "en"), "Batch complete: 3 delivered");
  assert.equal(translateText("批量发送完成：已送达 2 台 · 失败 1 台", "en"), "Batch complete: 2 delivered · 1 failed");
  assert.equal(translateText("单卡上限 1500 kbps · 最大宽度 1280px", "en"), "Per-card cap 1500 kbps · Max width 1280px");
});

test("evaluateWallCardDrop gates disconnected, view-only, updating, unsupported, card-busy, and batch-busy cards", () => {
  const ready = {
    key: "pc-1",
    name: "Studio-PC",
    control: { readyState: "open" },
    filesSupported: true,
    inputSupported: true,
    localViewOnly: false,
    updating: false,
  };

  assert.equal(CARD_BADGE_CLEAR_MS, 8000);
  assert.equal(isBatchTargetEligible(ready), true);
  assert.deepEqual(evaluateWallCardDrop(ready), { allowed: true, reason: "", toast: "" });

  // Null / disconnected / recovering
  assert.equal(evaluateWallCardDrop(null).reason, "disconnected");
  assert.equal(evaluateWallCardDrop({ ...ready, control: { readyState: "connecting" } }).reason, "disconnected");
  assert.equal(evaluateWallCardDrop({ ...ready, recoveryTimer: 42 }).reason, "disconnected");
  assert.equal(evaluateWallCardDrop({ key: "pc-x", connected: false, filesSupported: true }).reason, "disconnected");

  // Updating host
  const updating = evaluateWallCardDrop({ ...ready, updating: true });
  assert.equal(updating.allowed, false);
  assert.equal(updating.reason, "updating");

  // Local view-only lock
  const localLocked = evaluateWallCardDrop({ ...ready, localViewOnly: true });
  assert.equal(localLocked.allowed, false);
  assert.equal(localLocked.reason, "local-view-only");
  assert.equal(isBatchTargetEligible({ ...ready, localViewOnly: true }), false);

  // Host view-only
  const hostLocked = evaluateWallCardDrop({ ...ready, inputSupported: false });
  assert.equal(hostLocked.allowed, false);
  assert.equal(hostLocked.reason, "host-view-only");

  // Files unsupported
  const unsupported = evaluateWallCardDrop({ ...ready, filesSupported: false });
  assert.equal(unsupported.allowed, false);
  assert.equal(unsupported.reason, "files-unsupported");

  // Same-card direct transfer busy
  const cardBusy = evaluateWallCardDrop(ready, { busy: true });
  assert.equal(cardBusy.allowed, false);
  assert.equal(cardBusy.reason, "busy");
  assert.equal(cardBusy.toast, "该设备正在传输文件，请稍后再试");

  // Active batch transfer targeting this card
  const batchBusy = evaluateWallCardDrop(ready, { activeBatchHasKey: true });
  assert.equal(batchBusy.allowed, false);
  assert.equal(batchBusy.reason, "batch-busy");
  assert.equal(batchBusy.toast, "该设备正在参与批量文件传输，请稍后再试");

  // Active batch targeting this card takes precedence over generic card busy
  assert.equal(evaluateWallCardDrop(ready, { busy: true, activeBatchHasKey: true }).reason, "batch-busy");
});

test("buildBatchFileQueue preserves relPath and file.size for extractDroppedFiles nested folder entries", async () => {
  const makeEntry = (name, fullPath, body) => {
    const file = new File([body], name, { type: "text/plain" });
    return {
      isFile: true,
      isDirectory: false,
      name,
      fullPath,
      file(resolve) {
        resolve(file);
      },
    };
  };
  const makeDir = (name, fullPath, children) => ({
    isFile: false,
    isDirectory: true,
    name,
    fullPath,
    createReader() {
      let done = false;
      return {
        readEntries(resolve) {
          if (done) {
            resolve([]);
            return;
          }
          done = true;
          resolve(children);
        },
      };
    },
  });

  const folder = makeDir("release", "/release", [
    makeEntry("notes.md", "/release/notes.md", "hello world"),
    makeDir("assets", "/release/assets", [
      makeEntry("app.bin", "/release/assets/app.bin", "0123456789abcdef"),
    ]),
  ]);
  const loose = makeEntry("readme.txt", "/readme.txt", "top");

  const items = [
    { kind: "file", webkitGetAsEntry: () => loose },
    { kind: "file", webkitGetAsEntry: () => folder },
  ];
  const snapshot = snapshotDataTransfer({ items, files: [] });
  // Simulate DataTransfer clearing right after drop event returns.
  items.length = 0;

  const extracted = await extractDroppedFiles(snapshot);
  assert.equal(extracted.folderCount, 1);
  assert.equal(extracted.files.length, 3);

  const targets = [
    { key: "pc-1", name: "PC-1", connected: true, filesSupported: true },
    { key: "pc-2", name: "PC-2", connected: true, filesSupported: true, localViewOnly: true },
    { key: "pc-3", name: "PC-3", connected: true, filesSupported: true },
  ];
  const queue = buildBatchFileQueue(targets, extracted.files);
  assert.equal(queue.totalFiles, 3);
  assert.deepEqual(queue.tasks.map((t) => t.key), ["pc-1", "pc-3"]);
  assert.deepEqual(queue.skipped, [{ key: "pc-2", name: "PC-2", reason: "local-view-only" }]);

  const queuedFiles = queue.tasks[0].files;
  assert.deepEqual(
    queuedFiles.map((f) => ({ name: f.name, size: f.size, relPath: f.relPath })),
    [
      { name: "readme.txt", size: 3, relPath: "" },
      { name: "notes.md", size: 11, relPath: "release/notes.md" },
      { name: "app.bin", size: 16, relPath: "release/assets/app.bin" },
    ],
  );
  assert.equal(queuedFiles[0].file instanceof File, true);
  assert.equal(queuedFiles[2].file.size, 16);
});

test("DeskHub Wall drag-and-drop prompts, app.js isolation, and English i18n coverage", () => {
  // Card drop prompts
  assert.equal(formatWallCardDropPrompt("Studio-PC", true), "松开即可发送到 Studio-PC");
  assert.equal(formatWallCardDropPrompt("", true), "松开即可发送到 远程设备");
  assert.equal(formatWallCardDropPrompt("Studio-PC", false, "disconnected"), "该设备暂不可接收文件");
  assert.equal(formatWallCardDropPrompt("Studio-PC", false, "files-unsupported"), "该设备暂不可接收文件");
  assert.equal(formatWallCardDropPrompt("Studio-PC", false, "local-view-only"), "该设备暂不可接收文件");
  assert.equal(formatWallCardDropPrompt("Studio-PC", false, "busy"), "该设备正在传输文件，请稍后再试");
  assert.equal(formatWallCardDropPrompt("Studio-PC", false, "batch-busy"), "该设备正在参与批量文件传输，请稍后再试");

  // Batch dropzone prompts
  assert.equal(formatWallBatchDropPrompt(0, false), "");
  assert.equal(formatWallBatchDropPrompt(-1, true), "");
  assert.equal(formatWallBatchDropPrompt(3, false), "拖放到此处：批量发送给已勾选的 3 台电脑");
  assert.equal(formatWallBatchDropPrompt(3, true), "松开即可批量发送给 3 台电脑");

  // Static English i18n keys for every new wall drop string
  for (const key of [
    "该设备暂不可接收文件",
    "支持文件或文件夹",
    "该设备连接已断开或尚未就绪，暂不可接收文件",
    "该设备正在传输文件，请稍后再试",
    "该设备正在参与批量文件传输，请稍后再试",
    "未找到可发送的非空文件",
    "当前处于仅观看模式",
    "当前已有批量文件正在发送，请等待完成或先取消",
    "已勾选设备正在传输文件，请稍后再试",
    "部分设备正在传输文件，已自动跳过",
    "读取拖放文件失败，请重试",
    "旧版被控端仅支持不超过 512 MiB 的非空文件",
    "批量文件拖放区域",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing ZH_TO_EN key: ${key}`);
    assert.notEqual(translateText(key, "en"), key, `Untranslated key: ${key}`);
  }

  // Dynamic English templates for wall card & batch drop prompts/toasts
  assert.equal(translateText("松开即可发送到 Studio-PC", "en"), "Drop to send to Studio-PC");
  assert.equal(translateText("拖放到此处：批量发送给已勾选的 3 台电脑", "en"), "Drop here to batch send to 3 selected computers");
  assert.equal(translateText("拖放到此处：批量发送给已勾选的 1 台电脑", "en"), "Drop here to batch send to 1 selected computer");
  assert.equal(translateText("松开即可批量发送给 3 台电脑", "en"), "Drop to batch send to 3 computers");
  assert.equal(translateText("松开即可批量发送给 1 台电脑", "en"), "Drop to batch send to 1 computer");
  assert.equal(translateText("已发送 4 个文件到 Studio-PC", "en"), "Sent 4 files to Studio-PC");
  assert.equal(translateText("已发送 1 个文件到 Studio-PC", "en"), "Sent 1 file to Studio-PC");
  assert.equal(translateText("已发送 5 个文件（含 2 个文件夹）到 RenderNode", "en"), "Sent 5 files (2 folders) to RenderNode");

  // Single-session drop isolation in app.js guards against deskWall?.isOpen()
  const appSource = readFileSync(join(here, "web", "app.js"), "utf8");
  assert.match(appSource, /remoteHidden:\s*remote\.hidden\s*\|\|\s*Boolean\(deskWall\?\.isOpen\(\)\)/);
  assert.match(appSource, /remote\.addEventListener\("dragenter"[\s\S]{0,140}deskWall\?\.isOpen\(\)/);
  assert.match(appSource, /remote\.addEventListener\("dragover"[\s\S]{0,140}deskWall\?\.isOpen\(\)/);
  assert.match(appSource, /remote\.addEventListener\("drop"[\s\S]{0,140}deskWall\?\.isOpen\(\)/);

  // Wall CSS mounts drop overlay, batch dropzone, and wall toast styles
  const cssSource = readFileSync(join(here, "web", "session-controls.css"), "utf8");
  assert.match(cssSource, /\.desk-wall-card-drop\b/);
  assert.match(cssSource, /\.desk-wall-card\[data-drop-state="ready"\]/);
  assert.match(cssSource, /\.desk-wall-card\[data-drop-state="blocked"\]/);
  assert.match(cssSource, /\.desk-wall-batch-dropzone\b/);
  assert.match(cssSource, /\.desk-wall-batch-dropzone\[data-hovered="true"\]/);
  assert.match(cssSource, /\.desk-wall-toast\b/);
});
