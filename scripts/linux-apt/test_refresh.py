import hashlib
import base64
import http.server
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import threading
import unittest
from datetime import datetime, timedelta, timezone
from functools import partial
from unittest.mock import patch

import refresh
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.exceptions import InvalidSignature


class DesktopSignatureTest(unittest.TestCase):
    def test_windows_only_release_keeps_last_signed_linux_version(self):
        private = Ed25519PrivateKey.generate()
        public = private.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)

        def envelope(v):
            raw = json.dumps({'version': v, 'url': f'{refresh.MIRROR}Linzhuo-{v}-windows-x64-setup.exe'}).encode()
            signature = base64.b64encode(private.sign(raw))
            return b'{"manifest":' + raw + b',"signature":"' + signature + b'"}'

        with tempfile.TemporaryDirectory() as root, patch.object(refresh, 'DESKTOP_KEY', base64.b64encode(public)):
            updates = Path(root) / 'updates'
            updates.mkdir()
            primary = updates / 'windows-amd64.json'
            primary.write_bytes(envelope('1.0.11'))
            baseline = updates / 'linux-base-for-1.0.11.json'
            baseline.write_bytes(envelope('1.0.10'))
            self.assertEqual(refresh.linux_release_version(Path(root)), '1.0.10')
            baseline.write_bytes(envelope('1.0.10').replace(b'1.0.10', b'1.0.09'))
            with self.assertRaises(InvalidSignature):
                refresh.linux_release_version(Path(root))
            baseline.write_bytes(envelope('1.0.12'))
            with self.assertRaises(ValueError):
                refresh.linux_release_version(Path(root))
            primary.write_bytes(envelope('1.0.12'))
            self.assertEqual(refresh.linux_release_version(Path(root)), '1.0.12')

    def test_exact_signed_bytes_and_primary_channel(self):
        private = Ed25519PrivateKey.generate()
        public = private.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)
        payload = b'{"version": "0.9.6", "url":"https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-0.9.6-windows-x64-setup.exe"}'
        signature = json.dumps(base64.b64encode(private.sign(payload)).decode()).encode()
        raw = b'{"manifest":' + payload + b',"signature":' + signature + b'}'
        with patch.object(refresh, 'DESKTOP_KEY', base64.b64encode(public)):
            self.assertEqual(refresh.signed_version(raw), '0.9.6')
            with self.assertRaises(InvalidSignature):
                refresh.signed_version(raw.replace(b'0.9.6', b'0.9.7'))
            for folder in (b'v0.9.6', b'v0.9.5'):
                data = payload.replace(b'downloads/', b'downloads/' + folder + b'/')
                sig = base64.b64encode(private.sign(data))
                env = b'{"manifest":' + data + b',"signature":"' + sig + b'"}'
                if folder == b'v0.9.6':
                    self.assertEqual(refresh.signed_version(env), '0.9.6')
                else:
                    with self.assertRaises(ValueError):
                        refresh.signed_version(env)


def command(*args, env=None):
    return subprocess.check_output(args, env=env, stderr=subprocess.PIPE, text=True)


class SignedRepositoryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.repo = self.root / 'apt'
        self.home = self.root / 'gpg'
        self.home.mkdir(mode=0o700)
        command('gpg', '--homedir', self.home, '--batch', '--passphrase', '', '--quick-gen-key',
                'Linzhuo APT fixture <fixture@invalid.example>', 'ed25519', 'sign', '0')
        keys = command('gpg', '--homedir', self.home, '--with-colons', '--list-keys')
        self.fpr = next(l.split(':')[9] for l in keys.splitlines() if l.startswith('fpr:'))
        self.now = datetime.now(timezone.utc)

    def pair(self, version):
        result = {}
        for arch in refresh.ARCHES:
            root = self.root / (version + '-' + arch)
            (root / 'DEBIAN').mkdir(parents=True)
            (root / 'DEBIAN/control').write_text(
                f'Package: linzhuo\nVersion: {version}\nArchitecture: {arch}\n'
                'Maintainer: QA <fixture@invalid.example>\nDescription: Fixture\n')
            file = self.root / f'Linzhuo-{version}-linux-{arch}.deb'
            command('dpkg-deb', '--build', '--root-owner-group', root, file)
            result[arch] = file, refresh.digest(file)
        return result

    def publish(self, v, pair, now=None):
        return refresh.publish(self.repo, v, pair, self.home, self.fpr, now or self.now)

    def test_transaction_and_old_clients(self):
        old = self.pair('0.9.5')
        self.assertTrue(self.publish('0.9.5', old))
        baseline = (self.repo / 'dists').resolve()
        old_bytes = (baseline / 'noble/main/binary-amd64/Packages.gz').read_bytes()
        url = self.repo / 'dists/noble/main/binary-amd64/by-hash/SHA256' / hashlib.sha256(old_bytes).hexdigest()
        self.assertFalse(self.publish('0.9.5', old))
        self.assertEqual(refresh.previously_signed_pair(self.repo, '0.9.5', self.home, self.fpr)['amd64'][1], old['amd64'][1])
        self.assertTrue(self.publish('0.9.5', old, self.now + timedelta(days=24)))
        active = (self.repo / 'dists').resolve()
        new = self.pair('0.9.6')
        with self.assertRaises(ValueError):
            self.publish('0.9.6', {'amd64': new['amd64']})
        with self.assertRaises(ValueError):
            self.publish('0.9.5', dict(old, amd64=(old['amd64'][0], 'c'*64)))
        with patch.object(refresh, 'verify_release', side_effect=ValueError('bad signature')):
            with self.assertRaisesRegex(ValueError, 'bad signature'):
                self.publish('0.9.6', new)
        self.assertEqual((self.repo / 'dists').resolve(), active)
        self.assertTrue(self.publish('0.9.6', new))
        self.assertEqual(url.read_bytes(), old_bytes)
        self.assertEqual(len(list((self.repo / 'pool/main/l/linzhuo').glob('*.deb'))), 4)
        with self.assertRaises(ValueError):
            self.publish('0.9.5', old)
        for suite in refresh.SUITES:
            for arch in refresh.ARCHES:
                index = self.repo / 'dists' / suite / 'main' / ('binary-' + arch) / 'Packages'
                self.assertIn('Version: 0.9.6', index.read_text())
                self.assertIn('Architecture: '+arch, index.read_text())

    def test_release_provenance_and_invalid_deb_metadata(self):
        mirror = self.root / 'mirror'
        downloads = mirror / 'downloads'
        downloads.mkdir(parents=True)
        pair = self.pair('0.9.6')
        assets = []
        sums = []
        for arch, (path, sha) in pair.items():
            shutil.copyfile(path, downloads / path.name)
            sums.append(f'{sha}  {path.name}\n')
            assets.append(dict(name=path.name, digest='sha256:'+sha, size=path.stat().st_size, state='uploaded',
                               browser_download_url=f'https://github.com/{refresh.PROJECT}/releases/download/v0.9.6/{path.name}'))
        (downloads / 'SHA256SUMS.txt').write_text(''.join(sums))
        release = dict(tag_name='v0.9.6', draft=False, prerelease=False, published_at='2026-01-01', assets=assets)
        self.assertEqual(len(refresh.release_pair(mirror,'0.9.6',release)), 2)
        with self.assertRaises(ValueError):
            refresh.release_pair(mirror,'0.9.6',dict(release, prerelease=True))
        with self.assertRaises(ValueError):
            refresh.release_pair(mirror,'0.9.6',dict(release, assets=assets[:1]))
        (downloads / 'SHA256SUMS.txt').write_text(sums[1])
        with self.assertRaises(ValueError):
            refresh.release_pair(mirror,'0.9.6',release)
        with self.assertRaises(ValueError):
            refresh.package_index(pair['arm64'][0], '0.9.6', 'amd64', 'invalid.deb', pair['arm64'][1])

    def test_real_apt_and_by_hash_requests(self):
        self.publish('0.9.6', self.pair('0.9.6'))
        requests = []
        class Handler(http.server.SimpleHTTPRequestHandler):
            def log_message(self, *unused):
                requests.append(self.path)
        server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), partial(Handler, directory=str(self.repo)))
        self.addCleanup(server.server_close)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        conf = self.root / 'client'
        conf.mkdir()
        for directory in ('empty', 'lists/partial', 'archives/partial'):
            (conf / directory).mkdir(parents=True)
        (conf / 'status').touch()
        (conf / 'sources.list').write_text(
            f'deb [arch=amd64,arm64 signed-by={self.repo}/linzhuo-archive-keyring.gpg] '
            f'http://127.0.0.1:{server.server_port}/ trixie main\n')
        settings = conf / 'apt.conf'
        settings.write_text(
            f'Dir::Etc::parts "{conf}/empty";\nDir::Etc::main "{conf}/unused";\n'
            f'Dir::Etc::sourcelist "{conf}/sources.list";\nDir::Etc::sourceparts "{conf}/empty";\n'
            f'Dir::State::status "{conf}/status";\nDir::State::lists "{conf}/lists";\n'
            f'Dir::Cache::archives "{conf}/archives";\nDir::Cache::pkgcache "";\nDir::Cache::srcpkgcache "";\n'
            'APT::Architecture "amd64"; APT::Architectures { "amd64"; "arm64"; };\n'
            'Acquire::Languages "none"; APT::Update::Error-Mode "any";\n')
        env = dict(os.environ, APT_CONFIG=str(settings), LC_ALL='C')
        command('apt-get', 'update', env=env)
        for arch in refresh.ARCHES:
            status = command('apt-cache', 'policy', 'linzhuo:'+arch, env=env)
            self.assertIn('Candidate: 0.9.6', status)
        self.assertTrue(any('/by-hash/SHA256/' in p for p in requests))


if __name__ == '__main__':
    unittest.main()
