"""Windowed HUD 3s auto-hide, hover reveal, pin/collapse toggle, and OS-native shortcuts."""

import mimetypes
import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://linzhuo.test"

TEST_HOOK = """
window.enterMockRemote = (opts = {}) => {
  window.sentMessages = [];
  window.fullscreenCalls = [];
  window.lanremoteFullscreen = async (flag) => {
    window.fullscreenCalls.push(flag);
    return true;
  };
  const channel = {
    readyState: "open",
    send(data) { window.sentMessages.push(JSON.parse(data)); },
    close() {},
  };
    const picture = document.createElement("div");
    picture.className = "picture";
    picture.style.width = "960px";
    picture.style.height = "540px";
    const video = document.createElement("video");
    picture.append(video);
    screenStage.replaceChildren(picture);
    const session = {
      key: "mock-win",
      id: "mock-session-1",
      name: "Studio-PC",
      invite: "lanremote://192.168.10.39:48731?t=abc#fp",
      hostOS: opts.hostOS || "windows",
      serviceMode: Boolean(opts.serviceMode),
      inputSupported: opts.inputSupported !== undefined ? opts.inputSupported : true,
      localViewOnly: false,
      filesSupported: opts.filesSupported !== undefined ? opts.filesSupported : true,
      fileStream: true,
      clipboardSupported: true,
      clipboardFilesSupported: true,
      micSupported: true,
      liveQualitySupported: true,
      hasFrame: true,
      preset: "auto",
      statusLabel: "已连接",
      statusLive: true,
      statsText: "1080p · 60fps",
      control: channel,
      pointer: channel,
      sequence: 0,
      lastControlSequence: 0,
      peer: { connectionState: "connected" },
      picture,
      video,
    };
  sessions.clear();
  sessions.set(session.key, session);
  active = null;
  activateSession(session);
  captureInput();
};
"""


def serve_viewer(route, append_app_js=""):
    path = urlsplit(route.request.url).path
    if path == "/api/logs/client":
        route.fulfill(status=204, body="")
        return
    if path.startswith("/api/host/"):
        route.fulfill(json={"available": True, "name": "Local", "state": "waiting", "devices": []})
        return
    asset = WEB / (path.strip("/") or "index.html")
    if asset.parent != WEB or not asset.is_file():
        route.fulfill(status=404, body="")
        return
    if asset.name == "app.js" and append_app_js:
        route.fulfill(content_type="text/javascript", body=asset.read_text("utf-8") + append_app_js)
    else:
        mime = "text/javascript" if asset.suffix == ".js" else mimetypes.guess_type(asset.name)[0]
        route.fulfill(content_type=mime, body=asset.read_bytes())


class HudAndPlatformShortcutsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def open_page(self, platform_name):
        page = self.browser.new_page(locale="zh-CN", viewport={"width": 1100, "height": 720})
        self.addCleanup(page.close)
        page.add_init_script(f"window.__linzhuoPlatform = {platform_name!r};")
        page.route("**/*", lambda route: serve_viewer(route, TEST_HOOK))
        page.goto(ORIGIN + "/#desktop=test-key")
        page.wait_for_function("typeof window.enterMockRemote === 'function'")
        return page

    def test_left_sidebar_autohides_reveals_on_left_hover_and_pins(self):
        page = self.open_page("windows")
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: false })")

        hud = page.locator("#remote-hud")
        hotzone = page.locator("#hud-hotzone")
        pin_btn = page.locator("#hud-pin-btn")

        # 1. On entering remote session, left sidebar briefly peeks in autohide mode.
        expect(hud).to_have_attribute("data-autohide", "true")
        expect(hud).to_have_attribute("data-peek", "true")
        expect(hotzone).to_have_attribute("data-collapsed", "false")
        # Shortcuts cheat sheet is collapsed by default, and Ctrl+Alt+Del is hidden without serviceMode.
        self.assertTrue(page.locator("#hud-shortcuts-panel").is_hidden())
        self.assertTrue(page.locator("#hud-send-sas").is_hidden())
        self.assertEqual(page.locator("#hud-fullscreen-hint").count(), 0)

        screen_box = page.locator("#screen").bounding_box()
        mid_x = screen_box["x"] + screen_box["width"] / 2
        mid_y = screen_box["y"] + screen_box["height"] / 2
        left_x = screen_box["x"] + 2

        # 2. Stays visible briefly on initial connect, then smoothly auto-hides to left edge pill.
        page.mouse.move(mid_x, mid_y)
        page.wait_for_timeout(1000)
        expect(hud).to_have_attribute("data-peek", "true")
        page.wait_for_timeout(2000)
        self.assertIsNone(hud.get_attribute("data-peek"))
        expect(hotzone).to_have_attribute("data-collapsed", "true")

        # 3. Sweeping top-left or bottom-left corners does NOT accidentally open the sidebar.
        page.mouse.move(left_x, screen_box["y"] + 4)
        page.wait_for_timeout(100)
        self.assertIsNone(hud.get_attribute("data-peek"))
        page.mouse.move(left_x, screen_box["y"] + screen_box["height"] - 4)
        page.wait_for_timeout(100)
        self.assertIsNone(hud.get_attribute("data-peek"))

        # 4. Hovering the left-edge middle zone reveals the sidebar smoothly without clicking!
        page.mouse.move(left_x, mid_y)
        expect(hud).to_have_attribute("data-peek", "true")
        expect(hotzone).to_have_attribute("data-collapsed", "false")

        # 5. Moving cursor away from sidebar automatically hides it after the grace delay.
        page.mouse.move(mid_x, mid_y)
        page.wait_for_timeout(600)
        self.assertIsNone(hud.get_attribute("data-peek"))
        expect(hotzone).to_have_attribute("data-collapsed", "true")

        # 6. Reveal via left edge and pin sidebar in windowed mode.
        page.mouse.move(left_x, mid_y)
        expect(hud).to_have_attribute("data-peek", "true")
        pin_btn.click()
        expect(pin_btn).to_have_attribute("aria-pressed", "true")
        self.assertIsNone(hud.get_attribute("data-autohide"))
        self.assertEqual(page.evaluate("localStorage.getItem('linzhuo.hudPinned.v1')"), "1")

        # 7. Unpinning immediately collapses back to auto-hide mode.
        pin_btn.click()
        expect(pin_btn).to_have_attribute("aria-pressed", "false")
        expect(hud).to_have_attribute("data-autohide", "true")
        self.assertIsNone(hud.get_attribute("data-peek"))

    def test_macos_native_shortcuts_display_and_trigger(self):
        page = self.open_page("darwin")
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: true })")

        # macOS windowed mode shows device header & Windows service Ctrl+Alt+Del,
        # without green-button fullscreen coupling hint.
        expect(page.locator("#hud-device-name")).to_have_text("Studio-PC")
        expect(page.locator("#hud-host-os")).to_have_text("Windows")
        self.assertEqual(page.locator("#hud-fullscreen-hint").count(), 0)
        expect(page.locator("#hud-send-sas")).to_be_visible()
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("Ctrl+Cmd+F")
        self.assertIn("Ctrl+Option+Delete", page.locator("#hud-send-sas").get_attribute("title"))

        # Expand collapsible shortcuts cheat sheet to inspect OS-native keys.
        page.locator("#hud-shortcuts-toggle").click()
        expect(page.locator("#hud-shortcuts-panel")).to_be_visible()
        expect(page.locator("#shortcut-release-keys")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-mic-keys")).to_have_text("Ctrl+Option+M")
        expect(page.locator("#shortcut-sas-keys")).to_have_text("Ctrl+Option+Delete")
        page.locator("#hud-shortcuts-toggle").click()
        expect(page.locator("#hud-shortcuts-panel")).to_be_hidden()

        # Ctrl+Cmd+F toggles native fullscreen on macOS:
        # 1) sidebar collapses immediately to avoid obstructing/blurring live video,
        # 2) input capture is active while local cursor remains visible until first live move,
        # 3) native pointer sync forwards current position, and transient blur doesn't drop capture.
        page.evaluate("""() => {
            window.sentMessages = [];
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        self.assertIsNone(page.locator("#remote-hud").get_attribute("data-peek"))
        expect(page.locator("#hud-hotzone")).to_have_attribute("data-collapsed", "true")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "true")
        expect(page.locator("#screen")).to_have_attribute("data-hide-cursor", "false")

        # Transient blur during fullscreen styleMask swap must not drop capture when window stays focused.
        page.evaluate("window.dispatchEvent(new Event('blur'))")
        page.wait_for_timeout(220)
        expect(page.locator("#screen")).to_have_attribute("data-captured", "true")

        # Native pointer sync immediately updates remote cursor position while keeping local cursor visible.
        pic_box = page.locator(".picture").bounding_box()
        cx = pic_box["x"] + pic_box["width"] * 0.5
        cy = pic_box["y"] + pic_box["height"] * 0.5
        page.evaluate(f"window.__linzhuoNativePointerSync({cx}, {cy})")
        self.assertTrue(any(m.get("type") == "move" for m in page.evaluate("window.sentMessages")))
        expect(page.locator("#screen")).to_have_attribute("data-hide-cursor", "false")

        # First real pointermove inside the remote canvas hands off to cursor:none cleanly.
        page.mouse.move(cx + 12, cy + 8)
        expect(page.locator("#screen")).to_have_attribute("data-hide-cursor", "true")

        # Ctrl+Cmd+Esc exits fullscreen / releases input on macOS and restores local cursor.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")
        expect(page.locator("#screen")).to_have_attribute("data-hide-cursor", "false")

        # Re-capture and test Ctrl+Cmd+Esc releases input in windowed mode.
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: true })")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "true")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "false")

        # Ctrl+Option+Backspace sends Ctrl+Alt+Del (SAS) to Windows service host.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Backspace', key: 'Backspace', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        self.assertTrue(any(m.get("type") == "sas" for m in page.evaluate("window.sentMessages")))

        # Clicking "自定义快捷键…" inside sidebar opens Settings directly on「键鼠与快捷」tab.
        page.locator("#hud-shortcuts-toggle").click()
        page.locator("#hud-open-shortcut-settings").click()
        expect(page.locator("#platform-shortcuts-os")).to_have_text("macOS")
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("Ctrl+Cmd+F")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-mic-btn")).to_have_text("Ctrl+Option+M")
        expect(page.locator("#shortcut-sas-btn")).to_have_text("Ctrl+Option+Delete")
        expect(page.locator("#shortcut-prev-btn")).to_have_text("Ctrl+Cmd+←")
        expect(page.locator("#shortcut-next-btn")).to_have_text("Ctrl+Cmd+→")

        # Customizing fullscreen to F12 updates button + sidebar live and triggers fullscreen on F12.
        page.locator("#shortcut-fullscreen-btn").click()
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("请按下快捷键…")
        page.keyboard.press("F12")
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("F12")
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("F12")

        # Duplicate shortcut conflict is rejected with clear action name.
        page.locator("#shortcut-release-btn").click()
        page.keyboard.press("F12")
        expect(page.locator("#shortcut-error")).to_contain_text("全屏 / 退出全屏")

        # Customizing release to Ctrl+Option+Esc works (modified Esc does not cancel recording!).
        page.evaluate("""() => {
            document.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Option+Esc")

        # Close settings and verify custom F12 toggles fullscreen (while old Ctrl+Cmd+F no longer steals it).
        page.locator("#close-settings").click()
        page.evaluate("window.fullscreenCalls = []")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        self.assertEqual(page.evaluate("window.fullscreenCalls"), [])
        page.keyboard.press("F12")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")

        # Reset restores all 6 macOS defaults cleanly.
        page.evaluate("document.querySelector('#open-settings').click()")
        page.locator('.settings-nav-item[data-settings-tab="input"]').click()
        page.locator("#shortcut-reset").click()
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("Ctrl+Cmd+F")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("Ctrl+Cmd+F")

    def test_linux_native_shortcuts_and_os_specific_target_filtering(self):
        page = self.open_page("linux")
        page.evaluate("window.enterMockRemote({ hostOS: 'darwin', serviceMode: false })")

        # Target is macOS -> Ctrl+Alt+Del is hidden, host OS chip shows macOS.
        expect(page.locator("#hud-host-os")).to_have_text("macOS")
        self.assertTrue(page.locator("#hud-send-sas").is_hidden())
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("F11")

        page.locator("#hud-shortcuts-toggle").click()
        expect(page.locator("#shortcut-release-keys")).to_have_text("F8")
        expect(page.locator("#shortcut-mic-keys")).to_have_text("Ctrl+Alt+M")
        self.assertTrue(page.locator("#hud-sc-row-sas").is_hidden())

        # Linux fallback Ctrl+Alt+F enters fullscreen, Ctrl+Alt+G exits/releases.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyG', key: 'g', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")

        # Linux default switch shortcut uses Ctrl+Alt+[/] instead of GNOME's Ctrl+Alt+←/→.
        page.evaluate("document.querySelector('#open-settings').click()")
        page.locator('.settings-nav-item[data-settings-tab="input"]').click()
        expect(page.locator("#platform-shortcuts-os")).to_have_text("Linux")
        expect(page.locator("#shortcut-prev-btn")).to_have_text("Ctrl+Alt+[")
        expect(page.locator("#shortcut-next-btn")).to_have_text("Ctrl+Alt+]")

    def test_macos_native_space_is_independent_from_remote_fullscreen(self):
        page = self.open_page("darwin")

        # macOS green-button native fullscreen is no longer intercepted by JS.
        self.assertEqual(page.evaluate("typeof window.__linzhuoMacWindowFullscreenToggle"), "undefined")
        self.assertEqual(page.evaluate("typeof window.__linzhuoNativeFullscreenChanged"), "undefined")

        # Entering macOS native Fullscreen Space only toggles topbar padding attribute;
        # it does NOT auto-trigger Linzhuo's borderless remote fullscreen.
        page.evaluate("window.__linzhuoMacSpaceChanged(true)")
        expect(page.locator("body")).to_have_attribute("data-macos-space", "true")
        self.assertIsNone(page.locator("body").get_attribute("data-fullscreen"))

        page.evaluate("window.enterMockRemote({ hostOS: 'windows' })")
        self.assertIsNone(page.locator("body").get_attribute("data-fullscreen"))
        expect(page.locator("#shortcut-fullscreen-label")).to_have_text("进入全屏")

        # Software borderless fullscreen remains independently toggleable via Ctrl+Cmd+F.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        expect(page.locator("body")).to_have_attribute("data-fullscreen", "native")
        expect(page.locator("#shortcut-fullscreen-label")).to_have_text("退出全屏")

        # Leaving macOS native Space clears data-macos-space without interfering with software state.
        page.evaluate("window.__linzhuoMacSpaceChanged(false)")
        self.assertIsNone(page.locator("body").get_attribute("data-macos-space"))
        expect(page.locator("body")).to_have_attribute("data-fullscreen", "native")

    def test_local_view_only_lock_blocks_input_and_respects_host_restriction(self):
        page = self.open_page("windows")
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: true })")

        viewonly_btn = page.locator("#hud-viewonly-btn")
        viewonly_state = page.locator("#hud-viewonly-state")
        input_hint = page.locator("#input-hint")

        expect(viewonly_btn).to_be_visible()
        expect(viewonly_btn).to_have_attribute("aria-pressed", "false")
        expect(viewonly_state).to_have_text("已关")
        expect(input_hint).to_be_hidden()

        # Hold a key before enabling local view-only lock; enabling must release it cleanly.
        page.keyboard.down("KeyA")
        page.evaluate("window.sentMessages = []")
        viewonly_btn.click()

        expect(viewonly_btn).to_have_attribute("aria-pressed", "true")
        expect(viewonly_state).to_have_text("已开")
        expect(input_hint).to_be_visible()
        expect(input_hint).to_have_text("仅观看")
        expect(page.locator("#switch-feedback")).to_contain_text("已开启仅观看（防误触）")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "false")
        expect(page.locator("#hud-send-sas")).to_be_hidden()
        self.assertEqual([m["type"] for m in page.evaluate("window.sentMessages")], ["release"])

        # Mouse clicks, moves, wheel, keys, and Ctrl+V must all be blocked while locked.
        page.evaluate("window.sentMessages = []")
        pic_box = page.locator(".picture").bounding_box()
        cx = pic_box["x"] + pic_box["width"] * 0.5
        cy = pic_box["y"] + pic_box["height"] * 0.5
        page.mouse.click(cx, cy)
        page.mouse.move(cx + 20, cy + 15)
        page.mouse.wheel(0, 120)
        page.keyboard.press("KeyB")
        page.keyboard.press("Control+v")
        self.assertEqual(page.evaluate("window.sentMessages"), [])

        # Fullscreen toggle and HUD controls still work while view-only lock is active!
        page.keyboard.press("F11")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        page.keyboard.press("F11")
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")

        # Toggling view-only lock OFF restores keyboard & mouse input.
        viewonly_btn.click()
        expect(viewonly_btn).to_have_attribute("aria-pressed", "false")
        expect(viewonly_state).to_have_text("已关")
        expect(input_hint).to_be_hidden()
        expect(page.locator("#switch-feedback")).to_contain_text("已恢复键鼠控制")
        expect(page.locator("#hud-send-sas")).to_be_visible()
        page.evaluate("window.sentMessages = []")
        page.mouse.click(cx, cy)
        self.assertTrue(any(m.get("type") == "button" for m in page.evaluate("window.sentMessages")))

        # Host-enforced view-only disables the toggle button and shows "远端限制".
        page.evaluate("window.enterMockRemote({ hostOS: 'harmonyos', inputSupported: false })")
        expect(viewonly_btn).to_be_disabled()
        expect(viewonly_btn).to_have_attribute("aria-pressed", "true")
        expect(viewonly_state).to_have_text("远端限制")
        expect(input_hint).to_be_visible()

    def test_drag_drop_overlay_upload_and_gating(self):
        page = self.open_page("windows")
        uploaded = []

        def handle_upload(route):
            headers = route.request.headers
            uploaded.append({
                "filename": headers.get("x-lanremote-filename"),
                "relpath": headers.get("x-lanremote-relpath", ""),
                "body": route.request.post_data or "",
            })
            route.fulfill(status=200, json={"name": "demo.txt", "size": len(route.request.post_data or "")})

        page.route("**/api/files/upload", handle_upload)
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', filesSupported: true })")

        overlay = page.locator("#file-drop-overlay")
        expect(overlay).to_be_hidden()

        # Simulate dragenter (nested x2) -> dragleave (x1 keeps overlay visible) -> dragleave (x1 hides).
        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            const dt = new DataTransfer();
            dt.items.add(new File(["hello"], "demo.txt", { type: "text/plain" }));
            remote.dispatchEvent(new DragEvent("dragenter", { bubbles: true, cancelable: true, dataTransfer: dt }));
            remote.dispatchEvent(new DragEvent("dragenter", { bubbles: true, cancelable: true, dataTransfer: dt }));
        }""")
        expect(overlay).to_be_visible()
        expect(page.locator("#file-drop-title")).to_have_text("松开即可发送文件到 Studio-PC")

        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            remote.dispatchEvent(new DragEvent("dragleave", { bubbles: true, cancelable: true }));
        }""")
        expect(overlay).to_be_visible()

        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            remote.dispatchEvent(new DragEvent("dragleave", { bubbles: true, cancelable: true }));
        }""")
        expect(overlay).to_be_hidden()

        # Dropping a file uploads through /api/files/upload and dismisses the overlay.
        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            const dt = new DataTransfer();
            dt.items.add(new File(["hello world"], "demo.txt", { type: "text/plain" }));
            remote.dispatchEvent(new DragEvent("dragenter", { bubbles: true, cancelable: true, dataTransfer: dt }));
            remote.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
        }""")
        expect(overlay).to_be_hidden()
        expect(page.locator("#file-status")).to_contain_text("已发送 1 个文件")
        self.assertEqual(len(uploaded), 1)
        self.assertEqual(uploaded[0]["filename"], "demo.txt")
        self.assertEqual(uploaded[0]["body"], "hello world")

        # Dropping while local view-only lock is active is blocked with an explanatory toast.
        page.locator("#hud-viewonly-btn").click()
        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            const dt = new DataTransfer();
            dt.items.add(new File(["blocked"], "blocked.txt", { type: "text/plain" }));
            remote.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
        }""")
        expect(page.locator("#switch-feedback")).to_contain_text("当前处于仅观看模式，请先关闭仅观看后再拖放文件")
        self.assertEqual(len(uploaded), 1)

        # Dropping when host disables files shows a clear toast.
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', filesSupported: false })")
        page.evaluate("""() => {
            const remote = document.querySelector("#remote");
            const dt = new DataTransfer();
            dt.items.add(new File(["nope"], "nope.txt", { type: "text/plain" }));
            remote.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
        }""")
        expect(page.locator("#switch-feedback")).to_contain_text("被控端已关闭文件传输")
        self.assertEqual(len(uploaded), 1)
