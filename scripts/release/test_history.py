"""Exercise cold loads, integrity checks and retirement without external network."""
import hashlib
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import history
import retain


class HistoryTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        self.p = root
        disk = patch.object(history.shutil, "disk_usage")
        disk.start().return_value.free = 4 * 1024**3
        self.addCleanup(disk.stop)
        for module, variables in [
            (history, dict(CACHE=root/"cache", BACKOFF={}, PENDING={})),
            (retain, dict(MEDIA=root/"downloads", STATE=root, MIRROR=root,
                          CATALOG=root/"catalog.json")),
        ]:
            mocked = patch.multiple(module, **variables)
            mocked.start()
            self.addCleanup(mocked.stop)
        history.CACHE.mkdir()
        retain.MEDIA.mkdir()

    def test_cache(self):
        data=b"package"
        key=hashlib.sha256(data).hexdigest()
        entry=dict(sha=key, size=len(data),id=123)
        def deliver(args, **opts):
            Path(args[args.index("-o")+1]).write_bytes(data)
        with patch.object(history.subprocess, "run", side_effect=deliver) as fetch:
            for i in range(2):
                with history.open_package(entry) as f:
                    self.assertEqual(f.read(),data)
            self.assertEqual(fetch.call_count,1)
            (history.CACHE/key).write_bytes(b"invalid")
            with history.open_package(entry) as f:
                self.assertEqual(f.read(),data)
            self.assertEqual(fetch.call_count,2)
        with patch.object(history, "LIMIT", 1):
            history.evict()
        self.assertFalse((history.CACHE/key).exists())

    def test_corrupt_download(self):
        entry=dict(sha="0"*64,size=3,id=3)
        def bad(args, **opts):
            Path(args[args.index("-o")+1]).write_bytes(b"bad")
        with patch.object(history.subprocess,"run",side_effect=bad):
            self.assertIsNone(history.open_package(entry))
            self.assertFalse((history.CACHE/entry["sha"]).exists())

    def test_register_only_verified_versions(self):
        (self.p/"updates").mkdir()
        for n in retain.METADATA:
            if n.startswith("updates/"):
                (self.p/n).write_text('{"manifest":{"version":"1.0.10"}}')
        def installer(v):
            return "Linzhuo-"+v+"-windows-x64-setup.exe"
        for v in ("1.0.7","1.0.8","1.0.9","1.0.10"):
            (retain.MEDIA/installer(v)).write_bytes(b"test")
        n = installer("1.0.7")
        old = retain.MEDIA/n
        asset = dict(id=77, browser_download_url=retain.BASE+"v1.0.7/"+n, size=4,
                     state="uploaded",digest="sha256:"+retain.sha(old))
        with patch.object(retain,"metadata",return_value={n:asset}), patch.object(
                retain,"current",return_value="1.0.10"):
            with patch.object(retain, "owned",return_value=True):
                retain.retire(False)
                self.assertEqual(list(json.loads(retain.CATALOG.read_bytes())), [retain.PREFIX+n])
                self.assertTrue(old.exists())
                old.write_bytes(b"oops")
                with self.assertRaises(ValueError):
                    retain.retire(True)
                self.assertTrue(old.exists())


if __name__=="__main__":
    unittest.main()
