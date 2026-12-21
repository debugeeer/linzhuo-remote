"""Exercise the actual visibility timers without a real host or media."""

from datetime import datetime, timezone
import os
import unittest

from playwright.sync_api import sync_playwright

if __package__:
    from .test_key_release import ORIGIN, serve_viewer
else:
    from test_key_release import ORIGIN, serve_viewer


SETUP = """
window.messages = [];
const background = {key: "A", name: "A", backgroundPauseSupported: true,
    backgroundMode: "native-fps", hasFrame: true,
    control: {readyState: "open", send: value => window.messages.push(JSON.parse(value))}};
const sibling = {key: "B", name: "B", backgroundPauseSupported: true,
    backgroundMode: "quick-pause", hasFrame: true,
    control: {readyState: "open", send: () => {}}};
sessions.set("A", background);
remote.hidden = false;
window.setFrameReady = value => { background.hasFrame = value; };
window.replaceSession = () => sessions.set("A", {key: "A"});
window.switchTab = (visible, mode = "native-fps", toSibling = false) => {
    background.backgroundMode = mode;
    if (toSibling) {
        sessions.set("B", sibling);
    } else {
        sessions.delete("B");
    }
    active = visible ? background : (toSibling ? sibling : null);
    syncSessionVisibility();
};
window.testLocalCursor = () => {
    const pic = document.createElement("div");
    pic.className = "picture";
    screenStage.append(pic);
    const curSession = {
        key: "C", name: "C", hasFrame: true,
        peer: {connectionState: "connected"},
        control: {readyState: "open", send: () => {}},
        pointer: {readyState: "open", bufferedAmount: 0, send: () => {}},
        picture: pic,
        localCursorSupported: true,
        remoteCursor: {shape: "default"},
    };
    sessions.set("C", curSession);
    active = curSession;
    captureInput();
    const initialHidden = screen.dataset.hideCursor;
    const initialShape = pic.dataset.remoteCursor;
    curSession.remoteCursor = normalizeRemoteCursor({type: "cursor", shape: "text"});
    applyRemoteCursor(curSession);
    const textComputed = getComputedStyle(pic).cursor;
    const png1x1 = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";
    curSession.remoteCursor = normalizeRemoteCursor({type: "cursor", shape: "custom", data: png1x1, hotX: 4, hotY: 5});
    applyRemoteCursor(curSession);
    const customStyle = pic.style.cursor;
    releaseInput();
    const releasedStyle = pic.style.cursor;
    const releasedAttr = pic.dataset.remoteCursor || "";
    sessions.delete("C");
    pic.remove();
    return {initialHidden, initialShape, textComputed, customStyle, releasedStyle, releasedAttr};
};
window.testUIPIBlockedToast = () => {
    const control = Object.assign(new EventTarget(), {readyState: "open", send: () => {}, close: () => {}});
    const peer = Object.assign(new EventTarget(), {connectionState: "connected", close: () => {}});
    const uipiSession = {
        key: "U", name: "eagle", hasFrame: true,
        peer, control,
        pointer: {readyState: "open", bufferedAmount: 0, send: () => {}},
    };
    sessions.set("U", uipiSession);
    active = uipiSession;
    monitorSession(uipiSession);
    const notice = "被控端当前以普通桌面权限运行，Windows 拦截了对高权限弹窗的点击";
    control.dispatchEvent(new MessageEvent("message", {
        data: JSON.stringify({type: "uipi-blocked", message: notice}),
    }));
    const shown = !switchFeedback.hidden;
    const isError = switchFeedback.dataset.error || "";
    const text = switchFeedback.textContent || "";
    sessions.delete("U");
    return {shown, isError, text};
};
window.isSwitchToastHidden = () => switchFeedback.hidden;
"""


