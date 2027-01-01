"""Render website screenshots from the shipped viewer UI with fictional demo devices.

The HTML, CSS and JS are the real files in internal/viewer/web. Only the local
API answers and the remote desktop pictures are made up, so no real device name,
address or screen content can leak into the repository.

    python scripts/website-screenshots.py            # both languages
    python scripts/website-screenshots.py zh wall    # one language, one shot
"""

import io
import sys
from pathlib import Path
from urllib.parse import urlsplit

from PIL import Image
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[1]
WEB = ROOT / "internal/viewer/web"
OUT = ROOT / "website/assets/screens"
VIEWPORTS = {
    "wall": {"width": 1320, "height": 990},
    "remote": {"width": 1200, "height": 900},
    "kvm": {"width": 1200, "height": 695},
    "ai-hub": {"width": 1200, "height": 775},
    "files": {"width": 1200, "height": 640},
}
LANG_VIEWPORTS = {
    ("zh", "ai-hub"): {"width": 1200, "height": 715},
}
ORIGIN = "http://127.0.0.1:48733"
MIME = {".js": "text/javascript", ".css": "text/css", ".html": "text/html"}

NAMES = {
    "zh": {"local": "书房台式机", "mac": "客厅 MacBook", "work": "工作站", "linux": "Ubuntu 开发机", "mini": "机房小主机"},
    "en": {"local": "Study PC", "mac": "Living Room MacBook", "work": "Workstation", "linux": "Ubuntu Dev Box", "mini": "Closet Mini PC"},
}
IDS = {key: (char * 64) for key, char in zip(("mac", "work", "linux", "mini"), "abcd")}
OS = {"mac": "darwin", "work": "windows", "linux": "linux", "mini": "windows"}


def file(name, size, when, folder=False, base="/"):
    return {"name": name, "path": base + name, "isDir": folder, "size": size, "modTime": when}


def api(path, lang):
    names = NAMES[lang]
    day = 1_798_600_000_000
    if path.startswith("/api/host/"):
        return {
            "available": True, "name": names["local"], "defaultName": names["local"], "state": "waiting",
            "platform": "windows", "screenPermission": True, "accessibilityPermission": True,
            "invite": "lanremote://192.168.1.20:48731?t=demo#demo",
            "pairingAddresses": ["192.168.1.20:48731"], "network": {"scope": "private"},
            "devices": [
                {"id": IDS[key], "name": names[key], "address": f"192.168.1.{30 + i}:48731", "os": OS[key], "link": "wired"}
                for i, key in enumerate(IDS)
            ],
        }
    if path.startswith("/api/web-share/"):
        url = "http://192.168.1.20:48736/"
        return {"enabled": True, "mode": "extend", "allowInput": True, "vddReady": True, "platform": "windows",
                "activeCount": 1, "activeClient": "iPad · Safari", "pin": "402816", "pinUrl": url,
                "endpoints": [{"url": url + "?k=demo", "pinUrl": url, "ip": "192.168.1.20"}]}
    if path.startswith("/api/kvm/"):
        return {"supported": True, "enabled": True, "paused": False, "mode": "local", "localName": names["local"],
                "edges": {"right": IDS["mac"], "left": IDS["work"]}, "edgeDelayMs": 120, "requireModifier": "none",
                "cornerDeadZone": True, "blockWhileDragging": True, "syncClipboard": True,
                "peers": [{"id": IDS[k], "name": names[k], "online": True, "paired": True, "linkState": "ready"}
                          for k in ("mac", "work")]}
    if path.startswith("/api/hub/"):
        clients = [{"id": i, "name": n, "detected": True, "configured": True, "upToDate": True,
                    "transport": "http", "configPath": p}
                   for i, n, p in (("codex", "Codex CLI", "config.toml"), ("claude", "Claude Code", ".claude.json"))]
        peers = [{"id": IDS[k], "name": names[k], "os": OS[k], "address": f"192.168.1.{30 + i}", "online": True,
                  "authorized": True, "connected": False, "hasOwnerInvite": True, "canSync": True}
                 for i, k in enumerate(("mac",))]
        local = {"ready": True, "url": "http://127.0.0.1:48738/mcp", "hubName": names["local"], "clients": clients}
        return {"enabled": True, "running": True, "readOnly": False, "autoPause": True, "sensitiveGuard": True,
                "port": 48737, "localSaved": True, "platform": "windows", "syncablePeers": peers, "peers": peers, "localMcp": local,
                "activeDelegations": [], "delegations": [], "entries": [], **local}
    if path == "/api/fs/local/roots":
        return {"roots": [{"label": "Projects", "path": "D:/Projects"}, {"label": "Downloads", "path": "D:/Downloads"}]}
    if path == "/api/fs/remote/roots":
        return {"roots": [{"label": "Home", "path": "/Users/demo"}, {"label": "Movies", "path": "/Users/demo/Movies"}]}
    if path == "/api/fs/local/list":
        base = "D:/Projects/"
        return {"path": "D:/Projects", "parent": "D:/", "entries": [
            file("website", 0, day, True, base), file("travel-video", 0, day - 9e7, True, base),
            file("cover-final.png", 2_841_220, day - 1e7, base=base), file("meeting-notes.md", 8_412, day - 3e7, base=base),
            file("render-queue.json", 21_904, day - 5e7, base=base), file("soundtrack.wav", 48_231_004, day - 8e7, base=base)]}
    if path == "/api/fs/remote/list":
        base = "/Users/demo/Movies/"
        return {"path": "/Users/demo/Movies", "parent": "/Users/demo", "entries": [
            file("exports", 0, day, True, base), file("raw-footage", 0, day - 7e7, True, base),
            file("trip-4k.mp4", 3_412_880_112, day - 2e7, base=base), file("trip-subtitles.srt", 31_220, day - 2e7, base=base),
            file("poster.psd", 184_223_010, day - 6e7, base=base), file("credits.txt", 2_204, day - 9e7, base=base)]}
    if path == "/api/fs/transfers":
        return {"transfers": []}
    return None


