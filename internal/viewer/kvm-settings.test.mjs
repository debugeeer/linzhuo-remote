import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  KVM_EDGES,
  KVM_EDGE_DELAYS,
  KVM_MODIFIERS,
  deduplicateEdges,
  formatKvmPeerOption,
  formatKvmStatusLabel,
  formatPeerLinkState,
  matchKvmRemoteConflict,
  normalizeEdgeDelayMs,
  normalizeRequireModifier,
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
  assert.deepEqual(KVM_EDGE_DELAYS, [0, 50, 120, 220]);
  assert.deepEqual(KVM_MODIFIERS, ["none", "ctrl", "alt"]);
});

test("normalizeEdgeDelayMs and normalizeRequireModifier clamp to supported presets", () => {
  assert.equal(normalizeEdgeDelayMs(0), 0);
  assert.equal(normalizeEdgeDelayMs(10), 0);
  assert.equal(normalizeEdgeDelayMs(50), 50);
  assert.equal(normalizeEdgeDelayMs(120), 120);
  assert.equal(normalizeEdgeDelayMs(220), 220);
  assert.equal(normalizeEdgeDelayMs(500), 220);
  assert.equal(normalizeEdgeDelayMs(-1), 120);
  assert.equal(normalizeEdgeDelayMs("bad"), 120);

  assert.equal(normalizeRequireModifier("none"), "none");
  assert.equal(normalizeRequireModifier("CTRL"), "ctrl");
  assert.equal(normalizeRequireModifier(" alt "), "alt");
  assert.equal(normalizeRequireModifier("shift"), "none");
  assert.equal(normalizeRequireModifier(""), "none");
});

