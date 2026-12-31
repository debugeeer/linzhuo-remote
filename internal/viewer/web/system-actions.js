// Remote HUD system & power actions (Ctrl+Alt+Del, lock screen, reboot, shutdown)
// with capability gating, view-only protection, 2-step inline confirmation for
// destructive power actions, and automatic reboot reconnect handoff.

import { isHostViewOnly, isLocalViewOnly } from "./view-only.js";

export const SYSTEM_ACTIONS = Object.freeze(["sas", "lock", "reboot", "shutdown"]);
export const CONFIRM_REQUIRED_ACTIONS = Object.freeze(["reboot", "shutdown"]);
export const REBOOT_RECONNECT_TTL_MS = 300_000;
export const REBOOT_RECONNECT_INITIAL_DELAY_MS = 8_000;

export function evaluatePowerHudState(session) {
  if (!session) {
    return {
      visible: false,
      disabled: true,
      blockedReason: "正在等待连接就绪",
      systemActionsSupported: false,
      sasSupported: false,
      isWindowsHost: false,
      showSas: false,
      showSasServiceBadge: false,
      showPowerItems: false,
    };
  }
  const hostViewOnly = isHostViewOnly(session);
  const localViewOnly = isLocalViewOnly(session);
  const systemActionsSupported = session.systemActionsSupported === true;
  const sasSupported = session.sasSupported === true || session.serviceMode === true;
  const isWindowsHost = !session.hostOS || String(session.hostOS).trim().toLowerCase() === "windows";
  const visible = !hostViewOnly && (systemActionsSupported || sasSupported);
  const showSas = visible && (isWindowsHost || sasSupported);

  let disabled = false;
  let blockedReason = "";
  if (hostViewOnly) {
    disabled = true;
    blockedReason = "被控端已限制为仅观看，无法执行系统与电源操作";
  } else if (localViewOnly) {
    disabled = true;
    blockedReason = "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作";
  } else if (session.updating) {
    disabled = true;
    blockedReason = "被控端正在重启，请稍候";
  }

  return {
    visible,
    disabled,
    blockedReason,
    systemActionsSupported,
    sasSupported,
    isWindowsHost,
    showSas,
    showSasServiceBadge: showSas && !sasSupported,
    showPowerItems: visible && systemActionsSupported,
  };
}

export function canExecuteSystemAction(session, action, { curtainProtecting = false } = {}) {
  if (!session) {
    return { allowed: false, reason: "正在等待连接就绪" };
  }
  if (isHostViewOnly(session)) {
    return { allowed: false, reason: "被控端已限制为仅观看，无法执行系统与电源操作" };
  }
  if (isLocalViewOnly(session)) {
    return { allowed: false, reason: "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作" };
  }
  if (session.updating) {
    return { allowed: false, reason: "被控端正在重启，请稍候" };
  }
  if (curtainProtecting || (session.curtain && session.curtain.state && session.curtain.state !== "off")) {
    return { allowed: false, reason: "使用保密屏时不能执行系统电源操作，请先结束保密屏" };
  }

  const normalized = typeof action === "string" ? action.trim().toLowerCase() : "";
  if (normalized === "sas") {
    const isWindowsHost = !session.hostOS || String(session.hostOS).trim().toLowerCase() === "windows";
    const sasSupported = session.sasSupported === true || session.serviceMode === true;
    if (!isWindowsHost && !sasSupported) {
      return { allowed: false, reason: "唤醒登录界面（Ctrl+Alt+Del）仅支持 Windows 被控端" };
    }
    const visible = session.systemActionsSupported === true || sasSupported;
    if (!visible) {
      return { allowed: false, reason: "当前被控端未开启远程系统与电源操作" };
    }
    return { allowed: true, action: "sas", payload: { type: "sas" } };
  }
  if (normalized === "lock" || normalized === "reboot" || normalized === "shutdown") {
    if (session.systemActionsSupported !== true) {
      return { allowed: false, reason: "当前被控端不支持此系统电源操作" };
    }
    return { allowed: true, action: normalized, payload: { type: "system-action", action: normalized } };
  }
  return { allowed: false, reason: "不支持的系统操作" };
}

