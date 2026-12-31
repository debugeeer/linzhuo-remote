import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import {
  REBOOT_RECONNECT_INITIAL_DELAY_MS,
  REBOOT_RECONNECT_TTL_MS,
  applySystemActionResult,
  buildRebootReconnectPlan,
  canExecuteSystemAction,
  createConfirmMachine,
  evaluatePowerHudState,
} from "./web/system-actions.js";
import { ZH_TO_EN, translateText } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

function makeSession(overrides = {}) {
  return {
    key: "dev-1",
    name: "Studio-PC",
    fingerprint: "a".repeat(64),
    deviceId: "a".repeat(64),
    preset: "qhd",
    hostLink: "wired",
    viewerLink: "wired",
    inputSupported: true,
    localViewOnly: false,
    updating: false,
    updatingNotice: "",
    serviceMode: false,
    systemActionsSupported: true,
    sasSupported: false,
    ...overrides,
  };
}

test("evaluatePowerHudState gates visibility, SAS service badge, and view-only states", () => {
  // Hidden when host supports neither system actions nor SAS.
  const unsupported = evaluatePowerHudState(makeSession({
    systemActionsSupported: false,
    sasSupported: false,
    serviceMode: false,
  }));
  assert.equal(unsupported.visible, false);
  assert.equal(unsupported.showSas, false);
  assert.equal(unsupported.showPowerItems, false);

  // Desktop user mode (Windows): system actions supported, SAS badge warns service is required.
  const userDesktop = evaluatePowerHudState(makeSession({
    hostOS: "windows",
    systemActionsSupported: true,
    sasSupported: false,
    serviceMode: false,
  }));
  assert.equal(userDesktop.visible, true);
  assert.equal(userDesktop.disabled, false);
  assert.equal(userDesktop.isWindowsHost, true);
  assert.equal(userDesktop.showSas, true);
  assert.equal(userDesktop.showSasServiceBadge, true);
  assert.equal(userDesktop.showPowerItems, true);

  // macOS & Linux hosts hide Windows-only SAS completely while keeping Lock/Reboot/Shutdown.
  for (const hostOS of ["darwin", "linux"]) {
    const unixHost = evaluatePowerHudState(makeSession({
      hostOS,
      systemActionsSupported: true,
      sasSupported: false,
      serviceMode: false,
    }));
    assert.equal(unixHost.visible, true, `${hostOS} should keep power menu visible`);
    assert.equal(unixHost.disabled, false);
    assert.equal(unixHost.isWindowsHost, false);
    assert.equal(unixHost.showSas, false, `${hostOS} must hide Windows-only SAS option`);
    assert.equal(unixHost.showSasServiceBadge, false, `${hostOS} must hide SAS service badge`);
    assert.equal(unixHost.showPowerItems, true, `${hostOS} must show Lock/Reboot/Shutdown`);
  }

  // Unattended service mode: SAS badge hidden, all items shown.
  const serviceDesktop = evaluatePowerHudState(makeSession({
    hostOS: "windows",
    systemActionsSupported: true,
    sasSupported: true,
    serviceMode: true,
  }));
  assert.equal(serviceDesktop.visible, true);
  assert.equal(serviceDesktop.disabled, false);
  assert.equal(serviceDesktop.showSas, true);
  assert.equal(serviceDesktop.showSasServiceBadge, false);
  assert.equal(serviceDesktop.showPowerItems, true);

  // Legacy service host with only sasSupported/serviceMode and no power actions.
  const legacySasOnly = evaluatePowerHudState(makeSession({
    systemActionsSupported: false,
    sasSupported: true,
    serviceMode: true,
  }));
  assert.equal(legacySasOnly.visible, true);
  assert.equal(legacySasOnly.showSas, true);
  assert.equal(legacySasOnly.showSasServiceBadge, false);
  assert.equal(legacySasOnly.showPowerItems, false);

  // Host-enforced view-only hides & disables the menu completely.
  const hostViewOnly = evaluatePowerHudState(makeSession({ inputSupported: false }));
  assert.equal(hostViewOnly.visible, false);
  assert.equal(hostViewOnly.disabled, true);

  // Local view-only lock keeps button visible (for discoverability) but disabled + toast-guarded.
  const localLocked = evaluatePowerHudState(makeSession({ localViewOnly: true }));
  assert.equal(localLocked.visible, true);
  assert.equal(localLocked.disabled, true);
  assert.equal(localLocked.blockedReason, "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作");
});

