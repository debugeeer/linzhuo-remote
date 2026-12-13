"""Register immutable desktop packages before retiring old local copies."""
import fcntl
import json
import os
from pathlib import Path
import re
import sys
import tempfile
from urllib.request import Request, urlopen

from common import API, names, require, sha, version
from sync import STATE, MEDIA, current, METADATA, MIRROR

BASE = "https://github.com/manibookmark/linzhuo-remote/releases/download/"
PREFIX = "/linzhuo/downloads/"
CATALOG = Path("/var/lib/linzhuo-history/catalog.json")


def metadata(v):
    with urlopen(Request(API+"/releases/tags/v"+v,headers={"User-Agent":"Linzhuo-history"}),timeout=25) as r:
        rel = json.load(r)
    require(not rel["draft"] and not rel["prerelease"] and rel["tag_name"]=="v"+v,"Not a stable release")
    return {a["name"]:a for a in rel["assets"]}


def owned(p):
    return p.stat().st_uid == 0


def retire(apply):
    if (STATE/"paused").exists():
        return
    live = current()
    channels = {Path(n).stem: json.loads((MIRROR/n).read_bytes())["manifest"]["version"]
                for n in METADATA if n.startswith("updates/")}
    if any(v != live for v in channels.values()):
        # A Windows-only release keeps the previous Linux and macOS packages
        # live. Never retire by Windows version while this split is in effect.
        mac = channels.get("darwin-universal")
        windows = ("windows-amd64", "windows-amd64-service", "windows-386", "windows-386-service")
        require(channels == {**dict.fromkeys(windows, live), "darwin-universal": mac}
                and version(mac) < version(live), "Inconsistent channels")
        base = MIRROR/"updates"/f"linux-base-for-{live}.json"
        require(base.is_file() and json.loads(base.read_bytes())["manifest"]["version"] == mac,
                "Inconsistent channels")
        print(f"Windows-only release {live}, Linux/macOS {mac}. Skipping package retirement.", flush=True)
        return
    versions = {}
    for p in MEDIA.glob("Linzhuo-*-windows-x64-setup.exe"):
        m = re.fullmatch(r"Linzhuo-([0-9]+\.[0-9]+\.[0-9]+)-windows-x64-setup\.exe",p.name)
        if m and version(m[1]) <= version(live):
            versions[m[1]] = version(m[1])
    keep = sorted(versions,key=version,reverse=True)[:3]
    require(live in keep,"Missing live installer")
    catalog = json.loads(CATALOG.read_bytes()) if CATALOG.exists() else {}
    targets = []
    for v in sorted(set(versions)-set(keep),key=version):
        info = metadata(v)
        for n in names(v):
            for p in [MEDIA/n, MEDIA/("v"+v)/n]:
                if not p.exists():
                    continue
                require(p.resolve()==p and p.is_file() and owned(p), str(p))
                a = info[n]
                url = BASE+"v"+v+"/"+n
                digest = sha(p)
                require(a["browser_download_url"] == url and a["state"]=="uploaded" and
                        a["digest"]=="sha256:"+digest and 0 < a["size"] == p.stat().st_size <= 128*1024**2, n)
                path = PREFIX+p.relative_to(MEDIA).as_posix()
                entry = dict(id=int(a["id"]),size=a["size"],sha=digest,url=url)
                require(catalog.get(path,entry)==entry, "Conflicting history entry")
                catalog[path]=entry
                targets.append((p,entry))
    print("Retain",keep,"verified",len(targets),"paths",sum(a["size"] for p,a in targets),flush=True)
    if not targets:
        return
    with tempfile.NamedTemporaryFile(dir=CATALOG.parent,delete=False) as f:
        f.write(json.dumps(catalog,sort_keys=True,indent=2).encode())
        os.fchmod(f.fileno(),0o644)
    os.replace(f.name,CATALOG)
    if apply:
        require(current()==live and not (STATE/"paused").exists(),"Release changed")
        require(Path("/run/linzhuo-history.sock").is_socket(),"History socket unavailable")
        for p,a in sorted(targets,key=lambda pair:pair[0].name.endswith("-windows-x64-setup.exe")):
            require(p.resolve()==p and sha(p)==a["sha"],str(p))
            p.unlink()


if __name__ == "__main__":
    require(sys.argv[1:] in (["register"],["retire"]), "Choose register or retire")
    with (STATE/"sync.lock").open("a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        retire(sys.argv[1]=="retire")
