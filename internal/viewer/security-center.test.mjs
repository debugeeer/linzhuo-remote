import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  buildActiveConnectionSummary,
  createLockdownState,
  formatAuditEntry,
  formatCompactTimestamp,
  formatLockdownFeedback,
  formatPolicyBadges,
  formatTrustedPeer,
  transitionLockdownState,
} from "./web/security-center.js";

const here = dirname(fileURLToPath(import.meta.url));

test("buildActiveConnectionSummary renders calm idle state and active breakdowns", () => {
  const calm = buildActiveConnectionSummary({
    activeScreen: 0,
    activeTerminal: 0,
    activeTunnels: 0,
    activeWebShare: 0,
    activeKVM: 0,
    activeAIHub: 0,
    activeTotal: 0,
  });
  assert.equal(calm.isCalm, true);
  assert.equal(calm.activeTotal, 0);
  assert.equal(calm.primaryState, "ok");
  assert.equal(calm.primaryLabel, "当前无远端接入");
  assert.deepEqual(calm.breakdowns, []);

  const active = buildActiveConnectionSummary({
    activeScreen: 1,
    activeTerminal: 2,
    activeTunnels: 1,
    activeWebShare: 1,
    activeKVM: 1,
    activeAIHub: 1,
    activeTotal: 7,
  });
  assert.equal(active.isCalm, false);
  assert.equal(active.activeTotal, 7);
  assert.equal(active.primaryState, "warn");
  assert.equal(active.primaryLabel, "当前活跃连接 · 7");
  assert.deepEqual(
    active.breakdowns.map((b) => b.label),
    ["远程画面 1", "远程终端 2", "端口转发 1", "无线副屏 1", "无界漫游 1", "AI 委派 1"],
  );
});

test("2-step emergency lockdown confirmation state machine blocks accidental execution", () => {
  const idle = createLockdownState();
  assert.equal(idle.phase, "idle");

  // Direct confirm from idle MUST be rejected (no-op).
  assert.equal(transitionLockdownState(idle, "CONFIRM_LOCK"), idle);
  assert.equal(transitionLockdownState(idle, "CONFIRM_DISCONNECT_ONLY"), idle);

  // Step 1: trigger enters inline confirmation.
  const confirming = transitionLockdownState(idle, "TRIGGER");
  assert.equal(confirming.phase, "confirming");

  // Cancel returns cleanly to idle.
  const canceled = transitionLockdownState(confirming, "CANCEL");
  assert.equal(canceled.phase, "idle");

  // Step 2a: confirm disconnect + lock screen.
  const runningLock = transitionLockdownState(confirming, "CONFIRM_LOCK");
  assert.equal(runningLock.phase, "running");
  assert.equal(runningLock.lockScreen, true);
  // Extra trigger while running is ignored.
  assert.equal(transitionLockdownState(runningLock, "TRIGGER"), runningLock);

  const doneLock = transitionLockdownState(runningLock, "SUCCESS", {
    disconnected: 3,
    screenLocked: true,
    lockError: "",
  });
  assert.equal(doneLock.phase, "done");
  assert.equal(doneLock.tone, "ok");
  assert.match(doneLock.message, /已断开 3 项活跃连接并锁定本机屏幕/);

  // Partial failure when lockScreen fails still reports disconnected count + error tone.
  const doneLockFail = transitionLockdownState(runningLock, "SUCCESS", {
    disconnected: 2,
    screenLocked: false,
    lockError: "未在活动控制台会话",
  });
  assert.equal(doneLockFail.phase, "done");
  assert.equal(doneLockFail.tone, "error");
  assert.match(doneLockFail.message, /已断开 2 项活跃连接，但锁屏失败：未在活动控制台会话/);

  // Step 2b: confirm disconnect-only (without locking screen).
  const runningOnly = transitionLockdownState(confirming, "CONFIRM_DISCONNECT_ONLY");
  assert.equal(runningOnly.phase, "running");
  assert.equal(runningOnly.lockScreen, false);

  const doneOnly = transitionLockdownState(runningOnly, "SUCCESS", {
    disconnected: 1,
    screenLocked: false,
  });
  assert.equal(doneOnly.phase, "done");
  assert.equal(doneOnly.tone, "ok");
  assert.equal(doneOnly.message, "已断开 1 项活跃连接（未锁屏）。");

  // Network/API error path.
  const failed = transitionLockdownState(runningLock, "FAIL", { error: "服务超时" });
  assert.equal(failed.phase, "error");
  assert.equal(failed.tone, "error");
  assert.equal(failed.message, "服务超时");

  // Can re-trigger from done/error, or reset cleanly.
  assert.equal(transitionLockdownState(doneOnly, "TRIGGER").phase, "confirming");
  assert.equal(transitionLockdownState(failed, "RESET").phase, "idle");
});