test("canExecuteSystemAction blocks view-only, curtain, updating, and unsupported actions", () => {
  const ready = makeSession();
  assert.deepEqual(canExecuteSystemAction(ready, "sas"), {
    allowed: true,
    action: "sas",
    payload: { type: "sas" },
  });
  assert.deepEqual(canExecuteSystemAction(ready, "lock"), {
    allowed: true,
    action: "lock",
    payload: { type: "system-action", action: "lock" },
  });
  assert.deepEqual(canExecuteSystemAction(ready, "reboot"), {
    allowed: true,
    action: "reboot",
    payload: { type: "system-action", action: "reboot" },
  });
  assert.deepEqual(canExecuteSystemAction(ready, "shutdown"), {
    allowed: true,
    action: "shutdown",
    payload: { type: "system-action", action: "shutdown" },
  });

  // Unknown action rejected.
  assert.equal(canExecuteSystemAction(ready, "hibernate").allowed, false);

  // Local view-only blocks every action.
  const localLocked = makeSession({ localViewOnly: true });
  for (const act of ["sas", "lock", "reboot", "shutdown"]) {
    const res = canExecuteSystemAction(localLocked, act);
    assert.equal(res.allowed, false, `localViewOnly must block ${act}`);
    assert.equal(res.reason, "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作");
  }

  // Curtain active blocks every action with the exact curtain message.
  const curtained = makeSession();
  for (const act of ["sas", "lock", "reboot", "shutdown"]) {
    const res = canExecuteSystemAction(curtained, act, { curtainProtecting: true });
    assert.equal(res.allowed, false, `curtain must block ${act}`);
    assert.equal(res.reason, "使用保密屏时不能执行系统电源操作，请先结束保密屏");
  }

  // SAS-only host allows SAS (host enforces exact policy) and blocks lock/reboot/shutdown.
  const sasOnly = makeSession({ hostOS: "windows", systemActionsSupported: false, sasSupported: true });
  assert.equal(canExecuteSystemAction(sasOnly, "sas").allowed, true);
  assert.equal(canExecuteSystemAction(sasOnly, "lock").allowed, false);
  assert.equal(canExecuteSystemAction(sasOnly, "reboot").allowed, false);
  assert.equal(canExecuteSystemAction(sasOnly, "shutdown").allowed, false);

  // macOS & Linux hosts reject SAS with a clear Windows-only explanation while allowing Lock/Reboot/Shutdown.
  for (const hostOS of ["darwin", "linux"]) {
    const unixHost = makeSession({ hostOS, systemActionsSupported: true, sasSupported: false, serviceMode: false });
    const sasRes = canExecuteSystemAction(unixHost, "sas");
    assert.equal(sasRes.allowed, false, `${hostOS} must reject SAS`);
    assert.equal(sasRes.reason, "唤醒登录界面（Ctrl+Alt+Del）仅支持 Windows 被控端");
    assert.equal(canExecuteSystemAction(unixHost, "lock").allowed, true);
    assert.equal(canExecuteSystemAction(unixHost, "reboot").allowed, true);
    assert.equal(canExecuteSystemAction(unixHost, "shutdown").allowed, true);
  }
});

