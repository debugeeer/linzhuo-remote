import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  classifyPreviewKind,
  createFileManager,
  formatDeleteConfirmText,
  formatFileSize,
  formatModTime,
  formatPreviewTooLargeMessage,
  formatTransferProgressPercent,
  formatTransferSpeed,
  isPreviewableEntry,
  parseBreadcrumbs,
  PREVIEW_MAX_IMAGE_BYTES,
  PREVIEW_MAX_TEXT_BYTES,
  sortAndFilterEntries,
} from "./web/file-manager.js";
import { translateText, ZH_TO_EN } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

test("parseBreadcrumbs splits Windows and POSIX paths cleanly", () => {
  assert.deepEqual(parseBreadcrumbs(""), []);
  assert.deepEqual(parseBreadcrumbs("C:\\"), [{ label: "C:", path: "C:\\" }]);
  assert.deepEqual(parseBreadcrumbs("d:\\Users\\Alice\\Desktop"), [
    { label: "D:", path: "D:\\" },
    { label: "Users", path: "D:\\Users" },
    { label: "Alice", path: "D:\\Users\\Alice" },
    { label: "Desktop", path: "D:\\Users\\Alice\\Desktop" },
  ]);
  assert.deepEqual(parseBreadcrumbs("/"), [{ label: "/", path: "/" }]);
  assert.deepEqual(parseBreadcrumbs("/Users/alice/Downloads/"), [
    { label: "/", path: "/" },
    { label: "Users", path: "/Users" },
    { label: "alice", path: "/Users/alice" },
    { label: "Downloads", path: "/Users/alice/Downloads" },
  ]);
});

test("formatFileSize and formatTransferSpeed produce readable human units", () => {
  assert.equal(formatFileSize(1024, true), "—");
  assert.equal(formatFileSize(-1, false), "—");
  assert.equal(formatFileSize(0, false), "0 B");
  assert.equal(formatFileSize(512, false), "512 B");
  assert.equal(formatFileSize(1536, false), "1.5 KB");
  assert.equal(formatFileSize(48.2 * 1024 * 1024, false), "48.2 MB");
  assert.equal(formatFileSize(2.34 * 1024 * 1024 * 1024, false), "2.34 GB");

  assert.equal(formatTransferSpeed(0), "");
  assert.equal(formatTransferSpeed(-5), "");
  assert.equal(formatTransferSpeed(800), "800 B/s");
  assert.equal(formatTransferSpeed(820 * 1024), "820.0 KB/s");
  assert.equal(formatTransferSpeed(48.2 * 1024 * 1024), "48.2 MB/s");
  assert.equal(formatTransferSpeed(1.25 * 1024 * 1024 * 1024), "1.25 GB/s");
});

