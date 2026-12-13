#!/usr/bin/env python3
"""Publish a complete, signed Linzhuo APT snapshot from the official mirror."""
import argparse
import base64
from datetime import datetime, timedelta, timezone
from email.parser import Parser
from email.utils import format_datetime, parsedate_to_datetime
import fcntl
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from urllib.request import HTTPRedirectHandler, Request, build_opener
import uuid
from urllib.error import HTTPError, URLError

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey


PROJECT = 'manibookmark/linzhuo-remote'
MIRROR = 'https://yl.zj-ai.cn/linzhuo/downloads/'
DESKTOP_KEY = '7HzmhT46zRLVvVaLSyDqEh26YB3S+4AxDzEuhc/THR4='
ARCHES = ('amd64', 'arm64')
SUITES = ('noble', 'resolute', 'trixie')
VERSION = r'(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)'


def require(condition, message):
    if not condition:
        raise ValueError(message)


def digest(path):
    sha = hashlib.sha256()
    with path.open('rb') as src:
        for block in iter(lambda: src.read(1024 * 1024), b''):
            sha.update(block)
    return sha.hexdigest()


def signed_version(envelope):
    # The Go release signer signs the exact JSON bytes of the manifest.
    raw = envelope.decode('utf-8')
    start = re.match(r'^\s*\{\s*"manifest"\s*:\s*', raw)
    require(start and len(envelope) <= 32768, 'Unexpected desktop release envelope')
    manifest, end = json.JSONDecoder().raw_decode(raw, start.end())
    signed = json.loads(raw)
    require(set(signed) == {'manifest','signature'} and signed['manifest'] == manifest,
            'Ambiguous desktop release envelope')
    key = Ed25519PublicKey.from_public_bytes(base64.b64decode(DESKTOP_KEY, validate=True))
    key.verify(base64.b64decode(signed['signature'], validate=True), raw[start.end():end].encode())
    version = manifest['version']
    require(re.fullmatch(VERSION, version), 'Invalid signed desktop version')
    name = f'Linzhuo-{version}-windows-x64-setup.exe'
    require(manifest['url'] in (MIRROR + name, f'{MIRROR}v{version}/{name}'),
            'Expected the primary Windows desktop channel')
    return version


def linux_release_version(mirror):
    updates = mirror / 'updates'
    current = signed_version((updates / 'windows-amd64.json').read_bytes())
    # A Windows-only release keeps the last complete desktop release's
    # signed envelope. The marker is scoped to this Windows version so
    # the next full release automatically resumes normal publication.
    baseline = updates / f'linux-base-for-{current}.json'
    if not baseline.exists():
        return current
    previous = signed_version(baseline.read_bytes())
    require(tuple(map(int, previous.split('.'))) < tuple(map(int, current.split('.'))),
            'Invalid Linux baseline')
    return previous


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def github_release(version):
    url = f'https://api.github.com/repos/{PROJECT}/releases/tags/v{version}'
    headers = {'User-Agent':'Linzhuo-APT-Publisher', 'Accept':'application/vnd.github+json'}
    token = os.environ.get('GITHUB_TOKEN')
    if token:
        headers['Authorization'] = 'Bearer ' + token
    with build_opener(NoRedirect()).open(Request(url, headers=headers), timeout=30) as response:
        raw = response.read(4 * 1024 * 1024 + 1)
    require(len(raw) <= 4 * 1024 * 1024, 'GitHub release metadata too large')
    return json.loads(raw)


