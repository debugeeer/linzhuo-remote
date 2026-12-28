import assert from "node:assert/strict";
import test from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import * as modules from "node:module";
import { prepareClipboard, contexts } from "./web/clipboard-channel.js";

// Protocol only. No OS clipboard, network, browser or key injection.
test("copy to a background reconnect carries the new text after switching sessions", async t => {
  const hooks = modules.registerHooks({
    resolve(specifier, context, next) {
      if (context.parentURL?.endsWith("/web/clipboard.js")) {
        if (specifier === "./host.js") return {shortCircuit:true, url:"data:text/javascript,export const desktopKey='trial'"};
        if (specifier === "./logs.js") return {shortCircuit:true, url:"data:text/javascript,export function logClient(){}"};
      }
      return next(specifier, context);
    },
  });
  t.after(() => hooks.deregister());
  const api = await import("./web/clipboard.js");
  let seq = 10, text = "old", pasted = [], fallbacks = 0;
  globalThis.window = {__linzhuoPlatform:"windows", async lanremoteClipboard(op, data) {
    if (op === "seq") return String(seq);
    if (op === "paste-snapshot") return JSON.stringify({seq:String(seq), kind:"text", text});
    if (op === "write-if-current") {
      const input = JSON.parse(data);
      if (input.expectedSeq !== String(seq)) return '{"skipped":true}';
      text = input.text;
      return JSON.stringify({seq:String(++seq), skipped:false});
    }
    throw Error(op);
  }};
  t.after(() => { delete globalThis.window; });
  function session(name, readyFirst) {
    let remoteSeq = 100;
    const control = {readyState:"open", send(encoded) {
      const req = JSON.parse(encoded);
      if (req.type === "clipboard-snapshot") return;
      const result = {type:"clipboard-result", id:req.id, seq:remoteSeq};
      if (req.type === "clipboard-copy") {
        result.seq = ++remoteSeq;
        result.text = "fresh-" + name;
      } else if (req.type === "clipboard-paste") {
        pasted.push([name, req.text]);
        result.seq = ++remoteSeq;
      } else if (req.type === "clipboard-probe") {
        result.unchanged = req.knownSeq === remoteSeq;
      } else throw Error(req.type);
      queueMicrotask(() => api.clipboardMessage(control, result, JSON.stringify(result)));
    }};
    const value = {control, name, id:name};
    prepareClipboard(control, value);
    if (readyFirst) api.readyClipboard(control);
    api.clipboardMessage(control, {type:"capabilities", clipboard:true, clipboardAnchor:true, hostOS:"windows"});
    if (!readyFirst) api.readyClipboard(control);
    return value;
  }
  const a = session("A", true);
  api.attachClipboard(a.control, a);
  api.clipboardFocusGained();
  const b = session("B", false);
  t.after(() => { api.detachClipboard(a.control); api.detachClipboard(b.control); });
  await flush();
  assert.equal(contexts.get(b.control).captured, false);
  await api.performClipboard("copy");
  api.clipboardFocusLost();
  api.attachClipboard(b.control, b);
  api.clipboardFocusGained();
  await api.performClipboard("paste", () => { fallbacks++; return true; });
  await flush();
  assert.deepEqual(pasted, [["B","fresh-A"]]);
  assert.equal(fallbacks, 0);
  api.detachClipboard(b.control);
  assert.equal(contexts.has(b.control), false);
  api.attachClipboard(b.control, b);
  assert.equal(contexts.get(b.control).supported, false);
  assert.equal(contexts.get(b.control).ready, false);
  assert.equal(contexts.get(b.control).pasteBaselineSeq, null);
});


// Shared harness: one isolated module instance per test, a fake native bridge
// and a fake host control channel. No OS clipboard, network or key injection.
async function loadClipboard(t, name) {
  const logs = [];
  globalThis.__clipboardTestLogs = logs;
  const hooks = modules.registerHooks({
    resolve(specifier, context, next) {
      if (context.parentURL?.includes("/web/clipboard.js")) {
        if (specifier === "./host.js") return {shortCircuit:true, url:"data:text/javascript,export const desktopKey='trial'"};
        if (specifier === "./logs.js") return {shortCircuit:true, url:"data:text/javascript,export function logClient(...args){globalThis.__clipboardTestLogs.push(args);}"};
      }
      return next(specifier, context);
    },
  });
  t.after(() => {
    hooks.deregister();
    delete globalThis.__clipboardTestLogs;
    delete globalThis.window;
  });
  const api = await import(`./web/clipboard.js?case=${name}`);
  return { api, logs };
}

function connectHost(t, api, respond) {
  const sent = [];
  const control = {
    readyState: "open",
    send(encoded) {
      const req = JSON.parse(encoded);
      sent.push(req);
      if (req.type === "clipboard-snapshot") return;
      const result = { type: "clipboard-result", id: req.id, ...respond(req) };
      queueMicrotask(() => api.clipboardMessage(control, result, JSON.stringify(result)));
    },
  };
  const session = { control, name: "eagle", id: "eagle-1" };
  prepareClipboard(control, session);
  api.readyClipboard(control);
  api.clipboardMessage(control, { type: "capabilities", clipboard: true, clipboardAnchor: true, hostOS: "windows" });
  api.attachClipboard(control, session);
  api.clipboardFocusGained();
  t.after(() => api.detachClipboard(control));
  return { control, sent };
}