test("formatKvmStatusLabel, formatKvmPeerOption, and formatPeerLinkState render accurate pills", () => {
  assert.deepEqual(formatKvmStatusLabel({ enabled: false }), {
    text: "已关闭",
    state: "checking",
  });
  assert.deepEqual(formatKvmStatusLabel({ enabled: true, paused: true, mode: "local" }), {
    text: "已暂停 (Ctrl+Alt+P 恢复)",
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

  assert.equal(formatKvmPeerOption({ id: "aabbccddeeff", name: "eagle", paired: true, online: true }), "eagle · 已配对");
  assert.equal(formatKvmPeerOption({ id: "aabbccddeeff", name: "eagle", paired: true, online: false }), "eagle · 已配对（离线）");
  assert.equal(formatKvmPeerOption({ id: "112233445566", name: "pc2", paired: false, trustedLan: true, online: true }), "pc2 · 局域网");

  assert.deepEqual(formatPeerLinkState(null, true), { text: "未绑定", state: "idle" });
  assert.deepEqual(formatPeerLinkState({ online: true, trustedLan: true, paired: false }, false), {
    text: "局域网 · 在线",
    state: "idle",
  });
  assert.deepEqual(formatPeerLinkState({ online: true, linkState: "ready" }, true), {
    text: "已就绪",
    state: "ready",
  });
  assert.deepEqual(formatPeerLinkState({ online: true, linkState: "connecting" }, true), {
    text: "连接中",
    state: "connecting",
  });
  assert.deepEqual(
    formatPeerLinkState({ online: false, linkState: "offline", lastError: "此操作需要机主配对链接，或在目标设备上先通过「允许并记住」授权" }, true),
    { text: "需授权", state: "offline" },
  );
  assert.deepEqual(formatPeerLinkState({ online: false, linkState: "offline" }, true), {
    text: "离线",
    state: "offline",
  });
});

test("matchKvmRemoteConflict detects same-peer conflict only when remote window is visible and KVM is active", () => {
  const fullFP = "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899";
  const kvmRemote = { enabled: true, paused: false, mode: "remote", activeDeviceId: "aabbccddeeff", activeName: "pc2" };
  const session = { deviceId: fullFP, fingerprint: fullFP, name: "pc2" };

  assert.deepEqual(matchKvmRemoteConflict(kvmRemote, session, true), {
    conflict: true,
    deviceId: "aabbccddeeff",
    name: "pc2",
  });
  // Hidden remote window -> no conflict.
  assert.equal(matchKvmRemoteConflict(kvmRemote, session, false).conflict, false);
  // Paused KVM -> no conflict.
  assert.equal(matchKvmRemoteConflict({ ...kvmRemote, paused: true }, session, true).conflict, false);
  // Different peer -> no conflict.
  assert.equal(
    matchKvmRemoteConflict(kvmRemote, { deviceId: "1122334455667788", name: "pc3" }, true).conflict,
    false,
  );
});

test("index.html contains Borderless KVM 4-layer anti-mis-trigger UI in topbar tools modal and i18n translations", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="open-tools-menu"/);
  assert.match(html, /data-tool-action="kvm"/);
  assert.match(html, /data-tool-pane="kvm"/);
  assert.match(html, /data-settings-pane="kvm"/);
  assert.doesNotMatch(html, /data-settings-tab="kvm"/);
  assert.match(html, /id="kvm-enabled"/);
  assert.match(html, /id="kvm-corner-dead-zone"/);
  assert.match(html, /id="kvm-block-dragging"/);
  assert.match(html, /id="kvm-pause-btn"/);
  assert.match(html, /id="kvm-return-btn"/);
  assert.match(html, /id="kvm-unsupported-banner"/);
  assert.match(html, /来自 Windows \/ macOS 主控的跨屏键鼠/);
  assert.match(html, /class="kvm-link-error"/);
  for (const edge of KVM_EDGES) {
    assert.match(html, new RegExp(`data-kvm-edge-select="${edge}"`));
  }
  for (const mod of KVM_MODIFIERS) {
    assert.match(html, new RegExp(`data-kvm-modifier="${mod}"`));
  }
  for (const delay of KVM_EDGE_DELAYS) {
    assert.match(html, new RegExp(`data-kvm-delay="${delay}"`));
  }

  for (const zh of [
    "无界漫游",
    "开启无界漫游（纯键鼠跨屏）",
    "屏幕位置布局",
    "跨屏触发方式",
    "直接撞边",
    "按住 Ctrl 撞边",
    "按住 Alt 撞边",
    "边缘防误触停留",
    "120 ms 推荐",
    "四角防误触死区（避开开始菜单与关闭按钮）",
    "拖拽窗口/选字时不跨屏",
    "跨屏同步文本剪贴板",
    "暂停漫游 (Ctrl+Alt+P)",
    "恢复漫游 (Ctrl+Alt+P)",
    "已暂停 (Ctrl+Alt+P 恢复)",
    "立即回到本机",
    "待命 · 当前在本机",
    "紧急返回快捷键：Ctrl + Alt + Home 或连按 3 次 Esc",
    "当前系统暂不支持作为无界漫游主控端；本机仍可保持开启被控，作为被控漫游目标接收来自 Windows / macOS 主控的跨屏键鼠。",
    "需要在「系统设置 → 隐私与安全性 → 辅助功能」中授予邻桌权限后，才能将此 Mac 作为无界漫游主控端",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, zh), `Missing ZH_TO_EN entry for ${zh}`);
  }

  assert.equal(translateText("漫游中 → MacMini", "en"), "Roaming → MacMini");
  assert.equal(translateText("已设置边缘防误触停留为 120 ms。", "en"), "Edge crossing delay set to 120 ms.");
  assert.equal(translateText("pc2 · 局域网", "en"), "pc2 · LAN");
  assert.equal(translateText("eagle · 已配对", "en"), "eagle · Paired");
  assert.equal(
    translateText("无界漫游已将键鼠切至 pc2，避免与当前远控窗口冲突；按 Ctrl+Alt+Home 或连按 3 次 Esc 立即回到本机", "en"),
    "Borderless KVM switched input to pc2 to avoid conflict with this remote window; press Ctrl+Alt+Home or triple-tap Esc to return",
  );
});
