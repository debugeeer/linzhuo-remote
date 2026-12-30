"""Linux local sharing page with a simulated incoming discovery request."""

import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://127.0.0.1:48733"


class LinuxApprovalTest(unittest.TestCase):
    def test_incoming_request_from_sharing_page(self):
        with sync_playwright() as driver:
            browser = driver.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
            try:
                for action in ("allow", "reject", "withdraw", "expired", "remember", "once"):
                    with self.subTest(action=action):
                        page = browser.new_page(locale="zh-CN")
                        try:
                            self.check_request(page, action)
                        finally:
                            page.close()
            finally:
                browser.close()

    def check_request(self, page, action):
        decisions = []
        forgotten = []
        status = {
            "available": True, "name": "Linux", "state": "waiting", "devices": [],
            "platform": "linux", "listenPort": 48731, "invite": "lanremote://test",
            "request": {"id": "pending", "name": "Mac", "address": "192.0.2.10", "canRemember": action in ("remember", "once")},
        }

        def respond(route):
            req = route.request
            path = urlsplit(req.url).path
            if path.startswith("/api/host/"):
                self.assertEqual(req.headers.get("x-lanremote-desktop"), "test-share-key")
                if path == "/api/host/approve" and req.method == "POST":
                    decisions.append(req.post_data_json)
                    status["rememberedControllers"] = int(req.post_data_json.get("remember", False))
                    status["request"] = None
                    if action == "expired":
                        route.fulfill(status=409, json={"error": "该连接请求已失效，请让主控设备重新发起请求"})
                        return
                elif path == "/api/host/forget-controllers" and req.method == "POST":
                    forgotten.append(req.post_data_json)
                    status["rememberedControllers"] = 0
                elif path != "/api/host/status" or req.method != "GET":
                    route.abort()
                    return
                route.fulfill(json=status)
                return
            asset = WEB / (path.lstrip("/") or "index.html")
            if asset.parent == WEB and asset.is_file():
                mime = {".js": "text/javascript", ".css": "text/css", ".html": "text/html"}
                route.fulfill(path=asset, content_type=mime.get(asset.suffix))
            else:
                route.fulfill(status=404)

        page.route("**/*", respond)
        page.goto(ORIGIN + "/#share=test-share-key")
        expect(page.locator("#incoming")).to_be_visible()
        page.reload()
        expect(page.locator("#requester-name")).to_have_text("Mac")
        expect(page.locator("#requester-address")).to_have_text("192.0.2.10")
        expect(page.locator("#host-invite")).to_have_value("lanremote://test")
        self.assertEqual(decisions, [])
        if action == "withdraw":
            status["request"] = None
            expect(page.locator("#incoming")).to_be_hidden()
            expect(page.locator("#request-feedback")).to_contain_text("请求已结束")
            self.assertEqual(decisions, [])
            return

        allow = action != "reject"
        primary = page.locator("#allow-request")
        if action in ("remember", "once"):
            expect(primary).to_have_text("允许并记住")
            expect(page.locator("#allow-once")).to_be_visible()
        else:
            expect(primary).to_have_text("允许本次连接")
            expect(page.locator("#allow-once")).to_be_hidden()
        page.locator("#allow-once" if action == "once" else "#allow-request" if allow else "#reject-request").click()
        expect(page.locator("#incoming")).to_be_hidden()
        feedback = {"allow": "已允许 Mac", "once": "已允许 Mac", "remember": "已允许并记住 Mac", "reject": "已拒绝 Mac", "expired": "该连接请求已失效"}
        expect(page.locator("#request-feedback")).to_contain_text(feedback[action])
        expected = {"id": "pending", "allow": allow}
        if action == "remember":
            expected["remember"] = True
            page.locator("#forget-controllers").click()
            expect(page.locator("#forget-controllers")).to_be_hidden()
            self.assertEqual(forgotten, [{}])
        self.assertEqual(decisions, [expected])
