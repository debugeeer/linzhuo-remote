import test from "node:test";
import assert from "node:assert/strict";
import { mobileTools } from "../../internal/viewer/web/mobile-tools.js";

const win = { active: true, hostOS: "windows", clipboardSupported: true };
const phone = { active: true, hostOS: "android", inputSupported: true };
const current = { ...phone, androidRecents: true, androidGestures: true };

test("Windows without an input field retains mouse, keyboard, paste and read, but not clipboard-write", () => {
  const tools = mobileTools(win);
  assert.ok(tools.desktop && tools.windows && tools.clipboard);
  assert.ok(!tools.copyOnly && !tools.navigation && !tools.pinch && !tools.recents);
  assert.ok(mobileTools({ ...win, clipboardWriteSupported: true }).copyOnly);
  assert.ok(!mobileTools({ ...win, clipboardSupported: false }).clipboard);
});

test("old Android hosts keep basic navigation, current hosts expose only negotiated controls", () => {
  const old = mobileTools(phone);
  assert.ok(old.navigation && !old.desktop && !old.pinch && !old.recents);
  const next = mobileTools({ ...current, clipboardSupported: true, serviceMode: true });
  assert.ok(next.pinch && next.navigation && next.recents);
  assert.ok(!next.windows && !next.clipboard && !next.desktop);
  assert.ok(!mobileTools({ ...phone, inputSupported: undefined }).navigation);
});

test("revoking input or leaving clears every control and does not affect the next desktop", () => {
  for (const info of [current, win]) {
    for (const state of [{ active: false }, { viewOnly: true }, { inputSupported: false }]) {
      const { phone: _, ...controls } = mobileTools({ ...info, ...state });
      assert.ok(Object.values(controls).every(enabled => !enabled));
    }
  }
  for (const hostOS of ["darwin", "linux", "windows"]) {
    const tools = mobileTools({ ...current, hostOS });
    assert.ok(tools.desktop && !tools.navigation && !tools.pinch && !tools.recents);
    assert.equal(tools.windows, hostOS === "windows");
  }
});
