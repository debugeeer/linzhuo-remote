"""Run from the repository root on an isolated release runner."""
import base64
import html
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.request import Request, urlopen

from common import (CHANNELS, INDEX, ROOT, SITE, address, checksums, names, require,
                    sha, validate, version)

out = Path("dist/media")


def gh(*args):
    return subprocess.check_output(["gh", *args], text=True).strip()


def preflight(v):
    version(v)
    latest = gh("api", "repos/{owner}/{repo}/releases/latest", "--jq", ".tag_name")
    require(version(v) > version(latest.removeprefix("v")), "Version must increase")
    require(not gh("api", "repos/{owner}/{repo}/git/matching-refs/tags/v"+v,
                   "--jq", '.[]|select(.ref=="refs/tags/v'+v+'")|.ref'), "Tag exists")
    require(gh("api", "repos/{owner}/{repo}/commits/main", "--jq", ".sha") == os.environ["GITHUB_SHA"],
            "main moved, please restart on current main")
    # lz.zj-ai.cn loads its pictures and video from the mirror, outside the signed catalog.
    page = Path("website/zh/index.html").read_text(encoding="utf8")
    mirror_assets = set(re.findall(r'"\.\./(?:assets|media)/((?:screens/|promo-|linzhuo-promo-)[^"]+)"', page))
    mirror_assets.update(re.findall(r'"https://manibookmark\.github\.io/linzhuo-remote/assets/([^"]+)"', page))
    for name in sorted(mirror_assets):
        with urlopen(Request(ROOT+"site/"+name, method="HEAD"), timeout=30) as f:
            require(f.status == 200, "Upload to the mirror first: site/"+name)


def render(v):
    version(v)
    # A Windows-only release can leave other desktop downloads one version behind.
    platforms = Path("website/platforms.js").read_text(encoding="utf8")
    old = dict(re.findall(r'^const (DESKTOP|WINDOWS|MACOS)_VERSION = "([^"]+)";', platforms, re.M))
    require(set(old) == {"DESKTOP", "WINDOWS", "MACOS"}, "Missing desktop version")
    latest = max(old.values(), key=version)
    previous = re.compile(r"(?<![0-9.])(?:" + "|".join(map(re.escape, old.values())) + r")(?![0-9]|\.[0-9])")
    for name in ("website/index.html", "website/zh/index.html", "website/mirror/index.html",
                 "website/platforms.js", "scripts/build-macos.sh", "README.md", "README_ZH.md"):
        path = Path(name)
        data = path.read_text(encoding="utf8")
        require(previous.search(data), name)
        history = ('class="release-tag"', '<li><strong>v', '- **`v')
        data = "".join(line if any(mark in line for mark in history) else previous.sub(v, line)
                       for line in data.splitlines(keepends=True))
        notes = html.escape(os.environ.get("NOTES", "").strip() or "桌面版更新，详情见 GitHub 发布说明。")
        if name == "website/index.html":
            marker = '<li class="release-item">'
            require(marker in data, "Missing English website history")
            en_notes = html.escape(os.environ.get("EN_NOTES", "").strip()
                                   or os.environ.get("NOTES", "").strip()
                                   or "Desktop update. See GitHub Release for details.")
            entry = (marker + '<div class="release-head"><span class="release-tag">v'+v+
                     '</span><strong>Linzhuo Desktop</strong></div><p>'+en_notes+'</p></li>\n              ')
            data = data.replace(marker, entry+marker, 1)
        if name == "website/zh/index.html":
            marker = '<li class="release-item">'
            require(marker in data, "Missing Chinese website history")
            entry = (marker + '<div class="release-head"><span class="release-tag">v'+v+
                     '</span><strong>邻桌桌面版</strong></div><p>'+notes+'</p></li>\n              ')
            data = data.replace(marker, entry+marker, 1)
        if name == "website/mirror/index.html":
            marker = "<li><strong>v"+latest+"</strong>"
            require(marker in data, "Missing mirror history")
            data = data.replace(marker, f"<li><strong>v{v}</strong> · {notes}</li>\n            "+marker, 1)
        path.write_text(data, encoding="utf8")


def channel_notes(channel, default_notes):
    if channel.startswith("windows-"):
        specific = os.environ.get("WINDOWS_NOTES", "").strip()
    elif channel.startswith("darwin-"):
        specific = os.environ.get("MACOS_NOTES", "").strip()
    else:
        specific = ""
    text = specific or default_notes
    require(len(text.encode()) <= 4096, f"Notes too long for {channel}")
    return text