test("formatAuditEntry, formatTrustedPeer, formatPolicyBadges, and formatLockdownFeedback format cleanly", () => {
  const now = new Date("2026-12-31T10:00:00Z");

  const screenEv = formatAuditEntry(
    {
      time: "2026-12-31T09:15:30Z",
      kind: "screen",
      peer: "192.168.10.5",
      action: "session_start",
      outcome: "ok",
      detail: "远程桌面控制",
    },
    now,
  );
  assert.equal(screenEv.kindLabel, "画面");
  assert.equal(screenEv.actionLabel, "远程接入开始");
  assert.equal(screenEv.outcomeState, "ok");
  assert.equal(screenEv.outcomeLabel, "成功");
  assert.equal(screenEv.peerText, "192.168.10.5");
  assert.ok(screenEv.timeText.length > 0);

  const mcpBlocked = formatAuditEntry(
    {
      time: "2026-12-30T10:00:00Z",
      kind: "mcp",
      peer: "Claude",
      action: "capture_screen",
      outcome: "blocked",
      detail: "隐私保护已拦截",
    },
    now,
  );
  assert.equal(mcpBlocked.kindLabel, "AI 枢纽");
  assert.equal(mcpBlocked.actionLabel, "AI 截屏查看");
  assert.equal(mcpBlocked.outcomeState, "warn");
  assert.equal(mcpBlocked.outcomeLabel, "已拦截");

  const lockdownErr = formatAuditEntry(
    {
      time: "2026-12-31T09:30:00Z",
      kind: "lockdown",
      peer: "local",
      action: "emergency_lockdown",
      outcome: "error",
      detail: "锁屏失败",
    },
    now,
  );
  assert.equal(lockdownErr.kindLabel, "紧急锁定");
  assert.equal(lockdownErr.actionLabel, "紧急断开与锁屏");
  assert.equal(lockdownErr.outcomeState, "error");
  assert.equal(lockdownErr.outcomeLabel, "失败");

  const peer = formatTrustedPeer(
    {
      id: "aabbccddeeff112233",
      name: "Office-Mac",
      address: "192.168.1.9",
      lastSeen: "2026-12-31T09:10:00Z",
    },
    now,
  );
  assert.equal(peer.shortId, "aabbccddeeff");
  assert.equal(peer.name, "Office-Mac");
  assert.equal(peer.address, "192.168.1.9");
  assert.ok(peer.lastSeenText.length > 0);

  const fallbackPeer = formatTrustedPeer({ id: "1234567890ab" }, now);
  assert.equal(fallbackPeer.name, "已记住设备 1234567890ab");

  const tags = formatPolicyBadges({
    mode: "strict",
    viewOnly: true,
    denyFiles: true,
    denyLogs: true,
    denyUpdate: true,
    allowTerminal: true,
    allowTunnels: false,
  });
  assert.deepEqual(
    tags.map((t) => t.text),
    ["每次确认或配对链接", "仅观看", "已禁文件传输", "已禁诊断日志", "已禁远程更新", "已开远程终端", "已关端口转发"],
  );

  assert.equal(formatLockdownFeedback({ disconnected: 0, screenLocked: true }, true), "已锁定本机屏幕（当前无活跃远端连接）。");
  assert.equal(formatLockdownFeedback({ disconnected: 0, screenLocked: false }, false), "当前无活跃连接，已完成安全清理（未锁屏）。");
  assert.equal(formatCompactTimestamp("not-a-date", now), "");
});

test("index.html wires Security & Trust Overview card at top of #settings-panel-host while preserving existing controls", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  const accessJS = readFileSync(join(here, "web", "access-settings.js"), "utf8");

  assert.match(html, /<link rel="stylesheet" href="\/security-center\.css">/);

  const panelIdx = html.indexOf('id="settings-panel-host"');
  const cardIdx = html.indexOf('id="security-trust-card"');
  const networkIdx = html.indexOf('id="host-network-card"');
  assert.ok(panelIdx > 0, "missing #settings-panel-host");
  assert.ok(cardIdx > panelIdx, "#security-trust-card must be inside #settings-panel-host");
  assert.ok(cardIdx < networkIdx, "#security-trust-card must appear at the TOP of #settings-panel-host before #host-network-card");

  for (const id of [
    "security-status-pills",
    "security-active-pill",
    "security-trusted-pill",
    "security-trusted-details",
    "security-trusted-list",
    "security-audit-details",
    "security-audit-list",
    "security-audit-refresh-btn",
    "security-emergency-bar",
    "security-lockdown-trigger",
    "security-lockdown-confirm",
    "security-lockdown-confirm-lock",
    "security-lockdown-confirm-only",
    "security-lockdown-cancel",
    // Existing host controls preserved 100%
    "host-network-card",
    "remembered-controllers-row",
    "forget-controllers",
    "host-tools-policy-card",
    "host-allow-terminal",
    "host-allow-tunnel",
  ]) {
    assert.match(html, new RegExp(`id="${id}"`), `missing #${id}`);
  }

  assert.match(html, /断开全部连接并锁屏/);
  assert.match(html, /确认断开并锁屏/);
  assert.match(html, /仅断开全部（不锁屏）/);
  assert.match(accessJS, /import \{ mountSecurityCenter \} from "\.\/security-center\.js"/);
  assert.match(accessJS, /mountSecurityCenter\(/);
});
