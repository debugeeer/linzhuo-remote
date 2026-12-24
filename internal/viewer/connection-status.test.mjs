import assert from "node:assert/strict";
import test from "node:test";
import { connectionProblem, pairingEndpoint, pairingFingerprint, reconnectDevice, waitForIce, unattendedNetworkNote } from "./web/connection-status.js";

test("connection guidance follows the active service, not the viewer version", () => {
  for (const serviceVersion of ["0.9.4", "1.0.9", "1.0.17.0"]) {
    assert.match(unattendedNetworkNote({ serviceVersion, appVersion: "1.0.60" }), /同步升级/);
  }
  for (const serviceVersion of ["1.0.18", "1.0.60.0", "1.1.0", "2.0.0"]) {
    assert.match(unattendedNetworkNote({ serviceVersion }), /同网段.*无需逐次确认/);
  }
  for (const serviceVersion of ["", undefined, "unknown"]) {
    assert.doesNotMatch(unattendedNetworkNote({ serviceVersion }), /无需逐次确认/);
  }
});

test("a slow interface does not discard an already gathered LAN candidate", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const peer = new EventTarget();
  peer.iceGatheringState = "gathering";
  peer.localDescription = { sdp: "a=candidate:1 1 UDP 2122260223 192.168.1.9 48603 typ host\r\n" };
  let ready = false;
  const gather = waitForIce(peer, new AbortController().signal).then(() => { ready = true; });
  t.mock.timers.tick(5999);
  await Promise.resolve();
  assert.equal(ready, false);
  t.mock.timers.tick(1);
  await gather;
});

test("even an empty candidate list can proceed to the host's fixed UDP endpoint", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const peer = new EventTarget();
  peer.iceGatheringState = "gathering";
  peer.localDescription = { sdp: "v=0\r\n" };
  const gather = waitForIce(peer, new AbortController().signal);
  t.mock.timers.tick(6000);
  await gather;
});

test("complete gathering settles immediately and cancellation wins while awaiting an address", async () => {
  const peer = new EventTarget();
  peer.iceGatheringState = "complete";
  const controller = new AbortController();
  await waitForIce(peer, controller.signal);
  peer.iceGatheringState = "gathering";
  const pending = waitForIce(peer, controller.signal);
  controller.abort();
  await assert.rejects(pending, { name: "AbortError" });
  await assert.rejects(waitForIce(peer, controller.signal), { name: "AbortError" });
  assert.match(connectionProblem({ setupStage: "local", peer }), /收集局域网 UDP 地址超时/);
});

test("a failed UDP path points to the paired port without exposing the token", () => {
  const endpoint = pairingEndpoint("lanremote://10.0.0.8:48800?token=private");
  assert.equal(endpoint, "10.0.0.8:48800");
  const session = { endpoint, setupStage: "ice", peer: { iceConnectionState: "failed" } };
  assert.match(connectionProblem(session), /配对信令已完成.*UDP.*10\.0\.0\.8:48800/);
  session.peer.remoteDescription = { sdp: "a=candidate:123 1 UDP 12345 10.0.2.15 48731 typ host\r\n" };
  assert.match(connectionProblem(session), /被控端公布的 UDP 地址为 10\.0\.2\.15:48731/);
  session.peer.iceConnectionState = "completed";
  assert.match(connectionProblem(session), /已找到 UDP 路径/);
});

test("reconnection follows the pinned fingerprint across IP changes", () => {
  const fingerprint = "a2".repeat(32);
  const invite = `lanremote://[fe80::1%25eth0]:48731?fp=${fingerprint}&token=private`;
  assert.equal(pairingEndpoint(invite), "[fe80::1%25eth0]:48731");
  assert.equal(pairingFingerprint(invite), fingerprint);
  assert.equal(pairingFingerprint(invite + `&fp=${fingerprint}`), "");
  const substitute = { id: "b2".repeat(32), name: "工作电脑", address: "10.0.0.8:48731" };
  const paired = { id: fingerprint, name: "工作电脑", address: "10.0.0.9:48731" };
  assert.equal(reconnectDevice({ fingerprint }, [substitute]), null);
  assert.equal(reconnectDevice({ fingerprint }, [substitute, paired]), paired);
});

test("the first-frame diagnosis distinguishes receipt, decoding, and presentation", () => {
  const session = { setupStage: "media" };
  assert.match(connectionProblem(session), /等待视频首帧超时/);
  session.prevStats = { pktsRx: 0, decoded: 0 };
  assert.match(connectionProblem(session), /尚未收到视频包/);
  session.prevStats.pktsRx = 100;
  assert.match(connectionProblem(session), /已收到 H\.264 视频包，尚未解码/);
  session.prevStats.decoded = 1;
  assert.match(connectionProblem(session), /已解码远程视频/);
  session.hasFrame = true;
  assert.match(connectionProblem(session), /控制通道未就绪/);
});
