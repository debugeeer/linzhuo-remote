"""Tests for microphone permission timeout, delayed OS grant recovery, and OS-aware error text."""

import mimetypes
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://linzhuo.test"


def serve_static(route):
    path = urlsplit(route.request.url).path
    if path == "/":
        path = "/index.html"
    if path.startswith("/api/"):
        route.fulfill(status=200, content_type="application/json", body="{}")
        return
    file_path = (WEB / path.lstrip("/")).resolve()
    if file_path.is_file() and WEB in file_path.parents:
        mime, _ = mimetypes.guess_type(str(file_path))
        route.fulfill(status=200, content_type=mime or "application/octet-stream", body=file_path.read_bytes())
        return
    route.fulfill(status=404, body="not found")


HARNESS_HTML = """<!doctype html>
<html lang="zh-CN">
<body>
  <div id="screen" tabindex="0"></div>
  <button id="audio-toggle" type="button" hidden></button>
  <div id="audio-feedback" role="status" hidden></div>
  <button id="audio-handoff" type="button" hidden>
    <span id="audio-handoff-text"></span>
  </button>
  <script type="module">
    import { attachAudio, updateAudio, isMicActive, setVoiceInput, toggleVoiceInput, micError } from "/audio.js";
    window.__audio = { attachAudio, updateAudio, isMicActive, setVoiceInput, toggleVoiceInput, micError };
    window.__ready = true;
  </script>
</body>
</html>
"""


