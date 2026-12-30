"""Export local diagnostics from the Linux sharing page."""

import os
import unittest
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://127.0.0.1:48733"


class LinuxLogsTest(unittest.TestCase):
    def test_download_stays_on_sharing_page(self):
        requests = []

        def respond(route):
            request = route.request
            url = urlsplit(request.url)
            if url.path.startswith("/api/host/"):
                self.assertEqual(request.headers.get("x-lanremote-desktop"), "test-share-key")
                if url.path == "/api/host/status":
                    route.fulfill(json={"available": True, "name": "Linux", "state": "idle", "devices": []})
                elif url.path == "/api/host/logs":
                    query = parse_qs(url.query)
                    requests.append(query)
                    mode = query["mode"][0]
                    line = f"Linux diagnostic {mode}"
                    route.fulfill(json={
                        "reports": [{"local": True, "device": "Linux", "mode": mode, "lines": [line]}],
                        "formatted": line + "\n",
                    })
                else:
                    route.fulfill(status=404)
                return
            asset = WEB / (url.path.lstrip("/") or "index.html")
            if asset.parent == WEB and asset.is_file():
                mime = {".js": "text/javascript", ".css": "text/css", ".html": "text/html"}
                route.fulfill(path=asset, content_type=mime.get(asset.suffix))
            else:
                route.fulfill(status=404)

        with sync_playwright() as driver:
            browser = driver.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
            try:
                page = browser.new_page(locale="zh-CN", accept_downloads=True, viewport={"width": 390, "height": 844})
                page.route("**/*", respond)
                launch_url = ORIGIN + "/#share=test-share-key"
                page.goto(launch_url)
                page.get_by_role("button", name="本机日志").click()
                expect(page.get_by_role("dialog", name="本机诊断日志")).to_be_visible()
                expect(page.locator("#logs-content")).to_have_text("Linux diagnostic summary")
                page.locator("#logs-mode").select_option("raw")
                expect(page.locator("#logs-content")).to_have_text("Linux diagnostic raw")
                with page.expect_download() as result:
                    page.get_by_role("button", name="导出报告").click()
                download = result.value
                self.assertTrue(download.suggested_filename.startswith("linzhuo-local-logs-"))
                self.assertEqual(download.path().read_text(encoding="utf-8"), "Linux diagnostic raw\n")
                expect(page).to_have_url(launch_url)
                self.assertEqual(page.context.pages, [page])
            finally:
                browser.close()

        self.assertEqual([query["target"] for query in requests], [["local"], ["local"]])
