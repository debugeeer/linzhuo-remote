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