# Fictional desktops, drawn on a canvas and fed to the real <video> elements.
DEMO = r"""
const rr = (c, x, y, w, h, r, fill) => { c.fillStyle = fill; c.beginPath(); c.roundRect(x, y, w, h, r); c.fill(); };
const bars = (c, x, y, widths, colors, step) => widths.forEach((w, i) => w && rr(c, x + (i % 4 === 1 || i % 4 === 2 ? 26 : 0), y + i * step, w, step * .36, 4, colors[i % colors.length]));
const scenes = {
  editor(c) {
    const W = c.canvas.width, H = c.canvas.height;
    const g = c.createLinearGradient(0, 0, W, H); g.addColorStop(0, "#28407a"); g.addColorStop(1, "#6a4f93");
    c.fillStyle = g; c.fillRect(0, 0, W, H);
    const padX = 90, padY = 56, boxW = W - padX * 2, boxH = H - padY - 74;
    rr(c, padX, padY, boxW, boxH, 14, "#171c28");
    rr(c, padX, padY, boxW, 40, [14, 14, 0, 0], "#222938");
    rr(c, padX, padY + 40, 210, boxH - 40, [0, 0, 0, 14], "#1c2230");
    bars(c, padX + 26, padY + 68, [120, 96, 110, 84, 128, 90, 104, 112, 88], ["#56627c"], 34);
    bars(c, padX + 246, padY + 70, [320, 420, 260, 380, 180, 460, 340, 290, 410, 220, 370, 300, 150, 360, 280], ["#7aa2f7", "#9ece6a", "#bb9af7", "#e0af68", "#7dcfff"], 38);
    rr(c, W - 460, H - 300, 340, 210, 10, "#0e121b"); bars(c, W - 438, H - 276, [200, 260, 150, 230, 180], ["#9ece6a", "#8592ad"], 36);
  },
  mac(c) {
    const g = c.createLinearGradient(0, 0, 900, 720); g.addColorStop(0, "#f3b47c"); g.addColorStop(.5, "#d8748c"); g.addColorStop(1, "#56488f");
    c.fillStyle = g; c.fillRect(0, 0, 1280, 720); c.fillStyle = "#ffffff38"; c.fillRect(0, 0, 1280, 28);
    rr(c, 170, 84, 940, 510, 14, "#fbfbfd"); rr(c, 170, 84, 210, 510, [14, 0, 0, 14], "#eceef3");
    ["#ff5f57", "#febc2e", "#28c840"].forEach((f, i) => { c.fillStyle = f; c.beginPath(); c.arc(196 + i * 22, 108, 7, 0, 7); c.fill(); });
    bars(c, 196, 150, [120, 90, 130, 100, 110], ["#b9c0cf"], 36);
    ["#86a8e7", "#91c7a9", "#f0b986", "#d490a8", "#a395d8", "#7fc0cf"].forEach((f, i) => rr(c, 412 + (i % 3) * 226, 130 + Math.floor(i / 3) * 218, 200, 150, 10, f));
    rr(c, 400, 640, 480, 60, 18, "#ffffff66"); for (let i = 0; i < 8; i++) rr(c, 416 + i * 57, 650, 40, 40, 10, ["#4c8bf5", "#34b27b", "#f2994a", "#eb5757"][i % 4]);
  },
  terminal(c) {
    c.fillStyle = "#3b1f3d"; c.fillRect(0, 0, 1280, 720); c.fillStyle = "#1a1019"; c.fillRect(0, 0, 1280, 30); c.fillStyle = "#241527"; c.fillRect(0, 30, 70, 690);
    for (let i = 0; i < 6; i++) rr(c, 14, 50 + i * 62, 42, 42, 10, ["#e9653b", "#4aa3df", "#62b36f", "#d9a441"][i % 4]);
    rr(c, 120, 74, 1090, 580, 12, "#17101a"); c.font = "21px Consolas, monospace";
    ["demo@ubuntu:~/app$ go test ./...", "ok   app/server     0.412s", "ok   app/storage    0.238s", "ok   app/worker     0.671s", "", "demo@ubuntu:~/app$ git status", "On branch main", "nothing to commit, working tree clean", "", "demo@ubuntu:~/app$ _"]
      .forEach((t, i) => { c.fillStyle = t.startsWith("demo") ? "#8fd694" : "#d9cfdd"; c.fillText(t, 152, 124 + i * 46); });
  },
  charts(c) {
    const g = c.createLinearGradient(0, 0, 1280, 720); g.addColorStop(0, "#0f6fb8"); g.addColorStop(1, "#63b7e6");
    c.fillStyle = g; c.fillRect(0, 0, 1280, 720); rr(c, 110, 50, 1060, 590, 10, "#ffffff"); rr(c, 110, 50, 1060, 44, [10, 10, 0, 0], "#eef2f8");
    [0, 1, 2].forEach(i => { rr(c, 144 + i * 338, 118, 314, 92, 8, "#f3f6fb"); rr(c, 164 + i * 338, 138, 110, 12, 5, "#aeb9ca"); rr(c, 164 + i * 338, 164, 170, 24, 6, ["#2563eb", "#16a34a", "#d97706"][i]); });
    [150, 210, 180, 260, 230, 300, 280, 330].forEach((h, i) => rr(c, 168 + i * 76, 600 - h, 46, h, 6, i % 2 ? "#93b7f5" : "#2563eb"));
    bars(c, 820, 250, [280, 220, 300, 250, 190, 290, 230, 260], ["#dbe3ef"], 42);
    c.fillStyle = "#e9eff7"; c.fillRect(0, 676, 1280, 44); for (let i = 0; i < 7; i++) rr(c, 500 + i * 42, 684, 28, 28, 7, ["#2563eb", "#f59e0b", "#10b981"][i % 3]);
  },
};
window.demoSessions = (rows) => {
  sessions.clear();
  for (const row of rows) {
    const canvas = Object.assign(document.createElement("canvas"), { width: row.w || 1280, height: row.h || 720 });
    const c = canvas.getContext("2d"); scenes[row.scene](c);
    const stream = canvas.captureStream(5); setInterval(() => { c.fillStyle = "#00000001"; c.fillRect(0, 0, 1, 1); }, 120);
    const channel = { readyState: "open", send() {}, close() {} };
    const picture = document.createElement("div"); picture.className = "picture";
    const video = Object.assign(document.createElement("video"), { muted: true, autoplay: true, playsInline: true, srcObject: stream });
    picture.append(video);
    sessions.set(row.id, { key: row.id, id: row.id, deviceId: row.id, name: row.name, hostOS: row.os, invite: "lanremote://demo",
      inputSupported: true, filesSupported: true, fileStream: true, clipboardSupported: true, clipboardFilesSupported: true,
      wallModeSupported: true, capabilitiesReceived: true, liveQualitySupported: true, hasFrame: true,
      preset: "auto", statusLabel: "已连接", statusLive: true, statsText: "60 FPS · 3 ms", lastFps: 60, lastRttMs: 3,
      control: channel, pointer: channel, sequence: 0, lastControlSequence: 0, peer: { connectionState: "connected" }, picture, video, stream });
  }
};
window.demoActivate = (id) => { const s = sessions.get(id); screenStage.replaceChildren(s.picture); active = null; activateSession(s); setTimeout(sizePicture, 600); };
window.demoWall = () => deskWall.open();
window.demoFiles = (device) => fileManager.open(device);
"""


