"""Origin-only pull. Never execute release content or accept release-supplied paths."""
import base64
import concurrent.futures
import errno
import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from urllib.request import Request, urlopen

from common import (API, CHANNELS, INDEX, SITE, checksums, names, require, sha,
                    validate, version)

MIRROR = Path("/srv/linzhuo")
WEB = Path("/var/www/linzhuo-website")
STATE = Path("/srv/linzhuo-publish")
MEDIA = MIRROR/"downloads"
CURRENT = WEB/"current"
PRIMARY = "updates/windows-amd64.json"
METADATA = ["downloads/SHA256SUMS.txt", "index.html"] + [
    "updates/"+c+".json" for c in CHANNELS if c != "windows-amd64"] + [PRIMARY]


def current():
    return json.loads((MIRROR/PRIMARY).read_bytes())["manifest"]["version"]


def fetch(asset, dest, limit):
    require(0 < asset["size"] <= limit, "Invalid asset size")
    if dest.exists() and "sha256:"+sha(dest) == asset["digest"]:
        return
    tmp = dest.with_suffix(dest.suffix+".part")
    subprocess.run(["curl", "-fsSL", "--proto", "=https", "--max-time", "300",
                    "--retry", "3", "--connect-timeout", "15", "--max-filesize", str(limit),
                    "-H", "Accept: application/octet-stream", "-o", tmp,
                    API+"/releases/assets/"+str(int(asset["id"]))], check=True)
    require(tmp.stat().st_size == asset["size"] and "sha256:"+sha(tmp) == asset["digest"],
            "Corrupt GitHub asset "+dest.name)
    tmp.replace(dest)


def prepare(v, assets, stage):
    require(set(assets) == set(names(v)) | {INDEX, "SHA256SUMS.txt"}, "Unexpected assets")
    stage.mkdir(mode=0o700, exist_ok=True)
    fetch(assets[INDEX], stage/INDEX, 4000000)
    item = validate((stage/INDEX).read_bytes(), v)
    for folder in ("downloads", "updates", "website"):
        (stage/folder).mkdir(exist_ok=True)
    sums = stage/"downloads/SHA256SUMS.txt"
    fetch(assets[sums.name], sums, 10000)
    require(sums.read_bytes() == checksums(item["files"]), "Invalid SHA256SUMS")
    for n in SITE:
        dest = stage/("index.html" if n == "mirror/index.html" else "website/"+n)
        dest.parent.mkdir(exist_ok=True)
        dest.write_bytes(base64.b64decode(item["site"][n], validate=True))
    for channel, text in item["updates"].items():
        (stage/"updates"/(channel+".json")).write_text(text)
        m = json.loads(text)["manifest"]
        require(m["size"] == assets[m["url"].split("/")[-1]]["size"], "Manifest size")
    def download(n):
        require(assets[n]["digest"] == "sha256:"+item["files"][n], n)
        fetch(assets[n], stage/"downloads"/n, 128*1024*1024)
    with concurrent.futures.ThreadPoolExecutor(3) as workers:
        list(workers.map(download, names(v)))


def switch(src, dest):
    with tempfile.NamedTemporaryFile(dir=dest.parent, delete=False) as f:
        f.write(src.read_bytes())
        os.fchmod(f.fileno(), 0o644)
    os.replace(f.name, dest)


def link(target):
    with tempfile.TemporaryDirectory(dir=WEB) as d:
        p = Path(d)/"next"
        p.symlink_to(target)
        p.replace(CURRENT)


def restore(backup):
    for n in METADATA:
        switch(backup/n, MIRROR/n)
    link((backup/"previous-site").read_text())


def activate(v, stage):
    item = validate((stage/INDEX).read_bytes(), v)
    require(version(v) > version(current()), "Refusing downgrade")
    for n in names(v):
        src = stage/"downloads"/n
        require(sha(src) == item["files"][n], n)
        src.chmod(0o644)
        targets = [MEDIA/n]
        if n.endswith(".zip"):
            targets.append(MEDIA/("v"+v)/n)
        for target in targets:
            target.parent.mkdir(exist_ok=True, mode=0o755)
            if not target.exists():
                try:
                    os.link(src, target)
                except OSError as err:
                    if err.errno != errno.EXDEV:
                        raise
                    with tempfile.TemporaryDirectory(dir=MEDIA) as d:
                        temp = Path(d)/n
                        shutil.copy(src, temp)
                        require(sha(temp) == item["files"][n], n)
                        os.link(temp, target)
            require(not target.is_symlink() and sha(target) == item["files"][n], str(target))
    release = WEB/"releases"/("desktop-v"+v)
    if not release.exists():
        with tempfile.TemporaryDirectory(dir=WEB/"releases") as d:
            tmp = Path(d)/"site"
            shutil.copytree(stage/"website", tmp)
            tmp.chmod(0o755)
            for p in tmp.rglob("*"):
                p.chmod(0o755 if p.is_dir() else 0o644)
            tmp.rename(release)
    for n in SITE:
        dest = stage/"index.html" if n == "mirror/index.html" else release/n
        require(dest.read_bytes() == base64.b64decode(item["site"][n]), n)
    backup = stage/"before"
    require(not backup.exists(), "Interrupted activation, inspect backup")
    backup.mkdir(mode=0o700)
    for n in METADATA:
        (backup/n).parent.mkdir(exist_ok=True)
        shutil.copyfile(MIRROR/n, backup/n)
    (backup/"previous-site").write_text(os.readlink(CURRENT))
    try:
        for n in METADATA[:-1]:
            switch(stage/n, MIRROR/n)
        link(release.relative_to(WEB))
        switch(stage/PRIMARY, MIRROR/PRIMARY)
        require(current() == v and CURRENT.resolve() == release.resolve(), "Switch failed")
    except BaseException:
        restore(backup)
        raise
    print("Published desktop", v)
    for n in names(v):
        (stage/"downloads"/n).unlink()


def sync(check=False):
    with urlopen(Request(API+"/releases/latest", headers={"User-Agent":"Linzhuo-origin"}), timeout=30) as r:
        info = json.load(r)
    v = info["tag_name"].removeprefix("v")
    if version(v) <= version(current()):
        print("Current desktop", current())
        return
    require(info["tag_name"] == "v"+v and not info["draft"] and not info["prerelease"], "Stable only")
    require(shutil.disk_usage(STATE).free > 1750*1024**2, "Low disk space")
    stage = STATE/("desktop-v"+v)
    prepare(v, {a["name"]:a for a in info["assets"]}, stage)
    if not check:
        activate(v, stage)


if __name__ == "__main__":
    with (STATE/"sync.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if len(sys.argv) == 3 and sys.argv[1] == "restore":
            v = sys.argv[2]
            version(v)
            require(current() == v, "Restore only the active release")
            (STATE/"paused").touch()
            restore(STATE/("desktop-v"+v)/"before")
        elif not (STATE/"paused").exists():
            require(sys.argv[1:] in ([], ["check"]), "Unexpected arguments")
            sync(len(sys.argv) == 2)
