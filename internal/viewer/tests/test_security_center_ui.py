"""End-to-end Playwright verification for the Security & Trust Overview Card."""

import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://127.0.0.1:48733"


class SecurityCenterUITest(unittest.TestCase):
    def test_security_card_overview_revoke_and_two_step_lockdown(self):
        revoked_ids = []
        lockdown_calls = []

        overview = {
            "activeScreen": 1,
            "activeTerminal": 1,
            "activeTunnels": 1,
            "activeWebShare": 0,
            "activeKVM": 0,
            "activeAIHub": 1,
            "activeTotal": 4,
            "trustedPeers": [
                {
                    "id": "aabbccddeeff",
                    "name": "Office-Mac",
                    "address": "192.168.10.21",
                    "lastSeen": "2026-12-31T08:00:00Z",
                },
                {
                    "id": "112233445566",
                    "name": "Lab-PC",
                    "address": "192.168.10.22",
                    "lastSeen": "2026-12-31T07:50:00Z",
                },
            ],
            "audit": [
                {
                    "time": "2026-12-31T08:05:00Z",
                    "kind": "screen",
                    "peer": "192.168.10.21",
                    "action": "session_start",
                    "outcome": "ok",
                    "detail": "远程桌面控制",
                },
                {
                    "time": "2026-12-31T08:04:00Z",
                    "kind": "mcp",
                    "peer": "Claude",
                    "action": "capture_screen",
                    "outcome": "ok",
                    "detail": "Lab-PC",
                },
            ],
            "policySummary": {
                "mode": "known",
                "viewOnly": False,
                "denyFiles": True,
                "denyLogs": False,
                "denyUpdate": False,
                "allowTerminal": True,
                "allowTunnels": True,
            },
            "canLockScreen": True,
        }

        status = {
            "available": True,
            "name": "Studio-PC",
            "defaultName": "Studio-PC",
            "state": "connected",
            "platform": "windows",
            "rememberedControllers": 2,
            "devices": [],
        }

        access = {
            "mode": "known",
            "denyLogs": False,
            "denyUpdates": False,
            "denyFiles": True,
            "proxyPort": 0,
            "service": False,
            "canRequireLANApproval": True,
            "requireLANApproval": False,
            "canCurtain": True,
            "curtainFor": "",
            "canLock": True,
            "lockOnDisconnect": False,
            "available": [],
        }

        def respond(route):
            req = route.request
            path = urlsplit(req.url).path
            if path == "/api/host/status":
                route.fulfill(json=status)
                return
            if path == "/api/host/access":
                route.fulfill(json=access)
                return
            if path == "/api/host/tools-policy":
                route.fulfill(json={"allowTerminal": True, "allowTunnel": True})
                return
            if path == "/api/security/overview":
                route.fulfill(json=overview)
                return
            if path == "/api/security/revoke-peer" and req.method == "POST":
                payload = req.post_data_json
                target_id = payload["id"]
                revoked_ids.append(target_id)
                overview["trustedPeers"] = [p for p in overview["trustedPeers"] if p["id"] != target_id]
                overview["audit"].insert(0, {
                    "time": "2026-12-31T08:06:00Z",
                    "kind": "trust",
                    "peer": "local",
                    "action": "peer_revoked",
                    "outcome": "ok",
                    "detail": target_id,
                })
                route.fulfill(json=overview)
                return
            if path == "/api/security/emergency-lockdown" and req.method == "POST":
                payload = req.post_data_json
                lockdown_calls.append(payload)
                disconnected = overview["activeTotal"]
                overview["activeScreen"] = 0
                overview["activeTerminal"] = 0
                overview["activeTunnels"] = 0
                overview["activeAIHub"] = 0
                overview["activeTotal"] = 0
                overview["audit"].insert(0, {
                    "time": "2026-12-31T08:07:00Z",
                    "kind": "lockdown",
                    "peer": "local",
                    "action": "emergency_lockdown",
                    "outcome": "ok",
                    "detail": f"断开 {disconnected} 项活跃连接",
                })
                route.fulfill(json={
                    "disconnected": disconnected,
                    "screenLocked": bool(payload.get("lockScreen")),
                    "lockError": "",
                    "overview": overview,
                })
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
                page = browser.new_page(locale="zh-CN", viewport={"width": 960, "height": 760})
                page.route("**/*", respond)
                page.goto(ORIGIN + "/#desktop=test-desktop-key")

                page.locator("#open-settings").click()
                page.locator('.settings-nav-item[data-settings-tab="host"]').click()

                card = page.locator("#security-trust-card")
                expect(card).to_be_visible()
                expect(card.locator("#security-active-pill")).to_have_text("当前活跃连接 · 4")
                expect(card.locator("#security-trusted-pill")).to_have_text("已记住设备 2 台")
                expect(card.locator(".security-breakdown-pill")).to_have_count(4)

                # Expand trusted controllers drawer and revoke one device.
                card.locator("#security-trusted-details summary").click()
                expect(card.locator(".security-peer-row")).to_have_count(2)
                card.locator('button[data-revoke-peer-id="aabbccddeeff"]').click()
                expect(card.locator(".security-peer-row")).to_have_count(1)
                expect(card.locator("#security-trusted-pill")).to_have_text("已记住设备 1 台")
                self.assertEqual(revoked_ids, ["aabbccddeeff"])

                # Expand audit drawer and verify recent events appear.
                card.locator("#security-audit-details summary").click()
                expect(card.locator(".security-audit-row")).to_have_count(3)
                expect(card.locator(".security-audit-row").first).to_contain_text("撤销设备授权")

                # 2-step emergency confirmation: trigger + cancel sends NO lockdown POST.
                card.locator("#security-lockdown-trigger").click()
                expect(card.locator("#security-lockdown-confirm")).to_be_visible()
                card.locator("#security-lockdown-cancel").click()
                expect(card.locator("#security-lockdown-confirm")).to_be_hidden()
                self.assertEqual(lockdown_calls, [])

                # Step 2a: disconnect-only (without locking screen).
                card.locator("#security-lockdown-trigger").click()
                card.locator("#security-lockdown-confirm-only").click()
                expect(card.locator("#security-active-pill")).to_have_text("当前无远端接入")
                expect(card.locator("#security-active-pill")).to_have_attribute("data-state", "ok")
                expect(card.locator("#security-feedback")).to_have_text("已断开 4 项活跃连接（未锁屏）。")
                self.assertEqual(lockdown_calls, [{"lockScreen": False}])

                # Step 2b: disconnect + lock screen.
                card.locator("#security-lockdown-trigger").click()
                card.locator("#security-lockdown-confirm-lock").click()
                expect(card.locator("#security-feedback")).to_have_text("已锁定本机屏幕（当前无活跃远端连接）。")
                self.assertEqual(lockdown_calls, [{"lockScreen": False}, {"lockScreen": True}])
            finally:
                browser.close()


if __name__ == "__main__":
    unittest.main()