class BackgroundTest(unittest.TestCase):
    def test_background_timers(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
            page = browser.new_page()
            page.clock.install(time=datetime(2026, 1, 1, tzinfo=timezone.utc))
            page.clock.pause_at(datetime(2026, 1, 1, 0, 1, tzinfo=timezone.utc))
            page.route("**/*", lambda route: serve_viewer(route, SETUP))
            page.goto(ORIGIN)
            page.evaluate("switchTab(false)")
            page.clock.fast_forward(7900)
            page.evaluate("switchTab(true)")
            page.clock.fast_forward(30000)
            self.assertEqual(page.evaluate("messages"), [])
            page.evaluate("switchTab(false)")
            page.clock.fast_forward(8000)
            lower = {"type": "visibility", "hidden": True, "standby": True}
            resume = {"type": "visibility", "hidden": False}
            pause = {"type": "visibility", "hidden": True}
            self.assertEqual(page.evaluate("messages"), [lower])
            page.evaluate("switchTab(true)")
            self.assertEqual(page.evaluate("messages"), [lower, resume])
            page.evaluate("messages.length = 0; switchTab(false)")
            page.clock.fast_forward(29999)
            self.assertEqual(page.evaluate("messages"), [lower])
            page.clock.fast_forward(1)
            page.evaluate("switchTab(true)")
            self.assertEqual(page.evaluate("messages"), [lower, pause, resume])
            page.evaluate("messages.length = 0; switchTab(false, '')")
            page.clock.fast_forward(30000)
            page.evaluate("switchTab(true, '')")
            self.assertEqual(page.evaluate("messages"), [pause, resume])
            page.evaluate("messages.length = 0; switchTab(false, 'quick-pause')")
            self.assertEqual(page.evaluate("messages"), [lower])
            page.clock.fast_forward(14999)
            page.evaluate("switchTab(true, 'quick-pause')")
            page.clock.fast_forward(15000)
            self.assertEqual(page.evaluate("messages"), [lower, resume])
            page.evaluate("messages.length = 0; switchTab(false, 'quick-pause')")
            page.clock.fast_forward(15000)
            page.evaluate("switchTab(true, 'quick-pause')")
            self.assertEqual(page.evaluate("messages"), [lower, pause, resume])
            # Switching to another active remote tab holds the sibling stream warm for 3 minutes
            # so switching back within 3 minutes avoids a 0.5s FFmpeg restart, while leaving to Home
            # shortens the timer back to 15 seconds.
            page.evaluate("messages.length = 0; switchTab(false, 'quick-pause', true)")
            self.assertEqual(page.evaluate("messages"), [lower])
            page.clock.fast_forward(120000)
            self.assertEqual(page.evaluate("messages"), [lower])
            page.evaluate("switchTab(true, 'quick-pause', true)")
            self.assertEqual(page.evaluate("messages"), [lower, resume])
            page.evaluate("messages.length = 0; switchTab(false, 'quick-pause', true)")
            page.clock.fast_forward(179999)
            self.assertEqual(page.evaluate("messages"), [lower])
            page.clock.fast_forward(1)
            page.evaluate("switchTab(true, 'quick-pause', true)")
            self.assertEqual(page.evaluate("messages"), [lower, pause, resume])
            page.evaluate("messages.length = 0; switchTab(false, 'quick-pause', true)")
            page.clock.fast_forward(5000)
            page.evaluate("switchTab(false, 'quick-pause', false)")
            page.clock.fast_forward(15000)
            self.assertEqual(page.evaluate("messages"), [lower, pause])
            page.evaluate("switchTab(true, 'quick-pause', false)")
            cursor_res = page.evaluate("testLocalCursor()")
            self.assertEqual(cursor_res["initialHidden"], "false")
            self.assertEqual(cursor_res["initialShape"], "default")
            self.assertEqual(cursor_res["textComputed"], "text")
            self.assertIn("4 5", cursor_res["customStyle"])
            self.assertEqual(cursor_res["releasedStyle"], "")
            self.assertEqual(cursor_res["releasedAttr"], "")
            uipi_res = page.evaluate("testUIPIBlockedToast()")
            self.assertTrue(uipi_res["shown"])
            self.assertEqual(uipi_res["isError"], "true")
            self.assertIn("高权限弹窗", uipi_res["text"])
            page.clock.fast_forward(8500)
            self.assertTrue(page.evaluate("isSwitchToastHidden()"))
            page.evaluate("switchTab(true, 'quick-pause', false)")
            page.evaluate("messages.length = 0; setFrameReady(false); switchTab(false, 'quick-pause')")
            page.clock.fast_forward(15000)
            self.assertEqual(page.evaluate("messages"), [])
            page.evaluate("setFrameReady(true); switchTab(false); replaceSession()")
            page.clock.fast_forward(30000)
            self.assertEqual(page.evaluate("messages"), [])
            browser.close()


if __name__ == "__main__":
    unittest.main()
