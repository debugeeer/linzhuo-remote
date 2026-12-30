// Pure view-only state and gating helpers shared by app.js and unit tests.
// Distinguishes host-enforced view-only (session.inputSupported === false) from
// the controller's local anti-misclick lock (session.localViewOnly === true).

export function isHostViewOnly(session) {
  return Boolean(session && session.inputSupported === false);
}

export function isLocalViewOnly(session) {
  return Boolean(session && session.localViewOnly === true);
}

export function isEffectiveViewOnly(session) {
  return isHostViewOnly(session) || isLocalViewOnly(session);
}

export function canToggleLocalViewOnly(session) {
  return Boolean(session && !isHostViewOnly(session));
}

export function setLocalViewOnly(session, enabled) {
  if (!session) {
    return {
      changed: false,
      localViewOnly: false,
      effectiveViewOnly: false,
      hostEnforced: false,
    };
  }
  if (isHostViewOnly(session)) {
    return {
      changed: false,
      localViewOnly: isLocalViewOnly(session),
      effectiveViewOnly: true,
      hostEnforced: true,
    };
  }
  const next = Boolean(enabled);
  const prev = isLocalViewOnly(session);
  session.localViewOnly = next;
  return {
    changed: next !== prev,
    localViewOnly: next,
    effectiveViewOnly: next,
    hostEnforced: false,
  };
}

export function toggleLocalViewOnly(session) {
  return setLocalViewOnly(session, !isLocalViewOnly(session));
}

export function describeViewOnlyButton(session) {
  if (isHostViewOnly(session)) {
    return {
      disabled: true,
      pressed: true,
      enforced: true,
      pillText: "远端限制",
      title: "被控端已限制为仅观看，无法在主控端开启键鼠控制",
      badgeVisible: true,
    };
  }
  if (isLocalViewOnly(session)) {
    return {
      disabled: false,
      pressed: true,
      enforced: false,
      pillText: "已开",
      title: "当前处于仅观看模式，点击恢复键鼠控制",
      badgeVisible: true,
    };
  }
  return {
    disabled: false,
    pressed: false,
    enforced: false,
    pillText: "已关",
    title: "开启仅观看模式（防误触，暂停键鼠输入与剪贴板推送）",
    badgeVisible: false,
  };
}
