"""Shared, strictly bounded desktop release format."""
import base64
import hashlib
import json
import re
from pathlib import Path

PUBLIC = "7HzmhT46zRLVvVaLSyDqEh26YB3S+4AxDzEuhc/THR4="
ROOT = "https://yl.zj-ai.cn/linzhuo/"
API = "https://api.github.com/repos/manibookmark/linzhuo-remote"
CHANNELS = {
    "windows-amd64": "windows-x64-setup.exe",
    "windows-amd64-service": "windows-x64.exe",
    "windows-386": "windows-x86-setup.exe",
    "windows-386-service": "windows-x86.exe",
    "darwin-universal": "macos-universal.zip",
}
SITE = ("index.html", "en/index.html", "platforms.js", "styles.css", "assets/OFL-Yongle.txt",
        "assets/linzhuo-app-icon.png", "offline/index.html", "offline/offline.css",
        "offline/sources.html", "mirror/index.html")
INDEX = "desktop-release.json"


def require(condition, what):
    if not condition:
        raise ValueError(what)


def version(v):
    require(re.fullmatch(r"(?:0|[1-9]\d{0,4})(?:\.(?:0|[1-9]\d{0,4})){2}", v, re.ASCII), "Expected X.Y.Z")
    parts = tuple(map(int, v.split(".")))
    require(max(parts) <= 65535, "Windows version overflow")
    return parts


def names(v):
    version(v)
    suffixes = [f"linux-{a}.{fmt}" for a in ("amd64", "arm64", "loong64", "mips64le", "riscv64")
                for fmt in ("deb", "rpm", "tar.gz")]
    suffixes.extend([*CHANNELS.values(), "windows-online-setup.exe", "macos-universal.dmg"])
    return sorted(f"Linzhuo-{v}-{s}" for s in suffixes)


def sha(path):
    with Path(path).open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def checksums(files):
    return "".join(f"{files[n]}  {n}\n" for n in sorted(files)).encode()


def address(v, suffix):
    prefix = f"v{v}/" if suffix.endswith(".zip") else ""
    return ROOT + f"downloads/{prefix}Linzhuo-{v}-{suffix}"


def verify(data, signature):
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
    Ed25519PublicKey.from_public_bytes(base64.b64decode(PUBLIC)).verify(
        base64.b64decode(signature, validate=True), data)


def validate(raw, v):
    obj = json.loads(raw)
    data = base64.b64decode(obj["catalog"], validate=True)
    verify(b"linzhuo-desktop-v1\n" + data, obj["signature"])
    item = json.loads(data)
    require(item["version"] == v and sorted(item["files"]) == names(v), "Unexpected packages")
    require(set(item["site"]) == set(SITE) and set(item["updates"]) == set(CHANNELS), "Incomplete site or channels")
    for channel, suffix in CHANNELS.items():
        text = item["updates"][channel]
        env = json.loads(text)
        start = text.index('{"version":')
        m, end = json.JSONDecoder().raw_decode(text, start)
        verify(text[start:end].encode(), env["signature"])
        require(m == env["manifest"] and m["version"] == v and m["url"] == address(v, suffix)
                and m["sha256"] == item["files"][f"Linzhuo-{v}-{suffix}"], channel)
    return item
