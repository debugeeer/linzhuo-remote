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
    elif path in ["/android.js", "/android.css", "/nearby-resume.js", "/touchpad.js"]:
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
                window.dispatchControl = msg => active.control.dispatchEvent(new MessageEvent("message", {data: JSON.stringify(msg)}));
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
            window.uiCalls = [];
            window.linzhuoPhoneHost = {
                nearby: location.search === "?nearby",
                request: (...args) => requests.push(args),
                setRemotePipState: (active, width, height) => pipStates.push([active, width, height]),
                ui: {
                    keepScreenOn: active => uiCalls.push(["keepScreenOn", active]),
                    setOrientation: mode => uiCalls.push(["orientation", mode]),
                    writeClipboard: text => { uiCalls.push(["writeClipboard", text]); return true; },
                },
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
        self.page.evaluate("phoneState({sharing:true, controlRequested:true, inputEnabled:true, invite:'test', message:'共享中'})")
        self.assertTrue(self.page.locator("#phone-allow-input").is_disabled())
        self.assertTrue(self.page.locator("#phone-view-only").is_visible())
        self.assertTrue(self.page.locator("#phone-link-warning").is_visible())
        self.page.locator("#phone-copy").tap()
        self.page.locator("#phone-view-only").tap()
        self.page.locator("#phone-stop").tap()
        self.assertEqual(self.page.evaluate("requests.slice(1)"), [
            ["accessibility", False], ["start", True], ["copy", False], ["viewOnly", False], ["stop", False]])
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
        # Default Android mode is Virtual Touchpad; switch to Direct Touch to verify 左键/右键/滚动.
        self.assertEqual(self.page.locator("#android-mode-touchpad").get_attribute("aria-pressed"), "true")
        self.page.locator("#android-mode-direct").tap()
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

    def test_touchpad_pinch_zoom_quick_keys_and_back_hierarchy(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'windows', input:true, positionedWheel:true, clipboard:true})")
        self.assertTrue(self.page.locator(".phone-vcursor").is_visible())
        self.assertFalse(self.page.locator("#android-quick-keys").is_visible())

        # Touchpad 1-finger drag moves remote cursor without sending button events.
        bounds = self.page.locator("#screen").bounding_box()
        cx, cy = bounds["x"] + bounds["width"] / 2, bounds["y"] + bounds["height"] / 2
        cdp = self.page.context.new_cdp_session(self.page)
        for kind, points in [
            ("touchStart", [{"x": cx - 20, "y": cy, "id": 1}]),
            ("touchMove", [{"x": cx + 30, "y": cy + 15, "id": 1}]),
            ("touchEnd", []),
        ]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        moves = self.page.evaluate("delivered.filter(e => e.type === 'move')")
        buttons = self.page.evaluate("delivered.filter(e => e.type === 'button')")
        self.assertGreaterEqual(len(moves), 1)
        self.assertEqual(buttons, [])

        # 2-finger pinch zooms #screen-stage and reveals the 1x reset chip.
        for kind, points in [
            ("touchStart", [{"x": cx - 35, "y": cy, "id": 1}, {"x": cx + 35, "y": cy, "id": 2}]),
            ("touchMove", [{"x": cx - 80, "y": cy, "id": 1}, {"x": cx + 80, "y": cy, "id": 2}]),
            ("touchEnd", []),
        ]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        self.assertTrue(self.page.locator("#android-zoom-reset").is_visible())
        self.assertIn("scale(", self.page.locator("#screen-stage").evaluate("el => el.style.transform"))

        # Quick-key strip toggles open and sends real remote key combos.
        self.page.locator("#android-quick-keys-toggle").tap()
        self.assertTrue(self.page.locator("#android-quick-keys").is_visible())
        self.page.evaluate("delivered.length = 0")
        self.page.locator('[data-quick-key="copy"]').tap()
        key_events = self.page.evaluate("delivered.filter(e => e.type === 'key').map(e => [e.code, e.down])")
        self.assertEqual(key_events, [
            ["ControlLeft", True], ["KeyC", True], ["KeyC", False], ["ControlLeft", False],
        ])

        # 2-finger tap sends right-click; 2-finger drag sends smooth remote mouse wheel.
        self.page.evaluate("delivered.length = 0")
        for kind, points in [
            ("touchStart", [{"x": cx - 25, "y": cy, "id": 1}, {"x": cx + 25, "y": cy, "id": 2}]),
            ("touchEnd", []),
        ]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        rclick = self.page.evaluate("delivered.filter(e => e.type === 'button').map(e => [e.button, e.down])")
        self.assertEqual(rclick, [[2, True], [2, False]])

        self.page.evaluate("delivered.length = 0")
        for kind, points in [
            ("touchStart", [{"x": cx - 25, "y": cy + 20, "id": 1}, {"x": cx + 25, "y": cy + 20, "id": 2}]),
            ("touchMove", [{"x": cx - 25, "y": cy - 10, "id": 1}, {"x": cx + 25, "y": cy - 10, "id": 2}]),
            ("touchEnd", []),
        ]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        wheels = self.page.evaluate("delivered.filter(e => e.type === 'wheel')")
        self.assertGreaterEqual(len(wheels), 1)
        self.assertGreater(wheels[0]["deltaY"], 0)

        # Open text dialog too: Back closes dialog -> quick-keys -> zoom -> disconnect.
        self.page.locator("#android-type").tap()
        self.assertTrue(self.page.locator(".phone-text-dialog").is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertFalse(self.page.locator(".phone-text-dialog").is_visible())
        self.assertTrue(self.page.locator("#android-quick-keys").is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertFalse(self.page.locator("#android-quick-keys").is_visible())
        self.assertTrue(self.page.locator("#android-zoom-reset").is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertFalse(self.page.locator("#android-zoom-reset").is_visible())
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#invite").is_visible())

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
        # Open IME dialog, quick-keys, and pinch zoom, then enter Android PiP mode:
        # HUD, toolbar, quick-keys, cursor, zoom reset chip, and dialog must hide cleanly and zoom resets to 1x.
        bounds = self.page.locator("#screen").bounding_box()
        cx, cy = bounds["x"] + bounds["width"] / 2, bounds["y"] + bounds["height"] / 2
        cdp = self.page.context.new_cdp_session(self.page)
        for kind, points in [
            ("touchStart", [{"x": cx - 35, "y": cy, "id": 1}, {"x": cx + 35, "y": cy, "id": 2}]),
            ("touchMove", [{"x": cx - 80, "y": cy, "id": 1}, {"x": cx + 80, "y": cy, "id": 2}]),
            ("touchEnd", []),
        ]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        self.assertTrue(self.page.locator("#android-zoom-reset").is_visible())
        self.page.locator("#android-quick-keys-toggle").tap()
        self.assertTrue(self.page.locator("#android-quick-keys").is_visible())
        self.page.locator("#android-type").tap()
        self.assertTrue(self.page.locator(".phone-text-dialog").is_visible())
        self.page.evaluate("""() => {
            document.body.dataset.pip = "true";
            window.dispatchEvent(new CustomEvent("linzhuo-phone-pip", { detail: { active: true } }));
        }""")
        self.assertFalse(self.page.locator("#remote-hud").is_visible())
        self.assertFalse(self.page.locator(".phone-tools").is_visible())
        self.assertFalse(self.page.locator("#android-quick-keys").is_visible())
        self.assertFalse(self.page.locator("#android-zoom-reset").is_visible())
        self.assertFalse(self.page.locator(".phone-vcursor").is_visible())
        self.assertFalse(self.page.locator(".phone-text-dialog").is_visible())
        self.assertEqual(self.page.locator("#screen-stage").evaluate("el => el.style.transform"), "")
        self.assertTrue(self.page.locator("#screen").is_visible())
        # Exiting PiP restores HUD and toolbar normally while keeping zoom reset at 1x.
        self.page.evaluate("""() => {
            delete document.body.dataset.pip;
            window.dispatchEvent(new CustomEvent("linzhuo-phone-pip", { detail: { active: false } }));
        }""")
        self.assertTrue(self.page.locator("#remote-hud").is_visible())
        self.assertTrue(self.page.locator(".phone-tools").is_visible())
        self.assertFalse(self.page.locator("#android-zoom-reset").is_visible())
        self.assertFalse(self.page.locator("#android-quick-keys").is_visible())
        # Disconnecting notifies Android that PiP is no longer active.
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertEqual(self.page.evaluate("pipStates.at(-1)"), [False, 0, 0])

    def test_keyboard_drawer_linux_ascii_combos_sas_and_clipboard_pull(self):
        # Linux host (clipboard=false): keyboard drawer still allows direct ASCII typing & keys
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'linux', input:true, clipboard:false})")
        self.page.locator("#mobile-keyboard").tap()
        self.assertTrue(self.page.locator("#mobile-kbd-drawer").is_visible())
        self.assertTrue(self.page.locator("#mobile-combo-sas").is_hidden())
        self.assertTrue(self.page.locator("#mobile-clip-pull").is_hidden())

        self.page.evaluate("delivered.length = 0")
        self.page.locator("#mobile-live-input").fill("Ab1!")
        self.page.locator("#mobile-live-send").tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertIn(("ShiftLeft", True), keys)
        self.assertIn(("KeyA", True), keys)
        self.assertIn(("KeyB", True), keys)
        self.assertIn(("Digit1", True), keys)

        # Sticky Ctrl + Escape + macOS Cmd label + Windows SAS + copy-only + reverse clipboard pull
        self.page.evaluate("delivered.length = 0")
        self.page.locator('[data-mod="ControlLeft"]').tap()
        self.page.locator('[data-key="Escape"]').tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertEqual(keys, [("ControlLeft", True), ("Escape", True), ("Escape", False), ("ControlLeft", False)])

        self.page.evaluate("announce({hostOS:'darwin', input:true, clipboard:true})")
        self.assertEqual(self.page.locator("#mobile-meta-key").inner_text(), "Cmd")
        self.page.evaluate("delivered.length = 0")
        self.page.locator('[data-combo="copy"]').tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertEqual(keys, [("MetaLeft", True), ("KeyC", True), ("KeyC", False), ("MetaLeft", False)])

        # Windows unattended host with clipboardWriteOnly: SAS, copy-only, and reverse clipboard read
        self.page.evaluate("announce({hostOS:'windows', serviceMode:true, input:true, clipboard:true, clipboardWriteOnly:true})")
        self.assertTrue(self.page.locator("#mobile-combo-sas").is_visible())
        self.assertTrue(self.page.locator("#mobile-clip-pull").is_visible())
        self.assertTrue(self.page.locator("#mobile-live-copy").is_visible())
        self.page.evaluate("delivered.length = 0")
        self.page.locator("#mobile-combo-sas").tap()
        self.assertTrue(any(e["type"] == "sas" for e in self.page.evaluate("delivered")))

        self.page.evaluate("delivered.length = 0")
        self.page.locator("#mobile-live-input").fill("仅复制测试")
        self.page.locator("#mobile-live-copy").tap()
        paste_req = self.page.evaluate("delivered.find(e => e.type === 'clipboard-paste')")
        self.assertIsNotNone(paste_req)
        self.assertEqual(paste_req["text"], "仅复制测试")
        self.assertTrue(paste_req["writeOnly"])
        self.page.evaluate("id => window.dispatchControl({type:'clipboard-result', id, clipboardOnly:true})", paste_req["id"])

        self.page.evaluate("delivered.length = 0; uiCalls.length = 0")
        self.page.locator("#mobile-clip-pull").tap()
        req = self.page.evaluate("delivered.find(e => e.type === 'clipboard-read')")
        self.assertIsNotNone(req)
        self.page.evaluate("id => window.dispatchControl({type:'clipboard-result', id, text:'验证码 839201'})", req["id"])
        self.page.wait_for_function("uiCalls.some(c => c[0] === 'writeClipboard' && c[1] === '验证码 839201')")
        self.assertEqual(self.page.locator("#mobile-live-input").input_value(), "验证码 839201")

        # Back button closes drawer first before disconnecting
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#mobile-kbd-drawer").is_hidden())
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())

    def test_rotate_collapse_and_keep_screen_on(self):
        self.page.evaluate("uiCalls.length = 0; prepareMobileSession(); announce({hostOS:'windows', input:true})")
        self.assertIn(["keepScreenOn", True], self.page.evaluate("uiCalls"))
        self.page.locator("#mobile-rotate").tap()
        self.assertIn(["orientation", "landscape"], self.page.evaluate("uiCalls"))
        self.assertEqual(self.page.locator("#mobile-rotate").inner_text(), "竖屏")

        self.page.locator("#mobile-collapse").tap()
        self.assertTrue(self.page.locator("#mobile-expand").is_visible())
        self.assertFalse(self.page.locator(".phone-tools").is_visible())
        self.page.locator("#mobile-expand").tap()
        self.assertTrue(self.page.locator(".phone-tools").is_visible())

        self.page.locator("#android-disconnect").tap()
        calls = self.page.evaluate("uiCalls")
        self.assertEqual(calls[-1][0] in ("keepScreenOn", "orientation"), True)
        self.assertIn(["keepScreenOn", False], calls)
        self.assertIn(["orientation", "auto"], calls)

    def test_phone_to_phone_gestures_navigation_local_vs_remote_pinch(self):
        # Connect to Android 0.3.0+ host (landscape 640x360 video matches androidLandscape=True)
        self.page.evaluate("""() => {
            prepareMobileSession();
            announce({hostOS:'android', input:true, androidRecents:true, androidGestureEpoch:7, androidLandscape:true});
        }""")
        # Desktop controls & virtual cursor must be hidden; Android host nav + remote pinch must be visible.
        self.assertFalse(self.page.locator(".phone-vcursor").is_visible())
        self.assertFalse(self.page.locator("#android-mode-touchpad").is_visible())
        self.assertFalse(self.page.locator("#android-quick-keys-toggle").is_visible())
        self.assertFalse(self.page.locator("#mobile-keyboard").is_visible())
        self.assertFalse(self.page.locator("#android-type").is_visible())
        self.assertTrue(self.page.locator('[data-android-key="BrowserBack"]').is_visible())
        self.assertTrue(self.page.locator('[data-android-key="Home"]').is_visible())
        self.assertTrue(self.page.locator('[data-android-key="AppSwitch"]').is_visible())
        self.assertTrue(self.page.locator("#mobile-remote-pinch").is_visible())
        self.assertEqual(self.page.locator("#mobile-remote-pinch").get_attribute("aria-pressed"), "false")

        # Bottom Back / Home / Recents buttons send Android navigation key events.
        self.page.evaluate("delivered.length = 0")
        for code in ("BrowserBack", "Home", "AppSwitch"):
            self.page.locator(f'[data-android-key="{code}"]').tap()
        nav_keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertEqual(nav_keys, [
            ("BrowserBack", True), ("BrowserBack", False),
            ("Home", True), ("Home", False),
            ("AppSwitch", True), ("AppSwitch", False),
        ])

        # 1-finger swipe sends a single android-gesture message (epoch=7) with 1 stroke, NO mouse button events.
        box = self.page.locator(".picture").bounding_box()
        x1, y1 = box["x"] + box["width"] * 0.25, box["y"] + box["height"] * 0.5
        x2, y2 = box["x"] + box["width"] * 0.75, box["y"] + box["height"] * 0.5
        cdp = self.page.context.new_cdp_session(self.page)
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": x1, "y": y1, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": x2, "y": y2, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        events = self.page.evaluate("delivered")
        gestures = [e for e in events if e["type"] == "android-gesture"]
        self.assertEqual(len(gestures), 1)
        self.assertEqual(gestures[0]["epoch"], 7)
        self.assertEqual(len(gestures[0]["paths"]), 1)
        self.assertFalse(any(e["type"] in ("button", "move", "wheel") for e in events))

        # 2-finger pinch with "双指控对方" OFF zooms local viewport ONLY and sends ZERO remote gestures/wheel.
        cx, cy = box["x"] + box["width"] * 0.5, box["y"] + box["height"] * 0.5
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 25, "y": cy, "id": 1}, {"x": cx + 25, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": cx - 65, "y": cy, "id": 1}, {"x": cx + 65, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        self.assertTrue(self.page.locator("#android-zoom-reset").is_visible())
        self.assertEqual([e for e in self.page.evaluate("delivered") if e["type"] in ("android-gesture", "button", "wheel")], [])
        self.page.locator("#android-zoom-reset").tap()
        self.assertFalse(self.page.locator("#android-zoom-reset").is_visible())

        # Enable "双指控对方": 2-finger pinch sends a 2-path android-gesture and does NOT locally zoom!
        self.page.locator("#mobile-remote-pinch").tap()
        self.assertEqual(self.page.locator("#mobile-remote-pinch").get_attribute("aria-pressed"), "true")
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 25, "y": cy, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 25, "y": cy, "id": 1}, {"x": cx + 25, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": cx - 55, "y": cy, "id": 1}, {"x": cx + 55, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": [{"x": cx + 55, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        remote_gestures = [e for e in self.page.evaluate("delivered") if e["type"] == "android-gesture"]
        self.assertEqual(len(remote_gestures), 1)
        self.assertEqual(remote_gestures[0]["epoch"], 7)
        self.assertEqual(len(remote_gestures[0]["paths"]), 2)
        self.assertFalse(self.page.locator("#android-zoom-reset").is_visible())

        # Legacy Android 0.2.0 host (no recents, no androidGestureEpoch): keeps Back/Home, hides Recents & Pinch.
        self.page.evaluate("announce({hostOS:'android', input:true})")
        self.assertTrue(self.page.locator('[data-android-key="BrowserBack"]').is_visible())
        self.assertTrue(self.page.locator('[data-android-key="Home"]').is_visible())
        self.assertFalse(self.page.locator('[data-android-key="AppSwitch"]').is_visible())
        self.assertFalse(self.page.locator("#mobile-remote-pinch").is_visible())

        # Revoking control on Android host shows view-only message and hides nav buttons.
        self.page.evaluate("announce({hostOS:'android', input:false})")
        self.assertTrue(self.page.locator(".phone-view-only").is_visible())
        self.assertIn("仅观看", self.page.locator(".phone-view-only").inner_text())
        self.assertFalse(self.page.locator('[data-android-key="BrowserBack"]').is_visible())

        # Switching to a Windows desktop host restores touchpad mode & desktop controls cleanly!
        self.page.evaluate("announce({hostOS:'windows', input:true, positionedWheel:true, clipboard:true})")
        self.assertTrue(self.page.locator("#android-mode-touchpad").is_visible())
        self.assertTrue(self.page.locator(".phone-vcursor").is_visible())
        self.assertTrue(self.page.locator("#android-quick-keys-toggle").is_visible())
        self.assertFalse(self.page.locator('[data-android-key="BrowserBack"]').is_visible())


if __name__ == "__main__":
    unittest.main()