test("2-step confirmation machine prevents 1-click and accidental double-click reboot/shutdown", () => {
  const m = createConfirmMachine();
  assert.equal(m.pending(), null);

  // Direct actions execute immediately.
  assert.deepEqual(m.select("sas"), { execute: "sas", pending: null });
  assert.deepEqual(m.select("lock"), { execute: "lock", pending: null });

  // 1st click on reboot arms confirmation without executing.
  assert.deepEqual(m.select("reboot"), { execute: null, pending: "reboot" });
  assert.equal(m.pending(), "reboot");

  // Accidental 2nd click on reboot row cancels instead of executing!
  assert.deepEqual(m.select("reboot"), { execute: null, pending: null });
  assert.equal(m.pending(), null);

  // Arm reboot -> switching to shutdown disarms reboot and arms shutdown (no execution).
  assert.deepEqual(m.select("reboot"), { execute: null, pending: "reboot" });
  assert.deepEqual(m.select("shutdown"), { execute: null, pending: "shutdown" });

  // Mismatched confirm("reboot") while shutdown is armed must NOT execute anything.
  assert.deepEqual(m.confirm("reboot"), { execute: null, pending: null });
  assert.equal(m.pending(), null);

  // Explicit 2-step reboot flow: select -> confirm.
  assert.deepEqual(m.select("reboot"), { execute: null, pending: "reboot" });
  assert.deepEqual(m.confirm("reboot"), { execute: "reboot", pending: null });
  assert.equal(m.pending(), null);

  // Explicit 2-step shutdown flow: select -> confirm.
  assert.deepEqual(m.select("shutdown"), { execute: null, pending: "shutdown" });
  assert.deepEqual(m.confirm("shutdown"), { execute: "shutdown", pending: null });

  // Explicit cancel clears armed state.
  assert.deepEqual(m.select("shutdown"), { execute: null, pending: "shutdown" });
  assert.deepEqual(m.cancel(), { execute: null, pending: null });
  assert.equal(m.pending(), null);

  // Confirming without arming never executes.
  assert.deepEqual(m.confirm("shutdown"), { execute: null, pending: null });
});

test("reboot result arms auto-reconnect for LAN hosts and skips ineligible links", () => {
  const now = 1_700_000_000_000;
  const session = makeSession();
  const armed = [];
  const forgotten = [];

  const res = applySystemActionResult(
    session,
    { type: "system-action-result", action: "reboot", ok: true, message: "已收到重启指令，电脑即将重启…" },
    {
      now,
      defaultPreset: "auto",
      wasActive: true,
      armRebootReconnect: (s, plan) => armed.push({ session: s, plan }),
      forgetReconnect: (fp) => forgotten.push(fp),
    },
  );
  assert.equal(res.handled, true);
  assert.equal(res.ok, true);
  assert.equal(res.armedReconnect, true);
  assert.equal(session.updating, true);
  assert.equal(session.updatingNotice, "正在重启 Studio-PC，等待重新上线后自动重连…");
  assert.equal(armed.length, 1);
  assert.deepEqual(armed[0].plan.record, {
    name: "Studio-PC",
    fingerprint: "a".repeat(64),
    preset: "qhd",
    wasActive: true,
    expiresAt: now + REBOOT_RECONNECT_TTL_MS,
    retryAt: now + REBOOT_RECONNECT_INITIAL_DELAY_MS,
    staged: false,
  });

  // Async reboot failure clears updating flag and forgets reconnect entry.
  const failRes = applySystemActionResult(
    session,
    { type: "system-action-result", action: "reboot", ok: false, message: "重启失败：权限不足" },
    { forgetReconnect: (fp) => forgotten.push(fp) },
  );
  assert.equal(failRes.ok, false);
  assert.equal(failRes.isError, true);
  assert.equal(session.updating, false);
  assert.equal(session.updatingNotice, "");
  assert.deepEqual(forgotten, ["a".repeat(64)]);

  // Routed/VPN session cannot auto-reconnect on LAN discovery.
  const vpnPlan = buildRebootReconnectPlan(makeSession({ hostLink: "vpn" }), { now });
  assert.equal(vpnPlan.canReconnect, false);
  assert.equal(vpnPlan.record, null);
  assert.equal(vpnPlan.notice, "正在重启 Studio-PC，请在重启完成后重新连接。");

  // Shutdown ok clears any pending reconnect and does NOT arm auto-reconnect.
  const shutdownSession = makeSession();
  const shutArmed = [];
  const shutForgotten = [];
  const shutRes = applySystemActionResult(
    shutdownSession,
    { type: "system-action-result", action: "shutdown", ok: true, message: "已收到关机指令，电脑即将关机…" },
    {
      armRebootReconnect: (s, p) => shutArmed.push(p),
      forgetReconnect: (fp) => shutForgotten.push(fp),
    },
  );
  assert.equal(shutRes.ok, true);
  assert.equal(shutRes.armedReconnect, false);
  assert.equal(shutArmed.length, 0);
  assert.deepEqual(shutForgotten, ["a".repeat(64)]);
  assert.equal(shutdownSession.updating, true);
  assert.equal(shutdownSession.updatingNotice, "Studio-PC 正在关机。");

  // Lock ok does not touch updating or reconnect state.
  const lockSession = makeSession();
  const lockRes = applySystemActionResult(
    lockSession,
    { type: "system-action-result", action: "lock", ok: true, message: "已锁定远程电脑屏幕" },
  );
  assert.equal(lockRes.ok, true);
  assert.equal(lockRes.isError, false);
  assert.equal(lockRes.toast, "已锁定远程电脑屏幕");
  assert.equal(lockSession.updating, false);
});

