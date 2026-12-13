"""Exercise publication in a private fake origin, never touch production paths."""
import base64
import hashlib
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

import common
import sync


class MirrorTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        mirror = root/"mirror"
        web = root/"web"
        (web/"releases/old").mkdir(parents=True)
        (web/"current").symlink_to("releases/old")
        for name, value in dict(STATE=root, MIRROR=mirror, MEDIA=mirror/"downloads",
                                WEB=web, CURRENT=web/"current").items():
            p = patch.object(sync, name, value)
            p.start()
            self.addCleanup(p.stop)
        for n in sync.METADATA:
            (mirror/n).parent.mkdir(parents=True, exist_ok=True)
            (mirror/n).write_text('{"manifest":{"version":"1.0.9"}}')
        self.v = v = "1.0.10"
        self.stage = root/"stage"
        key = Ed25519PrivateKey.generate()
        public = key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)
        p = patch.object(common, "PUBLIC", base64.b64encode(public).decode())
        p.start()
        self.addCleanup(p.stop)
        def encode(b):
            return base64.b64encode(b).decode()
        self.media = {n:n.encode() for n in common.names(v)}
        files = {n:hashlib.sha256(b).hexdigest() for n,b in self.media.items()}
        self.media["SHA256SUMS.txt"] = common.checksums(files)
        updates = {}
        for c,s in common.CHANNELS.items():
            n = "Linzhuo-"+v+"-"+s
            m = dict(version=v, url=common.address(v,s), sha256=files[n], size=len(self.media[n]))
            raw = json.dumps(m, separators=(",",":")).encode()
            updates[c] = json.dumps(dict(manifest=m, signature=encode(key.sign(raw))), separators=(",",":"))
        data = json.dumps(dict(version=v, files=files, updates=updates,
                               site={n:encode(n.encode()) for n in common.SITE})).encode()
        signature = key.sign(b"linzhuo-desktop-v1\n"+data)
        self.media[common.INDEX] = json.dumps(dict(catalog=encode(data), signature=encode(signature))).encode()
        self.assets = {n:dict(name=n, size=len(b), digest="sha256:"+hashlib.sha256(b).hexdigest())
                       for n,b in self.media.items()}

    def prepare(self):
        def download(a, dest, limit):
            dest.write_bytes(self.media[a["name"]])
        with patch.object(sync, "fetch", download):
            sync.prepare(self.v, self.assets, self.stage)

    def test_restore(self):
        self.prepare()
        sync.activate(self.v, self.stage)
        self.assertEqual(sync.current(), self.v)
        self.assertTrue((sync.CURRENT/"index.html").exists())
        self.assertTrue((sync.MEDIA/"v1.0.10/Linzhuo-1.0.10-macos-universal.zip").exists())
        sync.restore(self.stage/"before")
        self.assertEqual(sync.current(), "1.0.9")
        self.assertEqual(sync.CURRENT.resolve().name, "old")

    def test_interruption(self):
        self.prepare()
        real = sync.switch
        def fail(src, dest):
            if src == self.stage/sync.PRIMARY:
                raise OSError("injected")
            real(src, dest)
        with patch.object(sync, "switch", fail), self.assertRaises(OSError):
            sync.activate(self.v, self.stage)
        self.assertEqual(sync.CURRENT.resolve().name, "old")
        for n in sync.METADATA:
            self.assertIn("1.0.9", (sync.MIRROR/n).read_text())

    def test_corruption(self):
        self.prepare()
        (self.stage/"downloads"/common.names(self.v)[0]).write_bytes(b"bad")
        with self.assertRaises(ValueError):
            sync.activate(self.v, self.stage)
        self.assertEqual(sync.current(), "1.0.9")

    def test_unsigned(self):
        from cryptography.exceptions import InvalidSignature
        obj = json.loads(self.media[common.INDEX])
        obj["signature"] = base64.b64encode(bytes(64)).decode()
        self.media[common.INDEX] = json.dumps(obj).encode()
        with self.assertRaises(InvalidSignature):
            self.prepare()


if __name__ == "__main__":
    unittest.main()