def sign(v):
    from cryptography.hazmat.primitives.serialization import load_pem_private_key
    require(sorted(p.name for p in out.iterdir()) == names(v), "Unexpected artifact set")
    files = {n: sha(out/n) for n in names(v)}
    (out/"SHA256SUMS.txt").write_bytes(checksums(files))
    site = {}
    for n in SITE:
        data = (Path("dist/site")/n).read_bytes()
        if n in ("index.html", "mirror/index.html", "platforms.js"):
            require(v.encode() in data, n)
        site[n] = base64.b64encode(data).decode()
    updates = {}
    pem = os.environ.pop("DESKTOP_UPDATE_KEY").encode()
    key = load_pem_private_key(pem, password=None)
    notes = os.environ.get("NOTES", "").strip() or f"邻桌 v{v} 桌面版"
    require(len(notes.encode()) <= 4096, "Notes too long")
    with tempfile.TemporaryDirectory() as tmp:
        private = Path(tmp)/"key.pem"
        private.write_bytes(pem)
        for c, s in CHANNELS.items():
            target = Path(tmp)/(c+".json")
            c_notes = channel_notes(c, notes)
            subprocess.run(["dist/sign", "sign", "-key", private, "-version", v,
                            "-artifact", out/f"Linzhuo-{v}-{s}", "-url", address(v, s),
                            "-notes", c_notes, "-out", target], check=True)
            updates[c] = target.read_text(encoding="utf8")
    data = json.dumps(dict(version=v, files=files, site=site, updates=updates), sort_keys=True).encode()
    catalog = json.dumps(dict(catalog=base64.b64encode(data).decode(), signature=base64.b64encode(
        key.sign(b"linzhuo-desktop-v1\n"+data)).decode())).encode()
    require(len(catalog) < 4000000, "Site too large")
    validate(catalog, v)
    (out/INDEX).write_bytes(catalog)
    Path("dist/notes.txt").write_text(notes, encoding="utf8")
    print("Verified all 22 packages, 5 signed updates and signed deployment catalog")


def publish(v):
    preflight(v)
    validate((out/INDEX).read_bytes(), v)
    tag = "v"+v
    gh("release", "create", tag, "--draft", "--target", os.environ["GITHUB_SHA"],
       "--title", "邻桌 "+tag, "--notes-file", "dist/notes.txt")
    # Upload in small batches. A failed draft is never promoted automatically.
    paths = sorted(out.iterdir())
    for i in range(0, len(paths), 3):
        gh("release", "upload", tag, *paths[i:i+3])
    assets = json.loads(gh("release", "view", tag, "--json", "assets"))["assets"]
    require({a["name"]: a["digest"] for a in assets} ==
            {p.name: "sha256:"+sha(p) for p in paths}, "Draft digest mismatch")
    preflight(v)
    gh("release", "edit", tag, "--draft=false", "--latest", "--target", os.environ["GITHUB_SHA"])


def live(v):
    item = validate((out/INDEX).read_bytes(), v)
    for attempt in range(45):
        try:
            def get(url):
                with urlopen(url, timeout=15) as f:
                    return f.read(4000000)
            for c, text in item["updates"].items():
                require(get(ROOT+"updates/"+c+".json") == text.encode(), c)
            require(get(ROOT+"downloads/SHA256SUMS.txt") == checksums(item["files"]), "checksums")
            for url in (ROOT, "https://lz.zj-ai.cn/"):
                require(f"Linzhuo-{v}-windows-online-setup.exe".encode() in get(url), url)
            import gzip
            for suite in ("noble", "resolute", "trixie"):
                for arch in ("amd64", "arm64"):
                    data = gzip.decompress(get(ROOT+f"apt/dists/{suite}/main/binary-{arch}/Packages.gz"))
                    require(f"Version: {v}\n".encode() in data, "APT")
            print("Public site, mirror, updates and APT verified")
            return
        except (ValueError, OSError) as err:
            print("Waiting for mirror:", err, flush=True)
            time.sleep(40)
    raise RuntimeError("Release published, mirror not confirmed. Inspect linzhuo-desktop-sync.")


if __name__ == "__main__":
    {"preflight": preflight, "render": render, "sign": sign, "publish": publish,
     "live": live}[sys.argv[1]](os.environ["VERSION"])