test("index.html mounts #hud-power-btn and #hud-power-popover right after #hud-viewonly-btn", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  const viewOnlyIdx = html.indexOf('id="hud-viewonly-btn"');
  const powerSlotIdx = html.indexOf('id="hud-power-slot"');
  const powerBtnIdx = html.indexOf('id="hud-power-btn"');
  const powerPopIdx = html.indexOf('id="hud-power-popover"');
  const curtainBtnIdx = html.indexOf('id="hud-curtain"');

  assert.ok(viewOnlyIdx > 0, "missing #hud-viewonly-btn");
  assert.ok(powerSlotIdx > viewOnlyIdx, "#hud-power-slot must appear after #hud-viewonly-btn");
  assert.ok(powerBtnIdx > powerSlotIdx, "#hud-power-btn must be inside #hud-power-slot");
  assert.ok(powerPopIdx > powerBtnIdx, "#hud-power-popover must follow #hud-power-btn");
  assert.ok(curtainBtnIdx > powerPopIdx, "#hud-power-slot must appear right after #hud-viewonly-btn before #hud-curtain");

  assert.match(html, /id="hud-power-popover"[^>]*role="menu"/);
  assert.match(html, /id="hud-power-sec-security"[^>]*>锁屏与安全</);
  assert.match(html, /id="hud-power-sec-power"[^>]*>电源（需二次确认）</);
  assert.match(html, /data-sys-action="sas"/);
  assert.match(html, /class="hud-power-opt-main">唤醒登录 \/ 安全界面</);
  assert.match(html, /class="hud-power-opt-sub">发送 Windows Ctrl\+Alt\+Del 解锁输入密码或打开任务管理器（不会关机）</);
  assert.match(html, /data-sys-action="lock"/);
  assert.match(html, /class="hud-power-opt-sub">立即锁屏保护隐私（支持 Win \/ macOS \/ Linux）</);
  assert.match(html, /data-sys-action="reboot"/);
  assert.match(html, /class="hud-power-opt-sub">重启后上线自动重连</);
  assert.match(html, /data-sys-action="shutdown"/);
  assert.match(html, /class="hud-power-opt-sub">安全关闭目标电脑电源</);
  assert.match(html, /data-sys-confirm="reboot"[^>]*>确认重启（上线后自动重连）</);
  assert.match(html, /data-sys-confirm="shutdown"[^>]*>确认关机</);
  assert.match(html, /data-sys-cancel="reboot"[^>]*>取消</);
  assert.match(html, /data-sys-cancel="shutdown"[^>]*>取消</);
  assert.match(html, /id="hud-power-sas-badge"[^>]*>需无人值守服务</);

  const appJs = readFileSync(join(here, "web", "app.js"), "utf8");
  assert.match(appJs, /makeSystemActions/);
  assert.match(appJs, /system-action-result/);
  assert.match(appJs, /systemActionsSupported/);
  assert.match(appJs, /sasSupported/);
  assert.match(appJs, /systemActions\.isMenuOpen\(\)/);
});