class MicPermissionTests(unittest.TestCase):
    def _open_page(self, browser, platform_str="MacIntel"):
        ctx = browser.new_context()
        page = ctx.new_page()
        page.add_init_script(f"""
            Object.defineProperty(navigator, "platform", {{ get: () => "{platform_str}" }});
            Object.defineProperty(navigator, "userAgent", {{ get: () => "{platform_str}" }});
            window.__micState = {{
              sent: [],
              replaced: [],
              stoppedCount: 0,
              calls: 0,
              resolvePending: null,
              rejectPending: null,
            }};
            navigator.mediaDevices = {{
              addEventListener() {{}},
              getUserMedia() {{
                window.__micState.calls += 1;
                return new Promise((resolve, reject) => {{
                  window.__micState.resolvePending = () => {{
                    const track = {{
                      kind: "audio",
                      readyState: "live",
                      enabled: true,
                      listeners: {{}},
                      addEventListener(name, fn) {{ this.listeners[name] = fn; }},
                      stop() {{
                        this.readyState = "ended";
                        window.__micState.stoppedCount += 1;
                      }},
                    }};
                    resolve({{
                      getAudioTracks: () => [track],
                      getTracks: () => [track],
                    }});
                  }};
                  window.__micState.rejectPending = (name) => {{
                    const err = new Error(name);
                    err.name = name;
                    reject(err);
                  }};
                }});
              }},
            }};
        """)
        def handle(route):
            if urlsplit(route.request.url).path == "/harness.html":
                route.fulfill(status=200, content_type="text/html; charset=utf-8", body=HARNESS_HTML)
                return
            serve_static(route)
        page.route(f"{ORIGIN}/**", handle)
        page.goto(f"{ORIGIN}/harness.html")
        page.wait_for_function("window.__ready === true")
        return ctx, page

    def _start_session(self, page):
        page.evaluate("""() => {
            const session = {
              key: "s1",
              name: "eagle",
              control: {
                readyState: "open",
                send(raw) { window.__micState.sent.push(JSON.parse(raw)); },
              },
            };
            const sender = {
              async replaceTrack(track) { window.__micState.replaced.push(track ? track.readyState : null); },
            };
            window.__session = session;
            window.__audio.attachAudio(session);
            window.__audio.updateAudio(session, {
              ready: true,
              supported: false,
              micSupported: true,
              micSender: sender,
            });
        }""")

    def test_delayed_permission_grant_succeeds_and_shows_waiting_hint(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            try:
                ctx, page = self._open_page(browser, "MacIntel")
                page.evaluate("window.__linzhuoMicTimeouts = { hintMs: 80, openMs: 2000 };")
                self._start_session(page)

                # Prompt hint appears while waiting for macOS TCC dialog
                page.wait_for_function(
                    "document.querySelector('#audio-feedback').textContent.includes('正在等待系统麦克风授权')"
                )
                # Simulate user clicking Allow after 200ms (analogous to 5s+ in real 30s window)
                page.wait_for_timeout(120)
                page.evaluate("window.__micState.resolvePending()")

                page.wait_for_function("window.__audio.isMicActive(window.__session) === true")
                state = page.evaluate("""() => ({
                    sent: window.__micState.sent,
                    stopped: window.__micState.stoppedCount,
                    feedback: document.querySelector('#audio-feedback').textContent,
                })""")
                self.assertEqual(state["stopped"], 0)
                self.assertIn({"type": "mic-start"}, state["sent"])
                self.assertEqual(state["feedback"], "")
                ctx.close()
            finally:
                browser.close()

    def test_late_grant_after_timeout_recovers_automatically(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            try:
                ctx, page = self._open_page(browser, "MacIntel")
                page.evaluate("window.__linzhuoMicTimeouts = { hintMs: 40, openMs: 140 };")
                self._start_session(page)

                # Timeout fires while OS prompt is still open
                page.wait_for_function(
                    "document.querySelector('#audio-feedback').textContent.includes('获取本机麦克风超时')"
                )
                self.assertFalse(page.evaluate("window.__audio.isMicActive(window.__session)"))

                # User finally clicks Allow in macOS prompt after timeout -> auto-recovers instead of stopping track!
                page.evaluate("window.__micState.resolvePending()")
                page.wait_for_function("window.__audio.isMicActive(window.__session) === true")

                state = page.evaluate("""() => ({
                    calls: window.__micState.calls,
                    stopped: window.__micState.stoppedCount,
                    sent: window.__micState.sent,
                    feedback: document.querySelector('#audio-feedback').textContent,
                })""")
                self.assertEqual(state["calls"], 1)
                self.assertEqual(state["stopped"], 0)
                self.assertIn({"type": "mic-start"}, state["sent"])
                self.assertIn("自动开启", state["feedback"])
                ctx.close()
            finally:
                browser.close()

    def test_denied_error_copy_is_os_specific(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            try:
                ctx, page = self._open_page(browser, "MacIntel")
                self._start_session(page)
                page.evaluate("window.__micState.rejectPending('NotAllowedError')")
                page.wait_for_function(
                    "document.querySelector('#audio-feedback').textContent.includes('系统设置')"
                )
                msg = page.locator("#audio-feedback").text_content()
                self.assertIn("隐私与安全性", msg)
                self.assertNotIn("Windows", msg)
                ctx.close()
            finally:
                browser.close()

    def test_feedback_shutdown_with_stalled_replace_track_recovers_on_reenable(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            try:
                ctx, page = self._open_page(browser, "Win32")
                page.evaluate("""() => {
                    window.__linzhuoMicTimeouts = { hintMs: 80, openMs: 2000, replaceMs: 120 };
                    const session = {
                      key: "s1",
                      name: "eagle",
                      control: {
                        readyState: "open",
                        send(raw) { window.__micState.sent.push(JSON.parse(raw)); },
                      },
                    };
                    const sender = {
                      replaceTrack(track) {
                        window.__micState.replaced.push(track ? track.readyState : null);
                        if (track === null) {
                          // Simulate a wedged WebView2 replaceTrack(null) promise.
                          return new Promise(() => {});
                        }
                        return Promise.resolve();
                      },
                    };
                    window.__session = session;
                    window.__audio.attachAudio(session);
                    window.__audio.updateAudio(session, {
                      ready: true,
                      supported: false,
                      micSupported: true,
                      micSender: sender,
                    });
                }""")
                page.evaluate("window.__micState.resolvePending()")
                page.wait_for_function("window.__audio.isMicActive(window.__session) === true")

                # Trigger host howling shutdown whose detach replaceTrack(null) stalls.
                page.evaluate("window.__audio.micError(window.__session, '检测到啸叫回声', 'feedback')")
                page.wait_for_function("window.__micState.stoppedCount === 1", timeout=3000)

                # Re-enable voice input; micQueue must NOT be wedged and must re-send mic-start.
                page.evaluate("window.__audio.toggleVoiceInput()")
                page.wait_for_function("window.__micState.calls === 2", timeout=3000)
                page.evaluate("window.__micState.resolvePending()")
                page.wait_for_function("window.__audio.isMicActive(window.__session) === true", timeout=3000)

                sent = page.evaluate("window.__micState.sent")
                self.assertEqual(sent.count({"type": "mic-start"}), 2)
                ctx.close()
            finally:
                browser.close()

    def test_replace_track_failure_releases_mic_and_retries_cleanly(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            try:
                ctx, page = self._open_page(browser, "Win32")
                page.evaluate("""() => {
                    window.__linzhuoMicTimeouts = { hintMs: 80, openMs: 2000, replaceMs: 200 };
                    let failFirst = true;
                    const session = {
                      key: "s1",
                      name: "eagle",
                      control: {
                        readyState: "open",
                        send(raw) { window.__micState.sent.push(JSON.parse(raw)); },
                      },
                    };
                    const sender = {
                      replaceTrack(track) {
                        window.__micState.replaced.push(track ? track.readyState : null);
                        if (track && failFirst) {
                          failFirst = false;
                          return Promise.reject(new Error("InvalidStateError"));
                        }
                        return Promise.resolve();
                      },
                    };
                    window.__session = session;
                    window.__audio.attachAudio(session);
                    window.__audio.updateAudio(session, {
                      ready: true,
                      supported: false,
                      micSupported: true,
                      micSender: sender,
                    });
                }""")
                page.evaluate("window.__micState.resolvePending()")
                page.wait_for_function("window.__micState.stoppedCount === 1", timeout=3000)
                self.assertFalse(page.evaluate("window.__audio.isMicActive(window.__session)"))

                # Toggle retries immediately because micPausedError was set cleanly.
                page.evaluate("window.__audio.toggleVoiceInput()")
                page.wait_for_function("window.__micState.calls === 2", timeout=3000)
                page.evaluate("window.__micState.resolvePending()")
                page.wait_for_function("window.__audio.isMicActive(window.__session) === true", timeout=3000)

                sent = page.evaluate("window.__micState.sent")
                self.assertEqual(sent.count({"type": "mic-start"}), 1)
                ctx.close()
            finally:
                browser.close()


if __name__ == "__main__":
    unittest.main()
