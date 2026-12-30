"""Run with Python Playwright and Chromium, or set LINZHUO_TEST_BROWSER=msedge."""

import os
import sys
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright

ANDROID = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ANDROID.parent / "internal" / "viewer" / "tests"))
from test_key_release import ORIGIN, WEB, serve_viewer
from test_pointer_input import TEST_SETUP


def serve(route):
    path = urlsplit(route.request.url).path
    if path == "/":
        html = (WEB / "index.html").read_text("utf-8").replace(
            "</head>", '<link rel="stylesheet" href="/android.css">'
            '<script type="module" src="/android.js"></script></head>')
        route.fulfill(content_type="text/html", body=html)
    elif path in ["/android.js", "/android.css", "/nearby-resume.js"]:
        asset = ANDROID / "web" / path[1:]
        mime = "text/javascript" if asset.suffix == ".js" else "text/css"
        route.fulfill(content_type=mime, body=asset.read_bytes())
    else:
        serve_viewer(route, TEST_SETUP + """
            window.prepareMobileSession = () => {
                window.preparePointerTest();
                active.abort = new AbortController();
                active.video = {videoWidth: 640, videoHeight: 360};
                active.peer.close = () => {};
                attachClipboard(active.control, active);
                readyClipboard(active.control);
            };
        """)


class MobileViewerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page(has_touch=True, viewport={"width": 360, "height": 760})
        self.addCleanup(self.page.close)
        self.page.add_init_script("""
            window.requests = [];
            window.pipStates = [];
            window.linzhuoPhoneHost = {
                nearby: location.search === "?nearby",
                request: (...args) => requests.push(args),
                setRemotePipState: (active, width, height) => pipStates.push([active, width, height]),
            };
            window.phoneState = detail => dispatchEvent(new CustomEvent("linzhuo-phone-host", {detail}));
        """)
        self.page.route("**/*", serve)
        self.page.goto(ORIGIN)
        self.page.wait_for_function("typeof linzhuoAndroidBack === 'function'")

    def test_pairing_and_host_permission(self):
        self.assertTrue(self.page.locator("#invite").is_visible())
        self.assertFalse(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertEqual(self.page.evaluate("requests"), [["status", False]])
        self.page.locator("#phone-allow-input").check()
        self.assertTrue(self.page.locator("#phone-start").is_disabled())
        self.page.locator("#phone-enable-accessibility").tap()
        self.page.evaluate("phoneState({accessibility:true})")
        self.page.locator("#phone-start").tap()
        self.page.evaluate("phoneState({sharing:true, inputEnabled:true, invite:'test', message:'共享中'})")
        self.assertTrue(self.page.locator("#phone-allow-input").is_disabled())
        self.page.locator("#phone-copy").tap()
        self.page.locator("#phone-stop").tap()
        self.assertEqual(self.page.evaluate("requests.slice(1)"), [
            ["accessibility", False], ["start", True], ["copy", False], ["stop", False]])
        self.page.evaluate("phoneState({sharing:false, accessibility:true})")
        self.assertFalse(self.page.locator("#phone-allow-input").is_checked())
        self.page.locator("#phone-start").tap()
        self.assertEqual(self.page.evaluate("requests.at(-1)"), ["start", False])

    def test_incoming_approval_is_bound_to_visible_request(self):
        for action, allowed, request_id in [("approve", False, "first"), ("reject", True, "second")]:
            self.page.evaluate("([allowed,id])=>phoneState({sharing:true,inputEnabled:false,controlRequested:allowed,pendingRequest:{id,name:'电脑',address:'192.168.2.3'}})",
                               [allowed, request_id])
            self.assertTrue(self.page.locator("#incoming").is_visible())
            self.assertEqual(self.page.locator("#allow-request").inner_text(), "允许操作" if allowed else "允许观看")
            self.page.locator("#allow-request" if action == "approve" else "#reject-request").tap()
            self.assertEqual(self.page.evaluate("requests.at(-1)"), [action, False, request_id])
            self.page.evaluate("phoneState({sharing:true})")
            self.assertFalse(self.page.locator("#incoming").is_visible())

    def test_nearby_list_and_denial_leave_manual_pairing_available(self):
        self.page.route("**/api/host/status", lambda r: r.fulfill(json={
            "available":True,"state":"idle","devices":[{"id":"a"*64,"name":"工作电脑","address":"192.168.2.8:48731"}]}))
        self.page.route("**/api/host/request", lambda r: r.fulfill(status=403, json={"error":"对方已拒绝"}))
        self.page.goto(ORIGIN + "/?nearby")
        self.page.locator("#device-list .device-card").tap()
        self.page.get_by_role("alert").filter(has_text="对方已拒绝").wait_for()
        self.assertTrue(self.page.locator("#invite").is_visible())

    def test_remembered_nearby_request_can_be_cancelled_on_reopen(self):
        self.page.add_init_script("localStorage.setItem('linzhuo.android.nearbyResume.v1', 'a'.repeat(64))")
        self.page.route("**/api/host/status", lambda r: r.fulfill(json={
            "available":True,"state":"idle","devices":[{"id":"a"*64,"name":"工作电脑","address":"192.168.2.8:48731"}]}))
        pending = []
        self.page.route("**/api/host/request", lambda r: pending.append(r))
        self.page.goto(ORIGIN + "/?nearby")
        self.page.get_by_text("正在重新连接 工作电脑…").wait_for()
        self.page.locator("#cancel-request").tap()
        self.assertFalse(self.page.locator("#outgoing").is_visible())
        self.assertIsNone(self.page.evaluate("localStorage.getItem('linzhuo.android.nearbyResume.v1')"))
        self.assertEqual(len(pending), 1)
        pending[0].fulfill(status=499, json={"error":"已取消"})

    def test_remote_touch_modes_orientation_and_back(self):
        self.page.evaluate("prepareMobileSession(); announce({input:true, positionedWheel:true})")
        self.page.locator('[data-touch-mode="right"]').tap()
        self.page.locator(".picture").tap()
        events = self.page.evaluate("delivered.filter(event => event.type === 'button')")
        self.assertEqual([(event["button"], event["down"]) for event in events], [(2, True), (2, False)])
        self.page.set_viewport_size({"width": 760, "height": 360})
        self.page.locator('[data-touch-mode="scroll"]').tap()
        self.page.evaluate("delivered.length = 0")
        bounds = self.page.locator(".picture").bounding_box()
        x, y = bounds["x"] + 70, bounds["y"] + 110
        cdp = self.page.context.new_cdp_session(self.page)
        for kind, points in [("touchStart", [{"x": x, "y": y}]),
                             ("touchMove", [{"x": x, "y": y - 43}]), ("touchEnd", [])]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        events = self.page.evaluate("delivered")
        self.assertEqual([event["type"] for event in events], ["wheel"])
        self.assertAlmostEqual(events[0]["deltaY"], 43)
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())
        self.page.evaluate("announce({input:false})")
        self.assertTrue(self.page.locator(".phone-view-only").is_visible())
        self.assertFalse(self.page.locator('[data-touch-mode="right"]').is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#invite").is_visible())
        self.assertFalse(self.page.evaluate("linzhuoAndroidBack()"))

    def test_ime_text_requires_supported_host_and_explicit_submit(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'linux', input:true})")
        self.assertFalse(self.page.locator("#android-type").is_visible())
        self.page.evaluate("announce({hostOS:'windows', input:true, clipboard:true})")
        self.page.locator("#android-type").tap()
        self.page.locator("#phone-text").fill("中文🌱")
        self.assertEqual(self.page.evaluate("delivered"), [])
        self.page.locator(".phone-text-dialog button[type=submit]").tap()
        events = self.page.evaluate("delivered")
        self.assertEqual([(e["type"], e["text"]) for e in events], [("clipboard-paste", "中文🌱")])
        self.page.locator("#android-type").tap()
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())

    def test_pip_state_reporting_and_chrome_hiding(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'windows', input:true, clipboard:true})")
        self.assertEqual(self.page.evaluate("pipStates.at(-1)"), [True, 640, 360])
        self.assertTrue(self.page.locator("#remote-hud").is_visible())
        self.assertTrue(self.page.locator(".phone-tools").is_visible())
        # Open IME dialog, then enter Android PiP mode: HUD, toolbar, and dialog must hide cleanly.
        self.page.locator("#android-type").tap()
        self.assertTrue(self.page.locator(".phone-text-dialog").is_visible())
        self.page.evaluate("""() => {
            document.body.dataset.pip = "true";
            window.dispatchEvent(new CustomEvent("linzhuo-phone-pip", { detail: { active: true } }));
        }""")
        self.assertFalse(self.page.locator("#remote-hud").is_visible())
        self.assertFalse(self.page.locator(".phone-tools").is_visible())
        self.assertFalse(self.page.locator(".phone-text-dialog").is_visible())
        self.assertTrue(self.page.locator("#screen").is_visible())
        # Exiting PiP restores HUD and toolbar normally.
        self.page.evaluate("""() => {
            delete document.body.dataset.pip;
            window.dispatchEvent(new CustomEvent("linzhuo-phone-pip", { detail: { active: false } }));
        }""")
        self.assertTrue(self.page.locator("#remote-hud").is_visible())
        self.assertTrue(self.page.locator(".phone-tools").is_visible())
        # Disconnecting notifies Android that PiP is no longer active.
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertEqual(self.page.evaluate("pipStates.at(-1)"), [False, 0, 0])


if __name__ == "__main__":
    unittest.main()