def release_pair(mirror, version, release):
    require(release['tag_name'] == 'v' + version and release['draft'] is False
            and release['prerelease'] is False and release.get('published_at'),
            'GitHub release is not the corresponding published stable tag')
    checksums = (mirror / 'downloads/SHA256SUMS.txt').read_text().splitlines()
    pair = {}
    for arch in ARCHES:
        name = f'Linzhuo-{version}-linux-{arch}.deb'
        assets = [a for a in release['assets'] if a['name'] == name]
        require(len(assets) == 1, 'Missing or ambiguous GitHub release asset ' + name)
        asset = assets[0]
        url = f'https://github.com/{PROJECT}/releases/download/v{version}/{name}'
        require(asset['state'] == 'uploaded' and asset['browser_download_url'] == url,
                'Unexpected GitHub asset state or URL for ' + name)
        gh_hash = re.fullmatch(r'sha256:([0-9a-f]{64})', asset.get('digest') or '')
        require(gh_hash, 'Missing GitHub SHA-256 for ' + name)
        sha = gh_hash[1]
        matches = [row.split()[0] for row in checksums
                   if re.fullmatch(r'[a-fA-F0-9]{64}\s+\*?' + re.escape(name), row)]
        require(len(matches) == 1 and matches[0].lower() == sha,
                'Mirror checksum does not match GitHub for ' + name)
        path = mirror / 'downloads' / name
        require(path.is_file() and not path.is_symlink() and 0 < asset['size'] <= 200 * 1024**2
                and path.stat().st_size == asset['size'] and digest(path) == sha,
                'Mirror artifact is missing, incomplete or differs from GitHub: ' + name)
        pair[arch] = (path, sha)
    return pair


def output(*command):
    return subprocess.check_output(command)


def run(*command):
    subprocess.run(command, check=True, stdout=subprocess.DEVNULL)


def signing_key(home, fingerprint):
    require(re.fullmatch(r'(?:[A-F0-9]{40}|[A-F0-9]{64})', fingerprint),
            'Use a complete uppercase primary-key fingerprint')
    args = ['gpg', '--homedir', str(home), '--batch', '--no-tty']
    info = output(*args, '--with-colons', '--list-keys', fingerprint).decode()
    primary = next((line.split(':')[9] for line in info.splitlines() if line.startswith('fpr:')), '')
    require(primary == fingerprint, 'GPG did not select the requested primary key')
    keyring = output(*args, '--export-options', 'export-minimal', '--export', fingerprint)
    require(keyring, 'GPG public-key export was empty')
    return args + ['--local-user', fingerprint, '--digest-algo', 'SHA256'], keyring


def package_index(file, version, arch, name, sha):
    control = output('dpkg-deb', '--field', file).decode('utf-8').rstrip('\n')
    metadata = Parser().parsestr(control)
    expected = {'Package':'linzhuo', 'Version':version, 'Architecture':arch}
    for field, value in expected.items():
        require(metadata.get_all(field) == [value], f'Invalid DEB {field} in {name}')
    for field in ('Filename', 'Size', 'MD5sum', 'SHA1', 'SHA256', 'SHA512'):
        require(field not in metadata, 'DEB contains reserved index field ' + field)
    require('\n\n' not in control, 'Multiple DEB control paragraphs')
    index = f'{control}\nFilename: pool/main/l/linzhuo/{name}\nSize: {file.stat().st_size}\nSHA256: {sha}\n\n'
    return index.encode()


def immutable(source, target, sha):
    target.parent.mkdir(parents=True, exist_ok=True)
    if target.exists():
        require(not target.is_symlink() and target.is_file() and digest(target) == sha,
                f'Refusing to replace a published file: {target.name}')
        return
    os.link(source, target)  # Source is a verified private copy on the repository filesystem.


def verify_release(suite_dir, keyring):
    args = ['gpgv', '--keyring', str(keyring)]
    run(*args, suite_dir / 'InRelease')
    run(*args, suite_dir / 'Release.gpg', suite_dir / 'Release')
    # InRelease and the detached signature must describe the very same indexes.
    plaintext = output(*args, '--output', '-', suite_dir / 'InRelease')
    require(plaintext == (suite_dir / 'Release').read_bytes(), 'Clear-signed Release mismatch')


