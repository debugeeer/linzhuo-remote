import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";

const repoRoot = path.resolve(import.meta.dirname, "../..");
const bridgeSource = fs.readFileSync(path.join(repoRoot, "ios/web/bridge.js"), "utf8");

function createMockEnv() {
  const posted = [];
  const dispatched = [];
  const originalFetchCalls = [];

  class MockResponse {
    constructor(body, init = {}) {
      this.body = body;
      this.status = init.status ?? 200;
      this.headers = init.headers ?? {};
    }
    async json() {
      return JSON.parse(this.body);
    }
  }

  class MockCustomEvent {
    constructor(type, init = {}) {
      this.type = type;
      this.detail = init.detail;
    }
  }

  const win = {
    webkit: {
      messageHandlers: {
        linzhuo: {
          postMessage(msg) {
            posted.push(JSON.parse(msg));
          },
        },
      },
    },
    fetch: async (url, options) => {
      originalFetchCalls.push({ url, options });
      return new MockResponse("fallback", { status: 200 });
    },
    dispatchEvent(event) {
      dispatched.push(event);
    },
  };

  const sandbox = {
    window: win,
    Response: MockResponse,
    CustomEvent: MockCustomEvent,
    DOMException,
    setTimeout,
    clearTimeout,
  };
  vm.runInNewContext(bridgeSource, sandbox, { filename: "ios/web/bridge.js" });
  return { win, posted, dispatched, originalFetchCalls };
}

test("ios bridge exposes phone host flags including addressOverride", () => {
  const { win } = createMockEnv();
  assert.equal(win.linzhuoPhoneHost.nearby, true);
  assert.equal(win.linzhuoPhoneHost.addressOverride, true);
  assert.equal(typeof win.linzhuoPhoneHost.ui.keepScreenOn, "function");
  assert.equal(typeof win.linzhuoPhoneHost.ui.setOrientation, "function");
  assert.equal(typeof win.linzhuoPhoneHost.ui.writeClipboard, "function");
  assert.equal(typeof win.linzhuoPhoneHost.ui.copyDiagnostics, "function");
});

test("ios bridge intercepts signaling, pairing address override, and client logs", async () => {
  const { win, posted, originalFetchCalls } = createMockEnv();

  // Client logs return 204 immediately and forward to native
  const logRes = await win.fetch("/api/logs/client", {
    method: "POST",
    body: JSON.stringify({ level: "info", tag: "connect", message: "hello" }),
  });
  assert.equal(logRes.status, 204);
  assert.equal(posted.length, 1);
  assert.equal(posted[0].path, "/api/logs/client");

  // /api/pairing/address goes through native bridge
  const overridePromise = win.fetch("/api/pairing/address", {
    method: "POST",
    body: JSON.stringify({ invite: "lanremote://192.168.1.2:48731?fp=x&token=y", address: "100.64.1.2:48731" }),
  });
  assert.equal(posted.length, 2);
  assert.equal(posted[1].path, "/api/pairing/address");
  win.__linzhuoIosReply({
    id: posted[1].id,
    status: 200,
    body: JSON.stringify({ invite: "lanremote://100.64.1.2:48731?fp=x&token=y", address: "100.64.1.2:48731" }),
  });
  const overrideRes = await overridePromise;
  assert.equal(overrideRes.status, 200);
  assert.equal((await overrideRes.json()).address, "100.64.1.2:48731");

  // Unrelated static asset fetch passes through to original fetch
  const assetRes = await win.fetch("/styles.css");
  assert.equal(assetRes.status, 200);
  assert.equal(originalFetchCalls.length, 1);
  assert.equal(originalFetchCalls[0].url, "/styles.css");
});

test("ios bridge cancels nearby approval requests on AbortController abort", async () => {
  const { win, posted } = createMockEnv();
  const ac = new AbortController();
  const reqPromise = win.fetch("/api/host/request", {
    method: "POST",
    signal: ac.signal,
    body: JSON.stringify({ id: "abc" }),
  });
  assert.equal(posted.length, 1);
  const reqId = posted[0].id;
  ac.abort();
  await assert.rejects(reqPromise, { name: "AbortError" });
  assert.equal(posted.length, 2);
  assert.deepEqual(posted[1], { cancelNearby: reqId });
});

test("ios bridge buffers deep-link invite before listeners mount", () => {
  const { win, dispatched } = createMockEnv();
  const sample = "lanremote://100.64.1.2:48731?fp=aaa&token=bbb";
  win.__linzhuoIosInvite({ invite: sample });
  assert.equal(dispatched.length, 1);
  assert.equal(dispatched[0].type, "linzhuo-ios-invite");
  assert.equal(win.linzhuoPhoneHost.consumePendingInvite(), sample);
  assert.equal(win.linzhuoPhoneHost.consumePendingInvite(), "");
});

test("ios bridge supports saved hosts list, online push, and clipboard read", async () => {
  const { win, posted, dispatched } = createMockEnv();

  const listPromise = win.linzhuoPhoneHost.ui.listSavedHosts(true);
  assert.equal(posted.length, 1);
  assert.equal(posted[0].ui, "listSavedHosts");
  assert.equal(posted[0].probe, true);
  win.__linzhuoIosReply({
    id: posted[0].id,
    status: 200,
    body: JSON.stringify({ hosts: [{ id: "abc", name: "WinPC", address: "100.64.1.2:48731", online: true }] }),
  });
  const listRes = await listPromise;
  assert.equal(listRes.hosts.length, 1);
  assert.equal(listRes.hosts[0].online, true);

  win.__linzhuoIosSavedHosts({ hosts: [{ id: "abc", name: "WinPC", address: "100.64.1.2:48731", online: false }] });
  assert.equal(dispatched.length, 1);
  assert.equal(dispatched[0].type, "linzhuo-ios-saved-hosts");

  const clipPromise = win.linzhuoPhoneHost.ui.readClipboard();
  assert.equal(posted.length, 2);
  assert.equal(posted[1].ui, "readClipboard");
  win.__linzhuoIosReply({
    id: posted[1].id,
    status: 200,
    body: JSON.stringify({ text: "lanremote://100.64.1.2:48731?fp=aaa&token=bbb" }),
  });
  const clipRes = await clipPromise;
  assert.match(clipRes.text, /^lanremote:\/\//);
});