test("i18n.js provides complete Chinese -> English translations for system & power actions", () => {
  const staticKeys = [
    "系统与电源",
    "远程锁屏、重启、关机与安全注意键",
    "远程锁屏、重启、关机与唤醒登录界面",
    "系统与电源操作",
    "锁屏与安全",
    "唤醒登录 / 安全界面",
    "发送 Windows Ctrl+Alt+Del 解锁输入密码或打开任务管理器（不会关机）",
    "发送 Ctrl+Alt+Del",
    "需无人值守服务",
    "锁定屏幕",
    "立即锁屏保护隐私（支持 Win / macOS / Linux）",
    "电源（需二次确认）",
    "重启电脑",
    "重启后上线自动重连",
    "关闭电脑",
    "安全关闭目标电脑电源",
    "唤醒登录界面（Ctrl+Alt+Del）仅支持 Windows 被控端",
    "确认重启（上线后自动重连）",
    "确认关机",
    "取消",
    "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作",
    "被控端已限制为仅观看，无法执行系统与电源操作",
    "使用保密屏时不能执行系统电源操作，请先结束保密屏",
    "正在执行电源操作，请勿重复提交",
    "已锁定远程电脑屏幕",
    "已收到重启指令，电脑即将重启…",
    "已收到关机指令，电脑即将关机…",
    "发送系统操作指令失败",
  ];
  for (const key of staticKeys) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing ZH_TO_EN key: ${key}`);
    const en = translateText(key, "en");
    assert.notEqual(en, key, `Expected English translation for: ${key}`);
  }

  assert.equal(translateText("锁屏与安全", "en"), "Lock & Security");
  assert.equal(translateText("唤醒登录 / 安全界面", "en"), "Unlock / Security Screen");
  assert.equal(
    translateText("发送 Windows Ctrl+Alt+Del 解锁输入密码或打开任务管理器（不会关机）", "en"),
    "Sends Windows Ctrl+Alt+Del for sign-in or Task Manager (does not shut down)",
  );
  assert.equal(translateText("需无人值守服务", "en"), "Requires Service");
  assert.equal(translateText("立即锁屏保护隐私（支持 Win / macOS / Linux）", "en"), "Lock remote desktop immediately (Win / macOS / Linux)");
  assert.equal(translateText("电源（需二次确认）", "en"), "Power (Confirmation Required)");
  assert.equal(translateText("重启后上线自动重连", "en"), "Auto-reconnects once back online");
  assert.equal(translateText("安全关闭目标电脑电源", "en"), "Safely power off the remote computer");

  assert.equal(
    translateText("正在重启 Studio-PC，等待重新上线后自动重连…", "en"),
    "Restarting Studio-PC, waiting to reconnect automatically…",
  );
  assert.equal(
    translateText("正在重启 Studio-PC，请在重启完成后重新连接。", "en"),
    "Restarting Studio-PC; please reconnect once it is back online.",
  );
  assert.equal(
    translateText("Studio-PC 正在关机。", "en"),
    "Studio-PC is shutting down.",
  );
  assert.equal(
    translateText("锁屏失败：权限不足", "en"),
    "Lock screen failed: 权限不足",
  );
  assert.equal(
    translateText("重启失败：命令超时", "en"),
    "Restart failed: 命令超时",
  );
  assert.equal(
    translateText("关机失败：访问被拒绝", "en"),
    "Shut down failed: 访问被拒绝",
  );
  assert.equal(
    translateText("不支持的系统操作：sleep", "en"),
    "Unsupported system action: sleep",
  );
});