def existing_snapshot(repo, version, pair, now):
    active = repo / 'dists'
    if not active.is_symlink():
        require(not active.exists(), 'Unmanaged dists directory; migrate explicitly')
        return False
    current = active.resolve(strict=True)
    require(current.parent == repo / '.snapshots', 'Unexpected dists symlink target')
    dates = []
    versions = set()
    for suite in SUITES:
        release = Parser().parsestr((current / suite / 'Release').read_text())
        dates.append(parsedate_to_datetime(release['Valid-Until']))
        for arch in ARCHES:
            index = current / suite / 'main' / ('binary-' + arch) / 'Packages'
            meta = Parser().parsestr(index.read_text())
            old = meta['Version']
            require(old and re.fullmatch(VERSION, old), 'Unrecognized published version')
            versions.add(old)
            if old == version:
                require(meta['SHA256'] == pair[arch][1], 'Already published version has changed')
    require(len(versions) == 1, 'Published suites or architectures disagree')
    current_version = versions.pop()
    numeric = lambda v: tuple(map(int, v.split('.')))
    require(numeric(version) >= numeric(current_version), 'Refusing to downgrade APT repository')
    return version == current_version and min(dates) > now + timedelta(days=7)


def build_suite(snapshot, generation, suite, indexes, now, sign_args, keyring, store):
    suite_dir = snapshot / suite
    rows = []
    for arch, contents in indexes.items():
        binary = suite_dir / 'main' / ('binary-' + arch)
        binary.mkdir(parents=True)
        final_binary = generation / binary.relative_to(snapshot)
        (binary / 'by-hash').symlink_to(os.path.relpath(store, final_binary), target_is_directory=True)
        for name, data in [('Packages', contents), ('Packages.gz', gzip.compress(contents, mtime=0))]:
            dest = binary / name
            dest.write_bytes(data)
            sha = hashlib.sha256(data).hexdigest()
            immutable(dest, store / 'SHA256' / sha, sha)
            rows.append(f' {sha} {len(data)} {dest.relative_to(suite_dir).as_posix()}')
    fields = [
        'Origin: Linzhuo', 'Label: Linzhuo', 'Suite: ' + suite, 'Codename: ' + suite,
        'Date: ' + format_datetime(now, usegmt=True),
        'Valid-Until: ' + format_datetime(now + timedelta(days=30), usegmt=True),
        'Architectures: amd64 arm64', 'Components: main', 'Acquire-By-Hash: yes', 'SHA256:', *rows
    ]
    release = suite_dir / 'Release'
    release.write_text('\n'.join(fields) + '\n', encoding='ascii')
    run(*sign_args, '--clearsign', '--output', suite_dir / 'InRelease', release)
    run(*sign_args, '--armor', '--detach-sign', '--output', suite_dir / 'Release.gpg', release)
    verify_release(suite_dir, keyring)


