import { strict as assert } from "node:assert";
import test from "node:test";
import { reviewPeer, beginUpdate, checkReceipt, savedReceipts, restoreReceipts } from "./web/update-monitor.js";
import { retryUpdateReconnect, updateReconnectAttempt } from "./web/connection-status.js";

const id = "fa".repeat(32);
const status = { state: "ready", instanceId: "before", currentVersion: "1", version: "2", desktopVersion: "1",
  serviceVersion: "1", serviceInstalled: true, serviceMode: true, hostState: "waiting" };
const before = { id, name: "Example", address: "127.0.0.1:1", status };
const after = { ...status, state: "idle", currentVersion: "2", instanceId: "after", desktopVersion: "2", serviceVersion: "2" };
const pending = { ...beginUpdate(before, 100), accepted: true };

test("a permission error, absent peer or a changed fingerprint cannot masquerade as a restart", () => {
  for (const errorCode of ["identity", "permission", "offline", "unreachable", "unsupported"]) {
    const result = { id, error: "无法连接该设备，可能正在重启", errorCode };
    assert.ok(!reviewPeer(result).selectable);
    const checked = checkReceipt(pending, result, 200);
    assert.notEqual(checked.tone, "ok");
    assert.equal(checked.done, !["offline", "unreachable"].includes(errorCode));
  }
  assert.equal(checkReceipt(pending, undefined, 300).done, false);
  assert.equal(checkReceipt(pending, undefined, 190000).tone, "warn");
  assert.equal(checkReceipt(pending, { id: "fd".repeat(32), status: after }, 200).tone, "error");
});

test("a receipt requires the same identity, new process, expected versions and active host", () => {
  for (const change of [
    { instanceId: "before" }, { hostState: "connecting" }, { serviceVersion: "1" },
    { desktopVersion: "" }, { serviceMode: false }, { currentVersion: "1" },
  ]) {
    const result = checkReceipt(pending, { id, status: { ...after, ...change } }, 200);
    assert.equal(result.done, false);
    assert.notEqual(result.tone, "ok");
  }
  assert.equal(checkReceipt(pending, { id, status: { ...status, state: "installing" } }, 200).done, false);
  const receipt = checkReceipt(pending, { id, status: after }, 200);
  assert.equal(receipt.done, true);
  assert.equal(receipt.tone, "ok");
  assert.match(receipt.stateText, /桌面 v2.*服务 v2.*已开启被控/);
  assert.notEqual(checkReceipt({ ...pending, accepted: false }, { id, status: after }, 200).tone, "ok");
});

test("controller restart only persists unfinished receipts, without executable commands or secrets", () => {
  const raw = JSON.stringify(savedReceipts([{ ...pending, invite: "private" }, { ...pending, done: true }]));
  assert.doesNotMatch(raw, /private|127\.0\.0\.1|install|Example/);
  const restored = restoreReceipts(raw, 300);
  assert.equal(restored.length, 1);
  assert.equal(checkReceipt(restored[0], { id, status: after }, 305).tone, "ok");
  assert.deepEqual(restoreReceipts(raw, 190000), []);
  assert.deepEqual(restoreReceipts("oops", 300), []);
});

test("reconnect success waits for first frame, control and peer readiness", async () => {
  const entry = { fingerprint: id, expiresAt: Date.now() + 30000 };
  const session = { fingerprint: id, hasFrame: false, control: { readyState: "open" }, peer: { connectionState: "connected" } };
  const attempt = updateReconnectAttempt(entry);
  let settled = false;
  attempt.outcome.then(() => { settled = true; });
  attempt.ready(session);
  attempt.ready({ ...session, hasFrame: true, fingerprint: "other" });
  attempt.ready({ ...session, hasFrame: true, control: { readyState: "connecting" } });
  attempt.ready({ ...session, hasFrame: true, recoveryTimer: 3 });
  await Promise.resolve();
  assert.equal(settled, false);
  attempt.ready({ ...session, hasFrame: true });
  attempt.finish("retry");
  assert.equal(await attempt.outcome, "ready");
});

test("manual cancellation, denial and hard expiry override pending automatic attempts", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const entry = { fingerprint: id, expiresAt: 10000 };
  const cancelled = updateReconnectAttempt(entry, 0);
  cancelled.finish("stop");
  cancelled.finish("retry");
  assert.equal(await cancelled.outcome, "stop");
  assert.equal(cancelled.signal.aborted, true);
  assert.equal(retryUpdateReconnect(entry, "stop", 10), false);
  const interrupted = updateReconnectAttempt(entry, 0);
  interrupted.finish("retry");
  assert.equal(retryUpdateReconnect(entry, await interrupted.outcome, 200), true);
  assert.equal(entry.retryAt, 2700);
  assert.equal(retryUpdateReconnect(entry, "retry", 2700), true);
  assert.equal(entry.retryAt, 7700);
  assert.equal(retryUpdateReconnect(entry, "retry", 7700), false);
  const expired = updateReconnectAttempt(entry, 0);
  t.mock.timers.tick(10000);
  assert.equal(await expired.outcome, "stop");
  assert.equal(expired.signal.aborted, true);
});
