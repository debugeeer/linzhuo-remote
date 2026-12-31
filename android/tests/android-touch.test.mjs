import test from "node:test";
import assert from "node:assert/strict";
import { AndroidTouch } from "../../internal/viewer/web/android-touch.js";

function point(pointerId, x, y) {
  return [{ pointerId, clientX: x * 360, clientY: y * 800 }, { x, y }];
}

test("tap and long press keep the original point despite small finger jitter", () => {
  const touch = new AndroidTouch(8, 50);
  touch.down(...point(1, 0, 1));
  touch.move(...point(1, 0.005, 0.999));
  assert.deepEqual(touch.finish(8, 73), {
    type: "android-gesture", epoch: 8, duration: 50, paths: [[0, 10000]],
  });
  assert.equal(touch.finish(8, 810).duration, 760);
  assert.equal(touch.finish(8, 2800).duration, 1200);
});

test("both pinch paths travel in one Android control message", () => {
  const touch = new AndroidTouch(3, 120);
  touch.down(...point(9, 0.39, 0.5));
  touch.down(...point(2, 0.61, 0.5));
  touch.move(...point(2, 0.91, 0.5));
  touch.move(...point(9, 0.09, 0.5));
  assert.deepEqual(touch.finish(3, 345), {
    type: "android-gesture", epoch: 3, duration: 225,
    paths: [[3900, 5000, 900, 5000], [6100, 5000, 9100, 5000]],
  });
});

test("long strokes retain endpoints and fit the 1024-byte native limit", () => {
  const touch = new AndroidTouch(2147483647, 0);
  for (const id of [1, 2]) {
    touch.down(...point(id, 0, 0));
    for (let i = 1; i <= 511; i++) touch.move(...point(id, i / 511, 1));
  }
  const packet = touch.finish(2147483647, 2000);
  assert.ok(Buffer.byteLength(JSON.stringify(packet)) <= 1024);
  for (const path of packet.paths) {
    assert.ok(path.length <= 64);
    assert.deepEqual(path.slice(0, 2), [0, 0]);
    assert.deepEqual(path.slice(-2), [10000, 10000]);
    for (let i = 2; i < path.length; i += 2) assert.ok(path[i] > path[i - 2]);
  }
});

test("cancel, revoked or replaced grant and extra fingers discard the whole gesture", () => {
  const touch = new AndroidTouch(4, 0);
  touch.down(...point(1, 0.5, 0.5));
  assert.equal(touch.finish(5, 80), null);
  assert.equal(touch.finish(0, 80), null);
  touch.down(...point(2, 0.2, 0.9));
  touch.down(...point(3, 0.7, 0.9));
  assert.equal(touch.finish(4, 80), null);
  const cancelled = new AndroidTouch(4, 0);
  cancelled.down(...point(5, 0.2, 0.9));
  cancelled.cancelled = true;
  assert.equal(cancelled.finish(4, 80), null);
});
