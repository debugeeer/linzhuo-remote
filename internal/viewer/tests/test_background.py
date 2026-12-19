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
sessions.set("A", background);
remote.hidden = false;
window.setFrameReady = value => { background.hasFrame = value; };
window.replaceSession = () => sessions.set("A", {key: "A"});
window.switchTab = (visible, mode = "native-fps") => {
    background.backgroundMode = mode;
    active = visible ? background : null;
    syncSessionVisibility();
};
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
            page.evaluate("messages.length = 0; setFrameReady(false); switchTab(false, 'quick-pause')")
            page.clock.fast_forward(15000)
            self.assertEqual(page.evaluate("messages"), [])
            page.evaluate("setFrameReady(true); switchTab(false); replaceSession()")
            page.clock.fast_forward(30000)
            self.assertEqual(page.evaluate("messages"), [])
            browser.close()


if __name__ == "__main__":
    unittest.main()