// 2-step confirmation state machine. Destructive actions ("reboot", "shutdown")
// NEVER execute on select(); they only execute when explicitly confirmed via
// confirm(action) while armed for that exact action.
export function createConfirmMachine() {
  let pending = null;

  return {
    pending() {
      return pending;
    },
    select(action) {
      const normalized = typeof action === "string" ? action.trim().toLowerCase() : "";
      if (normalized === "sas" || normalized === "lock") {
        pending = null;
        return { execute: normalized, pending: null };
      }
      if (CONFIRM_REQUIRED_ACTIONS.includes(normalized)) {
        // Clicking the same destructive row again cancels rather than confirming,
        // so an accidental double-click can never reboot or shut down a host.
        pending = pending === normalized ? null : normalized;
        return { execute: null, pending };
      }
      pending = null;
      return { execute: null, pending: null };
    },
    confirm(action) {
      const normalized = typeof action === "string" ? action.trim().toLowerCase() : "";
      if (pending && pending === normalized && CONFIRM_REQUIRED_ACTIONS.includes(normalized)) {
        pending = null;
        return { execute: normalized, pending: null };
      }
      pending = null;
      return { execute: null, pending: null };
    },
    cancel() {
      pending = null;
      return { execute: null, pending: null };
    },
  };
}

export function buildRebootReconnectPlan(session, {
  defaultPreset = "auto",
  wasActive = true,
  now = Date.now(),
  ttlMs = REBOOT_RECONNECT_TTL_MS,
  initialDelayMs = REBOOT_RECONNECT_INITIAL_DELAY_MS,
  curtainProtecting = false,
} = {}) {
  const name = session?.name || "远程设备";
  const routed = [session?.viewerLink, session?.hostLink].some(
    (link) => link === "vpn" || link === "routed",
  );
  const canReconnect = Boolean(
    session &&
    !curtainProtecting &&
    session.fingerprint &&
    !routed &&
    (!session.deviceId || session.deviceId === session.fingerprint),
  );
  const notice = canReconnect
    ? `正在重启 ${name}，等待重新上线后自动重连…`
    : `正在重启 ${name}，请在重启完成后重新连接。`;

  const record = canReconnect
    ? {
        name,
        fingerprint: session.fingerprint,
        preset: session.preset || defaultPreset,
        wasActive: Boolean(wasActive),
        expiresAt: now + ttlMs,
        retryAt: now + initialDelayMs,
        staged: false,
      }
    : null;

  return { canReconnect, notice, record };
}

export function applySystemActionResult(session, message, hooks = {}) {
  if (!session || !message || message.type !== "system-action-result") {
    return { handled: false, ok: false, toast: "", isError: false, armedReconnect: false };
  }
  const action = typeof message.action === "string" ? message.action.trim().toLowerCase() : "";
  const ok = message.ok === true;
  const msg = typeof message.message === "string" ? message.message.trim() : "";

  if (action === "reboot") {
    if (ok) {
      const plan = buildRebootReconnectPlan(session, {
        defaultPreset: hooks.defaultPreset || "auto",
        wasActive: hooks.wasActive !== false,
        now: typeof hooks.now === "number" ? hooks.now : Date.now(),
        curtainProtecting: Boolean(hooks.curtainProtecting),
      });
      session.updating = true;
      session.updatingNotice = plan.notice;
      if (plan.canReconnect && plan.record) {
        hooks.armRebootReconnect?.(session, plan);
      }
      return {
        handled: true,
        ok: true,
        toast: plan.notice,
        isError: false,
        armedReconnect: plan.canReconnect,
        plan,
      };
    }
    session.updating = false;
    session.updatingNotice = "";
    if (session.fingerprint) {
      hooks.forgetReconnect?.(session.fingerprint);
    }
    return {
      handled: true,
      ok: false,
      toast: msg || "重启失败",
      isError: true,
      armedReconnect: false,
    };
  }

  if (action === "shutdown") {
    if (ok) {
      if (session.fingerprint) {
        hooks.forgetReconnect?.(session.fingerprint);
      }
      const notice = `${session.name || "远程设备"} 正在关机。`;
      session.updating = true;
      session.updatingNotice = notice;
      return {
        handled: true,
        ok: true,
        toast: msg || notice,
        isError: false,
        armedReconnect: false,
      };
    }
    session.updating = false;
    session.updatingNotice = "";
    return {
      handled: true,
      ok: false,
      toast: msg || "关机失败",
      isError: true,
      armedReconnect: false,
    };
  }

  return {
    handled: true,
    ok,
    toast: msg || (ok ? "已锁定远程电脑屏幕" : "发送系统操作指令失败"),
    isError: !ok,
    armedReconnect: false,
  };
}

