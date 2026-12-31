import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  KVM_EDGES,
  deduplicateEdges,
  formatKvmStatusLabel,
  formatPeerLinkState,
  normalizeEdgeDelayMs,
} from "./web/kvm-settings.js";
import { translateText, ZH_TO_EN } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

test("deduplicateEdges prevents a device from occupying two edges at once", () => {
  const initial = { right: "aabbccddeeff", top: "112233445566" };

  // Moving aabbccddeeff from right -> left clears right automatically.
  const moved = deduplicateEdges(initial, "left", "AABBCCDDEEFF");
  assert.deepEqual(moved, { left: "aabbccddeeff", top: "112233445566" });

  // Clearing an edge removes only that edge.
  const cleared = deduplicateEdges(moved, "top", "");
  assert.deepEqual(cleared, { left: "aabbccddeeff" });

  // Unknown edge name is safely ignored.
  const ignored = deduplicateEdges(cleared, "diagonal", "999988887777");
  assert.deepEqual(ignored, { left: "aabbccddeeff" });
  assert.deepEqual(KVM_EDGES, ["top", "left", "right", "bottom"]);
});

test("normalizeEdgeDelayMs clamps to supported presets", () => {
  assert.equal(normalizeEdgeDelayMs(0), 0);
  assert.equal(normalizeEdgeDelayMs(10), 0);
  assert.equal(normalizeEdgeDelayMs(50), 50);
  assert.equal(normalizeEdgeDelayMs(120), 120);
  assert.equal(normalizeEdgeDelayMs(500), 120);
  assert.equal(normalizeEdgeDelayMs(-1), 50);
  assert.equal(normalizeEdgeDelayMs("bad"), 50);
});

test("formatKvmStatusLabel and formatPeerLinkState render accurate status pills", () => {
  assert.deepEqual(formatKvmStatusLabel({ enabled: false }), {
    text: "已关闭",
    state: "checking",
  });
  assert.deepEqual(formatKvmStatusLabel({ enabled: true, mode: "local" }), {
    text: "待命 · 当前在本机",
    state: "ok",
  });
  assert.deepEqual(
    formatKvmStatusLabel({ enabled: true, mode: "remote", activeName: "Workstation" }),
    { text: "漫游中 → Workstation", state: "ok" },
  );

  assert.deepEqual(formatPeerLinkState(null, true), { text: "未绑定", state: "idle" });
  assert.deepEqual(formatPeerLinkState({ online: true, linkState: "ready" }, true), {
    text: "已就绪",
    state: "ready",
  });
  assert.deepEqual(formatPeerLinkState({ online: true, linkState: "connecting" }, true), {
    text: "连接中",
    state: "connecting",
  });
  assert.deepEqual(formatPeerLinkState({ online: false, linkState: "offline" }, true), {
    text: "离线",
    state: "offline",
  });
});

test("index.html contains Borderless KVM tab, cross-topology, and i18n translations", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /data-settings-tab="kvm"/);
  assert.match(html, /data-settings-pane="kvm"/);
  assert.match(html, /id="kvm-enabled"/);
  assert.match(html, /id="kvm-return-btn"/);
  assert.match(html, /id="kvm-unsupported-banner"/);
  for (const edge of KVM_EDGES) {
    assert.match(html, new RegExp(`data-kvm-edge-select="${edge}"`));
  }

  for (const zh of [
    "无界漫游",
    "开启无界漫游（纯键鼠跨屏）",
    "屏幕位置布局",
    "边缘防误触停留",
    "跨屏同步文本剪贴板",
    "立即回到本机",
    "待命 · 当前在本机",
    "紧急返回快捷键：Ctrl + Alt + Home 或连按 3 次 Esc",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, zh), `Missing ZH_TO_EN entry for ${zh}`);
  }

  assert.equal(translateText("漫游中 → MacMini", "en"), "Roaming → MacMini");
  assert.equal(translateText("已设置边缘防误触停留为 120 ms。", "en"), "Edge crossing delay set to 120 ms.");
});