async function settle() {
  for (let i = 0; i < 20; i++) await flush();
}

test("a failed controller clipboard read never swallows Ctrl+V", async t => {
  const { api, logs } = await loadClipboard(t, "snapshot-error");
  let localSeq = 20, failSnapshot = true, anchorChanged = true, fallbacks = 0;
  const snapshotArgs = [];
  globalThis.window = {
    __linzhuoPlatform: "windows",
    async lanremoteClipboard(op, data) {
      if (op === "seq") return String(localSeq);
      if (op === "paste-snapshot") {
        snapshotArgs.push(data);
        // Like the Go fast path: an already consumed sequence needs no read.
        if (data === String(localSeq)) return JSON.stringify({ seq: String(localSeq), kind: "unchanged" });
        if (failSnapshot) throw new Error("get clipboard text failed");
        return JSON.stringify({ seq: String(localSeq), kind: "text", text: "controller-text" });
      }
      throw new Error(op);
    },
  };
  connectHost(t, api, req => {
    if (req.type === "clipboard-check-anchor") return anchorChanged ? { usedRemote: true } : { anchorValid: true };
    if (req.type === "clipboard-probe") return { seq: 100, unchanged: true };
    throw new Error(req.type);
  });
  const paste = () => api.performClipboard("paste", () => { fallbacks++; return true; });
  await settle();
  logs.length = 0;

  // The target changed since focus: the host pastes its own clipboard.
  await paste();
  await settle();
  assert.equal(snapshotArgs.at(-1), "");
  assert.equal(logs.filter(l => /readWindowsPaste failed/.test(l[1])).length, 1);
  assert.equal(fallbacks, 0);

  // The unreadable entry is consumed: the next Ctrl+V is a plain native paste.
  await paste();
  await settle();
  assert.equal(snapshotArgs.at(-1), "20");
  assert.equal(fallbacks, 1);

  // Nothing changed on the target: still paste natively instead of an error.
  localSeq = 21;
  anchorChanged = false;
  api.clipboardFocusLost();
  api.clipboardFocusGained();
  await settle();
  await paste();
  await settle();
  assert.equal(fallbacks, 2);
  await paste();
  await settle();
  assert.equal(fallbacks, 3);
  assert.equal(logs.filter(l => /readWindowsPaste failed/.test(l[1])).length, 2);

  // Ctrl+X on the target followed immediately by Ctrl+V awaits the seq read.
  localSeq = 22;
  failSnapshot = false;
  api.noteRemoteClipboardWrite();
  await paste();
  await settle();
  assert.equal(snapshotArgs.at(-1), "22");
  assert.equal(fallbacks, 4);
});

// Regression for 1.0.77: after the controller reboots, Windows reports
// clipboard sequence 0 until the first local copy. Every Ctrl+V then failed
// with "无法读取本机剪贴板" and copies from the target were never written.
test("a controller that has not copied since boot (sequence 0) pastes and receives copies", async t => {
  const { api, logs } = await loadClipboard(t, "zero-sequence");
  let localSeq = 0, localText = "", fallbacks = 0;
  const writes = [], pasted = [];
  globalThis.window = {
    __linzhuoPlatform: "windows",
    async lanremoteClipboard(op, data) {
      if (op === "seq") return String(localSeq);
      if (op === "paste-snapshot") {
        if (data === String(localSeq)) return JSON.stringify({ seq: String(localSeq), kind: "unchanged" });
        return JSON.stringify(localText ? { seq: String(localSeq), kind: "text", text: localText } : { seq: String(localSeq), kind: "other" });
      }
      if (op === "write-if-current") {
        const { expectedSeq, text } = JSON.parse(data);
        if (expectedSeq !== String(localSeq)) return JSON.stringify({ seq: String(localSeq), skipped: true });
        writes.push(text);
        localText = text;
        localSeq++;
        return JSON.stringify({ seq: String(localSeq), skipped: false });
      }
      if (op === "has-files" || op === "has-image") return "0";
      throw new Error(op);
    },
  };
  let targetSeq = 500;
  connectHost(t, api, req => {
    if (req.type === "clipboard-check-anchor") return { anchorValid: true };
    if (req.type === "clipboard-probe") return { seq: targetSeq, unchanged: true };
    if (req.type === "clipboard-copy") return { seq: ++targetSeq, text: "from-eagle" };
    if (req.type === "clipboard-paste") {
      pasted.push(req.text);
      return { seq: ++targetSeq };
    }
    throw new Error(req.type);
  });
  const paste = () => api.performClipboard("paste", () => { fallbacks++; return true; });
  await settle();

  // Empty controller clipboard: paste on the target, no error, no retries.
  await paste();
  await settle();
  assert.equal(fallbacks, 1);
  await paste();
  await settle();
  assert.equal(fallbacks, 2);

  // Ctrl+C on the target reaches the controller even at sequence 0.
  await api.performClipboard("copy");
  await settle();
  assert.deepEqual(writes, ["from-eagle"]);
  assert.equal(localSeq, 1);

  // A later copy on the controller is pasted into the target as text.
  localSeq = 2;
  localText = "host-text";
  api.clipboardFocusLost();
  api.clipboardFocusGained();
  await settle();
  await paste();
  await settle();
  assert.deepEqual(pasted, ["host-text"]);
  assert.equal(logs.filter(l => /failed|失败/.test(l[1])).length, 0);
});
