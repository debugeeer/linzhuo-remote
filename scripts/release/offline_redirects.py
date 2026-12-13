"""Render exact URL redirects for previously published offline links."""
from pathlib import Path
import json
import re

root = "/linzhuo/downloads/offline/0.9.5-r1/"
release = "https://github.com/manibookmark/linzhuo-remote/releases/download/offline-0.9.5-r1/"
items = json.loads(Path(__file__).with_name("offline-095.json").read_bytes())
for name, info in items.items():
    parts = [name, *info["path"].split("/")]
    if not all(re.fullmatch("[A-Za-z0-9][A-Za-z0-9._-]*", p) for p in parts):
        raise ValueError(name)
    print(f'location = {root}{info["path"]} {{')
    print('    add_header Cache-Control "no-store" always;')
    print(f'    return 302 {release}{name};')
    print("}")
for suffix in ("sources/", "sources/index.html", "sources"):
    print("location = "+root+suffix+" { return 302 https://lz.zj-ai.cn/offline/sources.html; }")