export function makeSystemActions({
  current,
  send,
  ready,
  release,
  toast,
  showBanner,
  log,
  isCurtainProtecting,
  armRebootReconnect,
  forgetReconnect,
  getDefaultPreset,
  onMenuToggle,
}) {
  const slot = document.getElementById("hud-power-slot");
  const btn = document.getElementById("hud-power-btn");
  const popover = document.getElementById("hud-power-popover");
  const secSecurity = document.getElementById("hud-power-sec-security");
  const sasBtn = document.getElementById("hud-power-sas");
  const sasBadge = document.getElementById("hud-power-sas-badge");
  const lockBtn = document.getElementById("hud-power-lock");
  const divider = document.getElementById("hud-power-divider");
  const secPower = document.getElementById("hud-power-sec-power");
  const rebootGroup = popover?.querySelector('[data-sys-group="reboot"]') || null;
  const shutdownGroup = popover?.querySelector('[data-sys-group="shutdown"]') || null;
  const rebootBtn = document.getElementById("hud-power-reboot");
  const shutdownBtn = document.getElementById("hud-power-shutdown");
  const confirmRebootBox = document.getElementById("hud-power-confirm-reboot");
  const confirmShutdownBox = document.getElementById("hud-power-confirm-shutdown");

  const confirmMachine = createConfirmMachine();

  function syncConfirmUI() {
    const armed = confirmMachine.pending();
    if (confirmRebootBox) {
      confirmRebootBox.hidden = armed !== "reboot";
    }
    if (confirmShutdownBox) {
      confirmShutdownBox.hidden = armed !== "shutdown";
    }
    if (rebootBtn) {
      rebootBtn.dataset.armed = String(armed === "reboot");
      rebootBtn.setAttribute("aria-expanded", String(armed === "reboot"));
    }
    if (shutdownBtn) {
      shutdownBtn.dataset.armed = String(armed === "shutdown");
      shutdownBtn.setAttribute("aria-expanded", String(armed === "shutdown"));
    }
  }

  function isMenuOpen() {
    return Boolean(popover && !popover.hidden);
  }

  function closeMenu() {
    confirmMachine.cancel();
    syncConfirmUI();
    if (!popover || !btn) {
      return;
    }
    const wasOpen = !popover.hidden;
    popover.hidden = true;
    btn.setAttribute("aria-expanded", "false");
    if (wasOpen && typeof onMenuToggle === "function") {
      onMenuToggle(false);
    }
  }

  function openMenu() {
    if (!popover || !btn) {
      return;
    }
    release?.();
    confirmMachine.cancel();
    syncConfirmUI();
    popover.hidden = false;
    btn.setAttribute("aria-expanded", "true");
    if (typeof onMenuToggle === "function") {
      onMenuToggle(true);
    }
    requestAnimationFrame(() => {
      if (!popover.hidden && typeof popover.scrollIntoView === "function") {
        popover.scrollIntoView({ block: "nearest", behavior: "smooth" });
      }
    });
  }

  function render() {
    const session = current?.();
    const state = evaluatePowerHudState(session);

    if (slot) {
      slot.hidden = !state.visible;
    }
    if (btn) {
      btn.hidden = !state.visible;
      btn.setAttribute("aria-disabled", String(state.disabled));
      btn.dataset.disabled = String(state.disabled);
      btn.title = state.disabled && state.blockedReason
        ? state.blockedReason
        : "远程锁屏、重启、关机与唤醒登录界面";
    }
    if (secSecurity) {
      secSecurity.hidden = !(state.showSas || state.showPowerItems);
    }
    if (sasBtn) {
      sasBtn.hidden = !state.showSas;
    }
    if (sasBadge) {
      sasBadge.hidden = !state.showSasServiceBadge;
    }
    if (lockBtn) {
      lockBtn.hidden = !state.showPowerItems;
    }
    if (divider) {
      divider.hidden = !state.showPowerItems;
    }
    if (secPower) {
      secPower.hidden = !state.showPowerItems;
    }
    if (rebootGroup) {
      rebootGroup.hidden = !state.showPowerItems;
    }
    if (shutdownGroup) {
      shutdownGroup.hidden = !state.showPowerItems;
    }
    if (!state.visible || state.disabled) {
      closeMenu();
    }
  }

  function dispatchAction(action) {
    const session = current?.();
    const curtainProtecting = Boolean(isCurtainProtecting?.(session));
    const check = canExecuteSystemAction(session, action, { curtainProtecting });
    if (!check.allowed) {
      toast?.(check.reason, true, 4500);
      return;
    }
    if (!ready?.(session) || session.control?.readyState !== "open") {
      toast?.("正在等待连接就绪", true, 3500);
      return;
    }
    release?.();
    if (!send?.(session.control, check.payload)) {
      toast?.(action === "sas" ? "发送 Ctrl+Alt+Del 失败" : "发送系统操作指令失败", true, 4500);
      return;
    }
    log?.("power", `sent system action=${action}`, session.name);
    closeMenu();
    if (action === "sas") {
      toast?.("已向被控端发出 Ctrl+Alt+Del 请求", false, 2600);
    }
  }

  if (btn) {
    btn.addEventListener("click", (event) => {
      event.stopPropagation();
      const session = current?.();
      const state = evaluatePowerHudState(session);
      if (!state.visible) {
        closeMenu();
        return;
      }
      if (state.disabled) {
        closeMenu();
        if (state.blockedReason) {
          toast?.(state.blockedReason, true, 4000);
        }
        return;
      }
      if (isMenuOpen()) {
        closeMenu();
      } else {
        openMenu();
      }
    });
  }

  if (popover) {
    popover.addEventListener("click", (event) => {
      event.stopPropagation();
      const target = event.target instanceof Element ? event.target : null;
      if (!target) return;

      const cancelEl = target.closest("[data-sys-cancel]");
      if (cancelEl) {
        confirmMachine.cancel();
        syncConfirmUI();
        return;
      }

      const confirmEl = target.closest("[data-sys-confirm]");
      if (confirmEl) {
        const action = confirmEl.getAttribute("data-sys-confirm") || "";
        const step = confirmMachine.confirm(action);
        syncConfirmUI();
        if (step.execute) {
          dispatchAction(step.execute);
        }
        return;
      }

      const actionEl = target.closest("[data-sys-action]");
      if (actionEl) {
        const action = actionEl.getAttribute("data-sys-action") || "";
        const session = current?.();
        const curtainProtecting = Boolean(isCurtainProtecting?.(session));
        const check = canExecuteSystemAction(session, action, { curtainProtecting });
        if (!check.allowed) {
          toast?.(check.reason, true, 4500);
          return;
        }
        const step = confirmMachine.select(action);
        syncConfirmUI();
        if (step.execute) {
          dispatchAction(step.execute);
        } else if (step.pending) {
          const box = step.pending === "reboot" ? confirmRebootBox : confirmShutdownBox;
          if (box && typeof box.scrollIntoView === "function") {
            requestAnimationFrame(() => box.scrollIntoView({ block: "nearest", behavior: "smooth" }));
          }
        }
      }
    });

    popover.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        if (confirmMachine.pending()) {
          confirmMachine.cancel();
          syncConfirmUI();
          return;
        }
        closeMenu();
        btn?.focus();
      }
    });
  }

  return {
    isMenuOpen,
    closeMenu,
    render,
    handleEscape() {
      if (!isMenuOpen()) {
        return false;
      }
      if (confirmMachine.pending()) {
        confirmMachine.cancel();
        syncConfirmUI();
        return true;
      }
      closeMenu();
      btn?.focus();
      return true;
    },
    receive(session, message) {
      const outcome = applySystemActionResult(session, message, {
        defaultPreset: getDefaultPreset?.() || "auto",
        wasActive: session === current?.(),
        curtainProtecting: Boolean(isCurtainProtecting?.(session)),
        armRebootReconnect,
        forgetReconnect,
      });
      if (!outcome.handled) {
        return false;
      }
      const action = typeof message?.action === "string" ? message.action : "";
      log?.("power", `system-action-result action=${action} ok=${outcome.ok} msg=${outcome.toast}`, session?.name || "", outcome.isError ? "warn" : "info");
      if (outcome.toast) {
        const isCurrent = session === current?.();
        if (isCurrent) {
          toast?.(outcome.toast, outcome.isError, outcome.isError ? 6500 : (action === "reboot" || action === "shutdown" ? 6000 : 3200));
        }
        if ((action === "reboot" || action === "shutdown") && outcome.ok) {
          showBanner?.(outcome.toast);
        }
      }
      if (session === current?.()) {
        render();
      }
      return true;
    },
    dispose(session) {
      if (session === current?.()) {
        closeMenu();
      }
    },
  };
}
