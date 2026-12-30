"""4-tab desktop settings, simplified pairing modal, and overlay discovery/approval UX."""

import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://127.0.0.1:48733"


class SettingsAndOverlayUITest(unittest.TestCase):
    def test_four_tab_settings_and_overlay_flows(self):
        saved_networks = []
        forgotten = []
        status = {
            "available": True,
            "name": "MacBook",
            "defaultName": "MacBook",
            "state": "waiting",
            "platform": "darwin",
            "screenPermission": True,
            "accessibilityPermission": True,
            "micDevice": "BlackHole 2ch",
            "rememberedControllers": 2,
            "syncUpdatePeerCount": 2,
            "invite": "lanremote://192.168.10.15:48731?t=abc#fp",
            "pairingAddresses": ["192.168.10.15:48731", "100.88.1.2:48731"],
            "network": {"scope": "private"},
            "devices": [
                {"id": "lan-1", "name": "Studio-PC", "address": "192.168.10.39:48731", "link": "wired"},
                {"id": "vpn-1", "name": "Home-NAS", "address": "100.88.1.9:48731", "link": "vpn"},
            ],
            "request": {
                "id": "req-vpn",
                "name": "Home-NAS",
                "address": "100.88.1.9",
                "link": "vpn",
                "canRemember": True,
            },
        }

        def respond(route):
            req = route.request
            path = urlsplit(req.url).path
            if path.startswith("/api/host/"):
                if path == "/api/host/network" and req.method == "POST":
                    payload = req.post_data_json
                    saved_networks.append(payload)
                    status["network"] = payload
                elif path == "/api/host/forget-controllers" and req.method == "POST":
                    forgotten.append(req.post_data_json)
                    status["rememberedControllers"] = 0
                elif path == "/api/host/status" and req.method == "GET":
                    pass
                else:
                    route.fulfill(json=status)
                    return
                route.fulfill(json=status)
                return
            if path == "/api/logs/client":
                route.fulfill(status=204)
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
                page = browser.new_page(locale="zh-CN", viewport={"width": 960, "height": 720})
                page.add_init_script(
                    'window.linzhuoUpdate = async () => ({ state: "available", currentVersion: "1.0.0", version: "1.0.1" });'
                )
                page.route("**/*", respond)
                page.goto(ORIGIN + "/#desktop=test-desktop-key")

                # 1. Nearby device cards show overlay badge ONLY on vpn peer.
                expect(page.locator("#device-list .device-card")).to_have_count(2)
                expect(page.locator(".device-link-tag")).to_have_count(1)
                expect(page.locator(".device-link-tag")).to_have_text("组网")

                # 2. Overlay incoming approval clearly labels private overlay and supports remember.
                expect(page.locator("#incoming")).to_be_visible()
                expect(page.locator("#requester-address")).to_have_text("100.88.1.9 · 私有组网（需确认）")
                expect(page.locator("#allow-request")).to_have_text("允许并记住")
                expect(page.locator("#allow-once")).to_be_visible()

                # 3. Pairing modal has multi-address switch + shortcut to network settings.
                page.locator("#open-manual").click()
                expect(page.locator("#manual-backdrop")).to_be_visible()
                expect(page.locator("#host-pairing-address-row")).to_be_visible()
                page.locator("#host-pairing-address").select_option("100.88.1.2:48731")
                expect(page.locator("#host-invite")).to_have_value("lanremote://100.88.1.2:48731?t=abc#fp")
                page.locator("#open-network-settings").click()

                # 4. Jumps directly to Settings -> 被控 tab.
                expect(page.locator("#manual-backdrop")).to_be_hidden()
                expect(page.locator("#settings-backdrop")).to_be_visible()
                expect(page.locator('.settings-nav-item[data-settings-tab="host"]')).to_have_attribute("aria-selected", "true")
                expect(page.locator('.settings-pane[data-settings-pane="host"]')).to_be_visible()
                expect(page.locator('.settings-pane[data-settings-pane="general"]')).to_be_hidden()

                # 5. Ready mic and macOS permissions collapse into compact state.
                expect(page.locator("#mic-settings")).to_have_attribute("data-compact", "true")
                expect(page.locator("#mac-permissions-settings")).to_have_attribute("data-compact", "true")

                # 6. Segmented network scope + one-click save works while waiting.
                page.locator('.scope-seg-btn[data-scope-value="custom"]').click()
                expect(page.locator("#host-network-cidrs-row")).to_be_visible()
                page.locator("#host-network-cidrs").fill("192.168.10.0/24, 100.64.0.0/10")
                page.locator("#host-network-save").click()
                expect(page.locator("#host-network-feedback")).to_contain_text("已保存并生效")
                self.assertEqual(saved_networks, [{"scope": "custom", "cidrs": ["192.168.10.0/24", "100.64.0.0/10"]}])

                # 7. Clearing remembered overlay controllers works on desktop too.
                expect(page.locator("#remembered-controllers-row")).to_be_visible()
                page.locator("#forget-controllers").click()
                expect(page.locator("#remembered-controllers-row")).to_be_hidden()
                self.assertEqual(forgotten, [{}])

                # 8. Switching to Input and About tabs works cleanly.
                page.locator('.settings-nav-item[data-settings-tab="input"]').click()
                expect(page.locator("#keymap-settings")).to_be_visible()
                expect(page.locator('.settings-pane[data-settings-pane="host"]')).to_be_hidden()
                page.locator('.settings-nav-item[data-settings-tab="about"]').click()
                expect(page.locator("#software-update")).to_be_visible()
                expect(page.locator("#update-sync-all")).to_be_visible()
                expect(page.locator("#update-sync-all")).to_have_text("同步更新本机与局域网设备（含 2 台远端）")
                expect(page.locator("#diagnostics-settings")).to_be_visible()
            finally:
                browser.close()

    def test_access_settings_active_session_save_and_error_recovery(self):
        attempts = 0
        access = {
            "mode": "lan",
            "denyLogs": False,
            "denyUpdates": False,
            "denyFiles": False,
            "proxyPort": 0,
            "service": True,
            "activeSession": True,
            "activePeer": "192.168.1.5",
            "canRequireLANApproval": True,
            "requireLANApproval": False,
            "canCurtain": True,
            "curtainFor": "",
            "canLock": True,
            "lockOnDisconnect": False,
            "available": [],
        }
        status = {
            "available": True,
            "name": "Studio-PC",
            "defaultName": "Studio-PC",
            "state": "connected",
            "serviceInstalled": True,
            "serviceRunning": True,
            "serviceManaged": True,
            "platform": "windows",
            "devices": [],
        }

        def respond(route):
            nonlocal attempts
            req = route.request
            path = urlsplit(req.url).path
            if path == "/api/host/status":
                route.fulfill(json=status)
                return
            if path == "/api/host/access":
                if req.method == "GET":
                    route.fulfill(json=access)
                    return
                attempts += 1
                if attempts == 1:
                    route.fulfill(status=409, json={"error": "当前正有待确认的连接申请，请先处理后再修改权限"})
                    return
                payload = req.post_data_json
                access.update({
                    "mode": payload["mode"],
                    "denyLogs": payload["denyLogs"],
                    "denyUpdates": payload["denyUpdates"],
                    "denyFiles": payload["denyFiles"],
                    "proxyPort": payload["proxyPort"],
                    "requireLANApproval": payload.get("requireLANApproval", False),
                    "lockOnDisconnect": payload.get("lockOnDisconnect", False),
                })
                route.fulfill(json=access)
                return
            if path == "/api/logs/client":
                route.fulfill(status=204)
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
                page = browser.new_page(locale="zh-CN", viewport={"width": 960, "height": 720})
                page.route("**/*", respond)
                page.goto(ORIGIN + "/#desktop=test-desktop-key")

                page.locator("#open-settings").click()
                page.locator('.settings-nav-item[data-settings-tab="host"]').click()

                pane = page.locator(".access-controls")
                expect(pane.locator("[data-source]")).to_contain_text("192.168.1.5")
                expect(pane.locator("[data-save]")).to_be_enabled()

                pane.locator("details summary").click()
                pane.locator('input[name="denyFiles"]').check()
                pane.locator("[data-save]").click()

                # First save returns 409; message is surfaced and form stays editable for direct retry.
                expect(pane.locator("[data-message]")).to_have_text("当前正有待确认的连接申请，请先处理后再修改权限")
                expect(pane.locator("[data-save]")).to_be_enabled()

                # Retry succeeds while active session is connected.
                pane.locator("[data-save]").click()
                expect(pane.locator("[data-message]")).to_contain_text("已保存权限设置")
                expect(pane.locator('input[name="denyFiles"]')).to_be_checked()
                self.assertEqual(attempts, 2)
            finally:
                browser.close()

    def test_english_auto_and_live_language_switching(self):
        status = {
            "available": True,
            "name": "Studio-PC",
            "defaultName": "Studio-PC",
            "state": "waiting",
            "platform": "windows",
            "rememberedControllers": 2,
            "devices": [
                {"id": "vpn-1", "name": "Home-NAS", "address": "100.88.1.9:48731", "link": "vpn"},
            ],
            "request": {
                "id": "req-vpn",
                "name": "Home-NAS",
                "address": "100.88.1.9",
                "link": "vpn",
                "canRemember": True,
            },
        }

        def respond(route):
            path = urlsplit(route.request.url).path
            if path.startswith("/api/host/"):
                route.fulfill(json=status)
                return
            if path == "/api/logs/client":
                route.fulfill(status=204)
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
                page = browser.new_page(locale="en-US", viewport={"width": 960, "height": 720})
                page.route("**/*", respond)
                page.goto(ORIGIN + "/#desktop=test-desktop-key")

                # Auto-detects English on en-US browser locale.
                expect(page.locator("#nearby-heading")).to_have_text("Nearby Devices")
                expect(page.locator(".device-link-tag")).to_have_text("Mesh")
                expect(page.locator("#requester-address")).to_have_text("100.88.1.9 · Private Mesh (Approval Required)")
                expect(page.locator("#allow-request")).to_have_text("Allow & Remember")

                # Switch live to Simplified Chinese and back to English inside Settings -> General.
                page.locator("#open-settings").click()
                expect(page.locator("#settings-title")).to_have_text("Settings")
                page.locator('[data-lang-value="zh-CN"]').click()
                expect(page.locator("#settings-title")).to_have_text("设置")
                expect(page.locator("#nearby-heading")).to_have_text("附近设备")
                page.locator('[data-lang-value="en"]').click()
                expect(page.locator("#settings-title")).to_have_text("Settings")
                expect(page.locator("#nearby-heading")).to_have_text("Nearby Devices")
            finally:
                browser.close()