def publish(repo, version, pair, home, fingerprint, now=None):
    require(set(pair) == set(ARCHES) and re.fullmatch(VERSION, version), 'Both architectures are required')
    now = now or datetime.now(timezone.utc)
    repo = repo.resolve()
    repo.mkdir(parents=True, exist_ok=True)
    snapshots = repo / '.snapshots'
    snapshots.mkdir(exist_ok=True)
    with (repo / '.publish.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        sign_args, public = signing_key(home, fingerprint)
        public_path = repo / 'linzhuo-archive-keyring.gpg'
        if public_path.exists():
            require(public_path.read_bytes() == public,
                    'Published keyring differs; coordinate key rotation before publishing')
        unchanged = existing_snapshot(repo, version, pair, now)
        pool = repo / 'pool/main/l/linzhuo'
        if unchanged:
            require(public_path.read_bytes() == public, 'Missing public keyring')
            for arch in ARCHES:
                path, sha = pair[arch]
                require(digest(pool / path.name) == sha, 'Published pool content has changed')
            return False
        with tempfile.TemporaryDirectory(dir=snapshots, prefix='.work-') as temp:
            work = Path(temp)
            snap = work / 'dists'
            keyring = work / 'keyring.gpg'
            keyring.write_bytes(public)
            indexes = {}
            copied = []
            for arch in ARCHES:
                src, sha = pair[arch]
                name = f'Linzhuo-{version}-linux-{arch}.deb'
                require(src.name == name, 'Invalid DEB filename')
                copy = work / name
                run('cp', '--reflink=auto', '--', src, copy)
                require(digest(copy) == sha, 'DEB changed while staging: ' + name)
                copy.chmod(0o644)
                indexes[arch] = package_index(copy, version, arch, name, sha)
                copied.append((copy, pool / name, sha))
            store = repo / 'by-hash'
            generation = snapshots / (version + '-' + uuid.uuid4().hex)
            for suite in SUITES:
                build_suite(snap, generation, suite, indexes, now, sign_args, keyring, store)
            for copy, target, sha in copied:
                immutable(copy, target, sha)
            if not public_path.exists():
                keyring.chmod(0o644)
                os.link(keyring, public_path)
            snap.rename(generation)
            link = work / 'new-dists'
            link.symlink_to(generation.relative_to(repo), target_is_directory=True)
            os.replace(link, repo / 'dists')
            return True


def previously_signed_pair(repo, version, home, fingerprint):
    """Recover exactly the signed, already-published version during a GitHub outage."""
    current = (repo / 'dists').resolve(strict=True)
    require(current.parent == repo.resolve() / '.snapshots', 'No managed snapshot to renew')
    public_path = repo / 'linzhuo-archive-keyring.gpg'
    _, public = signing_key(home, fingerprint)
    require(public_path.read_bytes() == public, 'Published keyring differs from configured signer')
    pair = {}
    for suite in SUITES:
        suite_dir = current / suite
        verify_release(suite_dir, public_path)
        release = Parser().parsestr((suite_dir / 'Release').read_text())
        require(release['Origin'] == release['Label'] == 'Linzhuo'
                and release['Suite'] == release['Codename'] == suite,
                'Unexpected signed suite identity')
        rows = [line.split() for line in release['SHA256'].splitlines() if line.strip()]
        for arch in ARCHES:
            relative = f'main/binary-{arch}/Packages'
            hashes = [sha for sha, size, name in rows if name == relative]
            index = suite_dir / relative
            require(hashes == [digest(index)], 'Signed Packages digest mismatch')
            meta = Parser().parsestr(index.read_text())
            filename = f'pool/main/l/linzhuo/Linzhuo-{version}-linux-{arch}.deb'
            require(meta['Version'] == version and meta['Architecture'] == arch
                    and meta['Package'] == 'linzhuo' and meta['Filename'] == filename,
                    'GitHub confirmation required for a new version')
            asset = (repo / filename, meta['SHA256'])
            require(arch not in pair or pair[arch] == asset, 'Published suites disagree')
            pair[arch] = asset
    return pair


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--repo', type=Path, default=Path('/srv/linzhuo/apt'))
    cli.add_argument('--mirror-root', type=Path, default=Path('/srv/linzhuo'))
    cli.add_argument('--gnupghome', type=Path, required=True)
    cli.add_argument('--fingerprint', required=True)
    args = cli.parse_args()
    # Nginx must be able to traverse only the published directories and indexes.
    os.umask(0o022)
    version = linux_release_version(args.mirror_root)
    try:
        release = github_release(version)
    except (HTTPError, URLError, TimeoutError) as err:
        if isinstance(err, HTTPError) and err.code not in (403, 429) and err.code < 500:
            raise
        print('GitHub temporarily unavailable; verifying the previously signed version.', file=sys.stderr)
        pair = previously_signed_pair(args.repo, version, args.gnupghome, args.fingerprint)
    else:
        pair = release_pair(args.mirror_root, version, release)
    changed = publish(args.repo, version, pair, args.gnupghome, args.fingerprint)
    print(f'APT {version}: ' + ('published' if changed else 'already current'))


if __name__ == '__main__':
    try:
        main()
    except Exception as err:
        sys.exit(f'APT refresh failed: {type(err).__name__}: {err}')