test("formatModTime formats valid ISO dates and rejects invalid input", () => {
  assert.equal(formatModTime(""), "");
  assert.equal(formatModTime("not-a-date"), "");
  assert.match(formatModTime("2026-12-31T08:15:00Z"), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
});

test("sortAndFilterEntries puts directories first and filters case-insensitively", () => {
  const sample = [
    { name: "notes.txt", isDir: false },
    { name: "zeta-folder", isDir: true },
    { name: "Archive.zip", isDir: false },
    { name: "Alpha-folder", isDir: true },
    { name: "alpha-doc.md", isDir: false },
  ];
  assert.deepEqual(
    sortAndFilterEntries(sample, "").map((e) => e.name),
    ["Alpha-folder", "zeta-folder", "alpha-doc.md", "Archive.zip", "notes.txt"],
  );
  assert.deepEqual(
    sortAndFilterEntries(sample, "ALPHA").map((e) => e.name),
    ["Alpha-folder", "alpha-doc.md"],
  );
  assert.deepEqual(sortAndFilterEntries(null, "abc"), []);
});

test("formatDeleteConfirmText and formatTransferProgressPercent behave accurately", () => {
  assert.equal(formatDeleteConfirmText(3, false), "确认删除所选 3 项？");
  assert.equal(formatDeleteConfirmText(2, true), "确认删除所选 2 项？（含文件夹，将递归删除）");

  assert.equal(formatTransferProgressPercent(null), 0);
  assert.equal(formatTransferProgressPercent({ status: "completed", bytesDone: 0, bytesTotal: 0 }), 100);
  assert.equal(formatTransferProgressPercent({ status: "running", bytesDone: 50, bytesTotal: 200 }), 25);
  assert.equal(formatTransferProgressPercent({ status: "running", bytesDone: 0, bytesTotal: 0, doneFiles: 2, totalFiles: 5 }), 40);
});

test("classifyPreviewKind, isPreviewableEntry, and formatPreviewTooLargeMessage behave safely", () => {
  assert.equal(PREVIEW_MAX_IMAGE_BYTES, 4 * 1024 * 1024);
  assert.equal(PREVIEW_MAX_TEXT_BYTES, 512 * 1024);

  // Safe raster images
  for (const name of ["shot.png", "PHOTO.JPG", "pic.jpeg", "anim.webp", "cat.gif", "bmp.bmp", "app.ico"]) {
    assert.equal(classifyPreviewKind(name), "image", `Expected image for ${name}`);
    assert.equal(isPreviewableEntry({ name, isDir: false }), true, `Expected previewable for ${name}`);
  }

  // Safe UTF-8 text/code/log files (including SVG as text, never inline image/svg+xml)
  for (const name of ["notes.txt", "server.log", "README.md", "config.json", "main.go", "app.mjs", "script.ps1", "icon.svg", "Makefile", "Dockerfile", ".gitignore"]) {
    assert.equal(classifyPreviewKind(name), "text", `Expected text for ${name}`);
    assert.equal(isPreviewableEntry({ name, isDir: false }), true, `Expected previewable for ${name}`);
  }

  // Folders and binary/unsupported files
  assert.equal(classifyPreviewKind({ name: "photo.png", isDir: true }), "");
  assert.equal(isPreviewableEntry({ name: "photo.png", isDir: true }), false);
  for (const name of ["archive.zip", "setup.exe", "manual.pdf", "video.mp4", "raw.bin"]) {
    assert.equal(classifyPreviewKind(name), "", `Expected non-previewable for ${name}`);
    assert.equal(isPreviewableEntry({ name, isDir: false }), false, `Expected non-previewable for ${name}`);
  }
  assert.equal(isPreviewableEntry(null), false);

  // Oversize messages
  assert.equal(
    formatPreviewTooLargeMessage("image", 5 * 1024 * 1024),
    "文件过大（5.0 MB，图片预览上限 4 MB），暂不支持预览，请直接下载",
  );
  assert.equal(
    formatPreviewTooLargeMessage("image"),
    "文件过大（图片预览上限 4 MB），暂不支持预览，请直接下载",
  );
  assert.equal(
    formatPreviewTooLargeMessage("text", 800 * 1024),
    "文件过大（800.0 KB，文本预览上限 512 KB），暂不支持预览，请直接下载",
  );
  assert.equal(
    formatPreviewTooLargeMessage("text"),
    "文件过大（文本预览上限 512 KB），暂不支持预览，请直接下载",
  );
  assert.equal(
    formatPreviewTooLargeMessage(""),
    "文件过大，暂不支持预览，请直接下载",
  );
});

test("createFileManager degrades safely without DOM backdrop", () => {
  const fm = createFileManager({ authKey: "test", backdrop: null });
  assert.equal(fm.isOpen(), false);
  fm.open({ id: "aabbccddeeff", name: "Studio" });
  fm.close();
  assert.equal(fm.isOpen(), false);
});

test("index.html mounts dual-pane file manager controls and i18n covers all labels", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  for (const id of [
    "file-manager-backdrop",
    "file-manager-modal",
    "fm-title",
    "fm-refresh-all",
    "fm-close",
    "fm-local-roots",
    "fm-local-up",
    "fm-local-breadcrumbs",
    "fm-local-select-all",
    "fm-local-search",
    "fm-local-preview",
    "fm-local-mkdir",
    "fm-local-list",
    "fm-upload-btn",
    "fm-download-btn",
    "fm-remote-pane",
    "fm-remote-title",
    "fm-remote-roots",
    "fm-remote-up",
    "fm-remote-breadcrumbs",
    "fm-remote-select-all",
    "fm-remote-search",
    "fm-remote-preview",
    "fm-remote-mkdir",
    "fm-remote-rename",
    "fm-remote-delete",
    "fm-remote-delete-confirm",
    "fm-remote-delete-confirm-btn",
    "fm-remote-list",
    "fm-remote-drop-overlay",
    "fm-transfer-bar",
    "fm-transfer-progress",
    "fm-transfer-cancel",
    "fm-preview-overlay",
    "fm-preview-title",
    "fm-preview-meta",
    "fm-preview-wrap",
    "fm-preview-copy",
    "fm-preview-download",
    "fm-preview-close",
    "fm-preview-image",
    "fm-preview-text",
  ]) {
    assert.match(html, new RegExp(`id="${id}"`), `Missing element #${id} in index.html`);
  }

  // Verify preview overlay & drag-drop overlay live strictly inside #file-manager-modal.
  const modalStart = html.indexOf('id="file-manager-modal"');
  const modalEnd = html.indexOf('id="terminal-backdrop"');
  assert.ok(modalStart > 0 && modalEnd > modalStart, "Expected #file-manager-modal before #terminal-backdrop");
  const modalSection = html.slice(modalStart, modalEnd);
  assert.match(modalSection, /id="fm-preview-overlay"/);
  assert.match(modalSection, /id="fm-remote-drop-overlay"/);

  // Verify host.js keeps device cards clean (single Connect + More trigger, no inline tool buttons)
  // while marking online desktop peers so the More dropdown menu exposes File Manager & Terminal.
  const hostJS = readFileSync(join(here, "web", "host.js"), "utf8");
  assert.doesNotMatch(hostJS, /device-files-btn/);
  assert.doesNotMatch(hostJS, /device-terminal-btn/);
  assert.match(hostJS, /openCardMenu/);
  assert.match(hostJS, /device\.os !== "android" && device\.os !== "ios"/);
  assert.match(hostJS, /device\.paired === true/);
  const deviceLibraryJS = readFileSync(join(here, "web", "device-library.js"), "utf8");
  assert.match(deviceLibraryJS, /文件管理（无画面）/);
  assert.match(deviceLibraryJS, /openCardMenu/);

  // Verify static dictionary entries.
  for (const zh of [
    "文件",
    "本机文件",
    "远端文件",
    "桌面",
    "文档",
    "主目录",
    "根目录",
    "新建文件夹",
    "重命名",
    "删除",
    "确认删除",
    "上传 →",
    "← 下载",
    "全选",
    "筛选当前目录…",
    "上传中",
    "下载中",
    "排队中",
    "已完成",
    "传输失败",
    "机主已关闭文件传输权限",
    "当前目录项目较多，仅显示前 2000 项",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, zh), `Missing ZH_TO_EN entry for ${zh}`);
  }

  // Verify dynamic template translations.
  assert.equal(translateText("文件管理 · Studio-PC（无画面模式）", "en"), "File Manager · Studio-PC (Headless)");
  assert.equal(translateText("远端文件 · Studio-PC", "en"), "Remote Files · Studio-PC");
  assert.equal(translateText("确认删除所选 3 项？", "en"), "Confirm deleting 3 selected items?");
  assert.equal(translateText("确认删除所选 1 项？", "en"), "Confirm deleting 1 selected item?");
  assert.equal(
    translateText("确认删除所选 2 项？（含文件夹，将递归删除）", "en"),
    "Confirm deleting 2 selected items? (Includes folder — recursive delete)",
  );
  assert.equal(translateText("上传 → (4)", "en"), "Upload → (4)");
  assert.equal(translateText("← 下载 (2)", "en"), "← Download (2)");
  assert.equal(translateText("共 15 项", "en"), "15 items");
  assert.equal(translateText("已选 3 项", "en"), "3 selected");

  // Verify static dictionary entries resolve cleanly in English.
  assert.equal(translateText("排队中", "en"), "Queued");
  assert.equal(translateText("已取消", "en"), "Canceled");
  assert.equal(translateText("机主已关闭文件传输权限", "en"), "Host has disabled file transfer");
  assert.equal(translateText("预览", "en"), "Preview");
  assert.equal(translateText("自动换行", "en"), "Word Wrap");
  assert.equal(translateText("复制文本", "en"), "Copy Text");
  assert.equal(translateText("松开即可上传到当前远程目录", "en"), "Drop to upload to current remote folder");
  assert.equal(translateText("文件过大，暂不支持预览，请直接下载", "en"), "File is too large to preview — please download it instead");
  assert.equal(translateText("暂不支持预览此文件类型", "en"), "Preview is not supported for this file type");
  assert.equal(
    translateText("文件过大（5.0 MB，图片预览上限 4 MB），暂不支持预览，请直接下载", "en"),
    "File is too large (5.0 MB; 4 MB image preview limit) — please download it instead",
  );
  assert.equal(translateText("128 行", "en"), "128 lines");
  assert.equal(translateText("1 行", "en"), "1 line");
});
