"""Serve only verified historical desktop assets through a local systemd socket."""
import concurrent.futures
import http.server
import json
import os
from pathlib import Path
import shutil
import socket
import socketserver
import subprocess
import tempfile
import threading
import time

from common import API, require, sha

CATALOG = Path("/var/lib/linzhuo-history/catalog.json")
CACHE = Path("/var/cache/linzhuo-history")
POOL = concurrent.futures.ThreadPoolExecutor(3)
LOCK = threading.Lock()
PENDING = {}
BACKOFF = {}
LIMIT = 512 * 1024**2


def fetch(entry):
    digest = entry["sha"]
    url = API+"/releases/assets/"+str(int(entry["id"]))
    require(shutil.disk_usage(CACHE).free > 2*1024**3, "Low space")
    with tempfile.TemporaryDirectory(dir=CACHE) as d:
        p = Path(d)/"package"
        subprocess.run(["curl","-fsSL","--proto","=https","--max-time","120",
                        "--connect-timeout","12","--retry","2","--max-filesize",str(entry["size"]),
                        "-H","Accept: application/octet-stream","-o",p,url], check=True, timeout=380)
        require(p.stat().st_size == entry["size"] and sha(p) == digest, "Corrupt package")
        with LOCK:
            evict(entry["size"])
            p.replace(CACHE/digest)


def evict(reserve=0):
    files = sorted((p for p in CACHE.iterdir() if len(p.name)==64 and p.is_file()),
                   key=lambda p:p.stat().st_mtime)
    total = sum(p.stat().st_size for p in files)+reserve
    for p in files:
        st = p.stat()
        if total <= LIMIT and time.time()-st.st_mtime < 7*86400:
            break
        total -= st.st_size
        p.unlink()


def complete(future, key):
    with LOCK:
        PENDING.pop(key, None)
        if future.exception():
            print("Failed to restore",key,future.exception(),flush=True)
            BACKOFF[key] = time.time()+300


def open_package(entry):
    key = entry["sha"]
    p = CACHE/key
    with LOCK:
        if p.exists():
            if p.stat().st_size == entry["size"] and sha(p)==key:
                p.touch()
                return p.open("rb")
            p.unlink()
        future = PENDING.get(key)
        new = future is None
        if new:
            if len(PENDING)>=5 or BACKOFF.get(key,0)>time.time():
                return None
            future = PENDING[key] = POOL.submit(fetch,entry)
    if new:
        future.add_done_callback(lambda f: complete(f,key))
    try:
        future.result(timeout=22)
        return p.open("rb")
    except Exception:
        return None


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self,*args):
        pass

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        path = self.path.split("?",1)[0]
        entry = json.loads(CATALOG.read_bytes()).get(path)
        if not entry:
            self.send_error(404)
            return
        stream = open_package(entry)
        if stream is None:
            self.send_response(302)
            self.send_header("Location",entry["url"])
            self.send_header("Cache-Control","no-store")
            self.end_headers()
            return
        with stream:
            self.send_response(200)
            self.send_header("Content-Length",str(entry["size"]))
            self.send_header("Content-Type","application/octet-stream")
            self.send_header("Cache-Control","public, max-age=31536000, immutable")
            self.end_headers()
            if self.command=="GET":
                try:
                    shutil.copyfileobj(stream,self.wfile,1024*256)
                except (BrokenPipeError, ConnectionResetError):
                    pass


class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


if __name__ == "__main__":
    require(os.environ.get("LISTEN_FDS")=="1", "Use systemd socket activation")
    server = Server("",Handler,bind_and_activate=False)
    server.socket.close()
    server.socket = socket.socket(fileno=3)
    evict()
    server.serve_forever()
