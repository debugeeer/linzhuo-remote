import { strict as assert } from "node:assert";
import test from "node:test";
import { manualReconnectTarget, offerManualReconnect, startRecovery, stopRecovery } from "./web/connection-status.js";

test("one loss has a fixed five-second deadline across ICE state changes", (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const session = {};
  let ended = 0;
  startRecovery(session, () => ended++);
  t.mock.timers.tick(3000);
  startRecovery(session, () => ended++);
  t.mock.timers.tick(1999);
  assert.equal(ended, 0);
  t.mock.timers.tick(1);
  assert.equal(ended, 1);
  t.mock.timers.tick(5000);
  assert.equal(ended, 1);
});

test("recovery or manual cancellation disarms a stale deadline", (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const session = {};
  startRecovery(session, () => assert.fail("old timer fired"));
  t.mock.timers.tick(3000);
  stopRecovery(session);
  startRecovery(session, () => assert.fail("canceled timer fired"));
  t.mock.timers.tick(3000);
  stopRecovery(session);
  t.mock.timers.tick(5000);
  assert.equal(session.recoveryTimer, null);
});

const id = "a3".repeat(32);
const connected = {
  setupStage: "ready", hasFrame: true, fingerprint: id, deviceId: id,
  hostLink: "wifi", viewerLink: "wired", preset: "balanced", invite: "private",
};

test("manual recovery carries only the pinned device ID and last preset", () => {
  assert.deepEqual(manualReconnectTarget(connected), { id, preset: "balanced" });
  assert.deepEqual(manualReconnectTarget({ ...connected, deviceId: "" }), { id, preset: "balanced" });
});

test("the retry button never auto-requests, and accepts another click only while still offline", () => {
  let button;
  const banner = {
    ownerDocument: { createElement: () => new EventTarget() },
    append: (_, element) => { button = element; button.isConnected = true; },
  };
  const requests = [];
  offerManualReconnect(banner, manualReconnectTarget(connected), (...args) => {
    requests.push(args);
    return requests.length === 2;
  });
  assert.equal(button.textContent, "重新连接");
  assert.equal(requests.length, 0);
  button.dispatchEvent(new Event("click"));
  assert.equal(button.disabled, false);
  button.dispatchEvent(new Event("click"));
  button.dispatchEvent(new Event("click"));
  assert.deepEqual(requests, [[id, "balanced"], [id, "balanced"]]);
});

test("do not offer an ordinary retry for an update, an unsuccessful session or an unpinned peer", () => {
  for (const values of [
    { updating: true }, { setupStage: "media" }, { hasFrame: false },
    { fingerprint: "" }, { fingerprint: "bad" }, { deviceId: "bd".repeat(32) },
    { hostLink: "vpn" }, { viewerLink: "routed" }, { hostLink: "unknown" },
  ]) {
    assert.equal(manualReconnectTarget({ ...connected, ...values }), null);
  }
});
