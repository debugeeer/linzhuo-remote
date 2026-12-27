import assert from "node:assert/strict";
import test from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import { attachAudio, detachAudio, prepareAudio, receiveAudio, updateAudio, isMicActive } from "./web/audio.js";

// No hardware, browser or real media. Drive the same events as a background
// reconnect, including a session switch while replaceTrack is pending.
test("reconnected audio survives background negotiation and only the selected sender receives voice", async t => {
  let opens = 0, resolveSwitch;
  const track = { readyState: "live", enabled: true, addEventListener() {}, stop() { this.readyState = "ended"; } };
  const media = { async getUserMedia() { opens++; return { getAudioTracks: () => [track] }; } };
  const old = new Map();
  for (const [key, value] of Object.entries({
    navigator: { mediaDevices: media }, fetch: undefined,
    MediaStream: class { constructor(tracks) { this.tracks = tracks; } },
    Audio: class { paused = true; async play() { this.paused = false; } pause() { this.paused = true; } },
  })) {
    old.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, { configurable: true, value });
  }
  const sent = [];
  function connected(name) {
    const session = { name, control: { readyState: "open", send(msg) { sent.push(name + "/" + JSON.parse(msg).type); } } };
    const ctx = prepareAudio(session);
    const sender = { async replaceTrack(t) { this.track = t; } };
    updateAudio(session, { micSender: sender });
    receiveAudio(session, { kind: "audio" });
    updateAudio(session, { supported: true, micSupported: true });
    updateAudio(session, { ready: true });
    return ctx;
  }
  t.after(async () => {
    attachAudio(null);
    await flush();
    for (const [key, descriptor] of old) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else delete globalThis[key];
    }
  });
  const a = connected("a");
  const b = connected("b");
  await flush();
  assert.equal(opens, 0);
  assert.deepEqual(sent, []);
  attachAudio(a.session);
  await flush();
  assert.ok(isMicActive(a.session));
  assert.ok(!a.player.paused && !a.player.muted && b.player.muted);
  const slow = b.micSender;
  slow.replaceTrack = async next => {
    if (next) await new Promise(resolve => { resolveSwitch = resolve; });
    slow.track = next;
  };
  attachAudio(b.session);
  await flush();
  assert.equal(track.enabled, false);
  attachAudio(a.session);
  resolveSwitch();
  await flush();
  assert.equal(slow.track, null);
  assert.ok(!sent.includes("b/mic-start"));
  slow.replaceTrack = async next => { slow.track = next; };
  attachAudio(b.session);
  await flush();
  assert.ok(isMicActive(b.session));
  assert.equal(a.micSender.track, null);
  assert.ok(!b.player.paused && !b.player.muted && a.player.muted);
  assert.ok(sent.includes("b/audio-start") && sent.includes("b/mic-start"));
  detachAudio(a.session);
  detachAudio(b.session);
  await flush();
  assert.equal(track.readyState, "ended");
});
