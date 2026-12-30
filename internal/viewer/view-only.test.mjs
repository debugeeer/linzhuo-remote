import assert from "node:assert/strict";
import test from "node:test";

import {
  canToggleLocalViewOnly,
  describeViewOnlyButton,
  isEffectiveViewOnly,
  isHostViewOnly,
  isLocalViewOnly,
  setLocalViewOnly,
  toggleLocalViewOnly,
} from "./web/view-only.js";

test("writable session toggles local view-only lock cleanly", () => {
  const session = { inputSupported: true, localViewOnly: false };
  assert.equal(isHostViewOnly(session), false);
  assert.equal(isLocalViewOnly(session), false);
  assert.equal(isEffectiveViewOnly(session), false);
  assert.equal(canToggleLocalViewOnly(session), true);
  assert.deepEqual(describeViewOnlyButton(session), {
    disabled: false,
    pressed: false,
    enforced: false,
    pillText: "已关",
    title: "开启仅观看模式（防误触，暂停键鼠输入与剪贴板推送）",
    badgeVisible: false,
  });

  const locked = toggleLocalViewOnly(session);
  assert.deepEqual(locked, {
    changed: true,
    localViewOnly: true,
    effectiveViewOnly: true,
    hostEnforced: false,
  });
  assert.equal(isLocalViewOnly(session), true);
  assert.equal(isEffectiveViewOnly(session), true);
  assert.equal(isHostViewOnly(session), false);
  assert.deepEqual(describeViewOnlyButton(session), {
    disabled: false,
    pressed: true,
    enforced: false,
    pillText: "已开",
    title: "当前处于仅观看模式，点击恢复键鼠控制",
    badgeVisible: true,
  });

  const unlocked = toggleLocalViewOnly(session);
  assert.deepEqual(unlocked, {
    changed: true,
    localViewOnly: false,
    effectiveViewOnly: false,
    hostEnforced: false,
  });
  assert.equal(isEffectiveViewOnly(session), false);
});

test("host-enforced view-only cannot be bypassed by toggling local lock", () => {
  const session = { inputSupported: false, localViewOnly: false };
  assert.equal(isHostViewOnly(session), true);
  assert.equal(isEffectiveViewOnly(session), true);
  assert.equal(canToggleLocalViewOnly(session), false);
  assert.deepEqual(describeViewOnlyButton(session), {
    disabled: true,
    pressed: true,
    enforced: true,
    pillText: "远端限制",
    title: "被控端已限制为仅观看，无法在主控端开启键鼠控制",
    badgeVisible: true,
  });

  // Attempting to toggle or force-disable local view-only must never unlock a host-enforced session.
  const toggled = toggleLocalViewOnly(session);
  assert.deepEqual(toggled, {
    changed: false,
    localViewOnly: false,
    effectiveViewOnly: true,
    hostEnforced: true,
  });
  const forcedOff = setLocalViewOnly(session, false);
  assert.deepEqual(forcedOff, {
    changed: false,
    localViewOnly: false,
    effectiveViewOnly: true,
    hostEnforced: true,
  });
  assert.equal(isEffectiveViewOnly(session), true);
});

test("local view-only remains isolated from host capability flips and null sessions", () => {
  assert.equal(isEffectiveViewOnly(null), false);
  assert.deepEqual(toggleLocalViewOnly(null), {
    changed: false,
    localViewOnly: false,
    effectiveViewOnly: false,
    hostEnforced: false,
  });

  const session = { inputSupported: true, localViewOnly: true };
  // Host temporarily revokes input, then re-grants it: local safety lock must remain engaged.
  session.inputSupported = false;
  assert.equal(describeViewOnlyButton(session).pillText, "远端限制");
  assert.equal(setLocalViewOnly(session, false).changed, false);

  session.inputSupported = true;
  assert.equal(isLocalViewOnly(session), true);
  assert.equal(isEffectiveViewOnly(session), true);
  assert.equal(describeViewOnlyButton(session).pillText, "已开");

  // User explicitly unlocks once host allows input again.
  assert.equal(toggleLocalViewOnly(session).effectiveViewOnly, false);
});
