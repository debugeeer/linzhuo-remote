"""Cross-device bitmap screenshot clipboard sync flows (Win+Shift+S / PNG)."""

import json
import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://127.0.0.1:48733"


class ClipboardImageSyncTest(unittest.TestCase):
    def test_paste_local_screenshot_and_leave_probe_remote_screenshot(self):
        api_calls = []

        def respond(route):
            req = route.request
            path = urlsplit(req.url).path
            if path == "/api/logs/client":
                route.fulfill(status=204)
                return
            if path == "/api/host/clipboard/paste-image" and req.method == "POST":
                body = req.post_data_json
                api_calls.append(("paste-image", body))
                route.fulfill(json={"imageId": "img-up-1", "bytes": 4096, "seq": 20})
                return
            if path == "/api/host/clipboard/pull-image" and req.method == "POST":
                body = req.post_data_json
                api_calls.append(("pull-image", body))
                route.fulfill(json={"bytes": 8192, "seq": 21})
                return
            asset = WEB / (path.lstrip("/") or "index.html")
            if asset.parent == WEB and asset.is_file():
                mime = {".js": "text/javascript", ".css": "text/css", ".html": "text/html"}
                route.fulfill(path=asset, content_type=mime.get(asset.suffix))
            else:
                route.fulfill(status=404)

        with sync_playwright() as driver:
            browser = driver.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
            try:
                page = browser.new_page(locale="zh-CN")
                page.route("**/*", respond)
                page.goto(ORIGIN + "/#desktop=test-key")
                result = page.evaluate("""async () => {
                  const clip = await import("/clipboard.js");
                  let localSeq = 20;
                  let localImage = true;
                  window.lanremoteClipboard = async (action, payload) => {
                    if (action === "seq") return String(localSeq);
                    // As the Windows Go bridge reports an image-only clipboard.
                    if (action === "paste-snapshot") {
                      const seq = String(localSeq);
                      return JSON.stringify(payload === seq ? { seq, kind: "unchanged" } : { seq, kind: "other" });
                    }
                    if (action === "has-image") return localImage ? "1" : "0";
                    if (action === "has-files") return "0";
                    if (action === "read") return "";
                    return "";
                  };

                  const sentA = [];
                  const chA = {
                    readyState: "open",
                    send(raw) {
                      const msg = JSON.parse(raw);
                      sentA.push(msg);
                      if (msg.type === "clipboard-probe" && msg.seqOnly) {
                        queueMicrotask(() => clip.clipboardMessage(chA, { type: "clipboard-result", id: msg.id, seq: 100, unchanged: true }, raw));
                      } else if (msg.type === "clipboard-check-anchor") {
                        queueMicrotask(() => clip.clipboardMessage(chA, { type: "clipboard-result", id: msg.id, anchorValid: true }, raw));
                      } else if (msg.type === "clipboard-paste-image") {
                        queueMicrotask(() => clip.clipboardMessage(chA, { type: "clipboard-result", id: msg.id, seq: 101 }, raw));
                      } else if (msg.type === "clipboard-probe" && !msg.seqOnly) {
                        queueMicrotask(() => {
                          clip.clipboardMessage(chA, { type: "clipboard-result", id: msg.id, seq: 102, imageId: "remote-shot-1", imageBytes: 8192 }, raw);
                        });
                      }
                    },
                  };
                  const sessA = { id: "sess-a", name: "eagle", invite: "lanremote://192.168.1.6:48731?t=a#" + "1".repeat(64) };
                  clip.attachClipboard(chA, sessA);
                  clip.clipboardMessage(chA, {
                    type: "capabilities",
                    clipboard: true,
                    clipboardFiles: true,
                    clipboardImages: true,
                    clipboardFileBatches: true,
                    clipboardFolders: true,
                    clipboardDirect: true,
                    clipboardAnchor: true,
                    hostOS: "windows",
                  }, "{}");
                  clip.readyClipboard(chA, true);
                  clip.clipboardFocusGained();
                  await new Promise(r => setTimeout(r, 30));

                  // 1. Paste local screenshot into eagle.
                  await clip.performClipboard("paste");
                  await new Promise(r => setTimeout(r, 50));

                  // 2. Leave eagle after a new screenshot was taken on eagle -> triggers pull-image!
                  clip.clipboardFocusLost();
                  await new Promise(r => setTimeout(r, 80));

                  return {
                    pasteMsgs: sentA.filter(m => m.type === "clipboard-paste-image"),
                    probeMsgs: sentA.filter(m => m.type === "clipboard-probe" && !m.seqOnly),
                    toast: document.querySelector("#clipboard-feedback")?.textContent || "",
                  };
                }""")

                self.assertEqual(len(result["pasteMsgs"]), 1)
                self.assertEqual(result["pasteMsgs"][0]["imageId"], "img-up-1")
                self.assertEqual(len(result["probeMsgs"]), 1)
                self.assertTrue(result["probeMsgs"][0].get("images"))
                self.assertEqual([c[0] for c in api_calls], ["paste-image", "pull-image"])
                self.assertEqual(api_calls[1][1]["imageId"], "remote-shot-1")
            finally:
                browser.close()