def shoot(page, lang, name):
    names = NAMES[lang]
    rows = [{"id": IDS[k], "name": names[k], "os": OS[k], "scene": s}
            for k, s in (("work", "editor"), ("mac", "mac"), ("linux", "terminal"), ("mini", "charts"))]
    clip = None
    if name == "wall":
        page.evaluate("rows => { demoSessions(rows); demoWall(); }", rows)
    elif name == "remote":
        rows[0]["w"], rows[0]["h"] = 1280, 916
        page.evaluate("rows => { demoSessions(rows); demoActivate(rows[0].id); }", rows)
        page.evaluate("() => { const h = document.querySelector('#remote-hud'); h.dataset.peek = 'true'; }")
    elif name == "files":
        page.evaluate("d => demoFiles(d)", {"id": IDS["mac"], "name": names["mac"], "os": "darwin"})
        clip = "#file-manager-modal"
    elif name == "display":
        page.evaluate("document.querySelector('#open-browser-share').click()")
        clip = "#browser-share-modal"
    else:
        page.evaluate("a => document.querySelector(`[data-tool-action='${a}']`).click()", name)
        clip = "#tool-modal"
    page.wait_for_timeout(1400)
    page.evaluate("document.activeElement?.blur()")
    target = page.locator(clip) if clip else page
    image = Image.open(io.BytesIO(target.screenshot())).convert("RGB")
    OUT.mkdir(parents=True, exist_ok=True)
    path = OUT / f"{name}-{lang}.webp"
    image.save(path, "WEBP", quality=86, method=6)
    print(path.relative_to(ROOT), image.size, path.stat().st_size // 1024, "KB")


# The GitHub social preview and og:image, drawn around the desk wall screenshot.
SOCIAL = """<body style="margin:0;width:1280px;height:640px;overflow:hidden;background:#edf3fe;font-family:'Segoe UI','Microsoft YaHei UI',sans-serif;color:#0f1b2d">
<div style="position:absolute;left:72px;top:150px;width:440px">
<img src="/brand/icon.png" width="88" style="border-radius:20px">
<h1 style="font-size:60px;line-height:1.1;margin:28px 0 16px">{title}</h1>
<p style="font-size:29px;line-height:1.45;margin:0;color:#3d4f68">{text}</p></div>
<img src="/wall" width="800" style="position:absolute;left:566px;top:86px;border-radius:16px;box-shadow:0 24px 60px #0f1b2d40"></body>"""
SOCIAL_TEXT = {
    "zh": ("邻桌 Linzhuo", "开源的局域网远程桌面<br>免账号，不经云端中转"),
    "en": ("Linzhuo", "Open-source remote desktop for your own network.<br>No account. No cloud relay."),
}


def social(page, lang):
    title, text = SOCIAL_TEXT[lang]
    page.route("**/social", lambda route: route.fulfill(
        content_type="text/html; charset=utf-8", body=SOCIAL.format(title=title, text=text)))
    page.route("**/wall", lambda route: route.fulfill(path=OUT / f"wall-{lang}.webp", content_type="image/webp"))
    page.set_viewport_size({"width": 1280, "height": 640})
    page.goto(ORIGIN + "/social", wait_until="networkidle")
    path = OUT.parent / f"social-{lang}.png"
    page.screenshot(path=path, scale="css")
    print(path.relative_to(ROOT), path.stat().st_size // 1024, "KB")


def main(langs, names):
    def respond(route, lang):
        path = urlsplit(route.request.url).path
        if path == "/api/hub/events":
            return route.abort()
        if path.startswith("/api/"):
            data = api(path, lang)
            return route.fulfill(json=data) if data is not None else route.fulfill(status=204)
        if path.startswith("/brand/"):
            return route.fulfill(path=ROOT / "assets/brand/linzhuo-app-icon.png")
        asset = WEB / (path.lstrip("/") or "index.html")
        if asset.parent != WEB or not asset.is_file():
            return route.fulfill(status=404)
        if asset.name == "app.js":
            return route.fulfill(content_type=MIME[".js"], body=asset.read_text("utf-8") + DEMO)
        return route.fulfill(path=asset, content_type=MIME.get(asset.suffix))

    with sync_playwright() as driver:
        browser = driver.chromium.launch()
        for lang in langs:
            for name in names:
                vp = LANG_VIEWPORTS.get((lang, name)) or VIEWPORTS.get(name, {"width": 1200, "height": 750})
                page = browser.new_page(locale="zh-CN" if lang == "zh" else "en-US",
                                        viewport=vp, device_scale_factor=1.5)
                page.add_init_script(
                    f"localStorage.setItem('linzhuo.lang.v1', '{'zh-CN' if lang == 'zh' else 'en'}');"
                    "localStorage.setItem('linzhuo.theme.v1', 'light'); window.__linzhuoPlatform = 'windows';")
                page.on("pageerror", lambda err: print("page error:", err))
                page.route("**/*", lambda route, *, lang=lang: respond(route, lang))
                if name == "social":
                    social(page, lang)
                    page.close()
                    continue
                page.goto(ORIGIN + "/#desktop=demo")
                page.wait_for_function("typeof window.demoSessions === 'function'")
                page.wait_for_timeout(500)
                shoot(page, lang, name)
                page.close()
        browser.close()


if __name__ == "__main__":
    args = sys.argv[1:]
    main([a for a in args if a in NAMES] or list(NAMES),
         [a for a in args if a not in NAMES] or ["wall", "remote", "kvm", "display", "files", "ai-hub", "social"])
