#!/usr/bin/env python3
"""Prepare one signed release artifact and copy its exact bytes to the catalog."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


def run(*args):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE).stdout


def verify(path, public_key):
    with tempfile.TemporaryDirectory() as tmp:
        signature = Path(tmp) / 'signature'
        signature.write_bytes(base64.b64decode(Path(str(path) + '.sig').read_bytes(), validate=False))
        run('openssl', 'pkeyutl', '-verify', '-pubin', '-inkey', str(public_key),
            '-rawin', '-in', str(path), '-sigfile', str(signature))


def validate_version(version):
    if not re.fullmatch(r'ce-v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)', version):
        raise ValueError('expected a stable community ce-vMAJOR.MINOR.PATCH version')


def immutable_copy(source, destination):
    body = source.read_bytes()
    if destination.exists() and destination.read_bytes() != body:
        raise ValueError(f'published file is immutable: {destination}')
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_bytes(body)


def prepare(args):
    root = Path(args.assets)
    manifest = root / 'release-manifest.json'
    data = json.loads(manifest.read_bytes())
    validate_version(data['version'])
    if data['version'] != args.version:
        raise ValueError('manifest version does not match release')
    if run('openssl', 'pkey', '-in', args.key, '-pubout') != Path(args.public_key).read_bytes():
        raise ValueError('signing key does not match the public key bundled in the platform')
    latest = {
        'schemaVersion': 1, 'version': args.version, 'publishedAt': args.published_at,
        'manifest': f'releases/{args.version}/manifest.json',
        'manifestSha256': hashlib.sha256(manifest.read_bytes()).hexdigest(),
        'releaseUrl': f'https://github.com/{args.repository}/releases/tag/{args.version}',
    }
    (root / 'latest.json').write_text(json.dumps(latest, indent=2) + '\n')
    for path in (manifest, root / 'latest.json'):
        signature = run('openssl', 'pkeyutl', '-sign', '-inkey', args.key, '-rawin', '-in', str(path))
        Path(str(path) + '.sig').write_bytes(base64.b64encode(signature) + b'\n')
        verify(path, args.public_key)


def sync(args):
    root, assets = Path(args.root), Path(args.assets)
    validate_version(args.version)
    manifest, latest = assets / 'release-manifest.json', assets / 'latest.json'
    verify(manifest, args.public_key)
    verify(latest, args.public_key)
    index = json.loads(latest.read_bytes())
    if index.get('schemaVersion') != 1 or index.get('version') != args.version:
        raise ValueError('signed index does not match release version')
    if json.loads(manifest.read_bytes()).get('version') != args.version:
        raise ValueError('manifest version mismatch')
    if index.get('manifest') != f'releases/{args.version}/manifest.json':
        raise ValueError('unexpected manifest path')
    if index.get('manifestSha256') != hashlib.sha256(manifest.read_bytes()).hexdigest():
        raise ValueError('release manifest and signed index SHA256 differ')
    destination = root / index['manifest']
    immutable_copy(manifest, destination)
    immutable_copy(Path(str(manifest) + '.sig'), Path(str(destination) + '.sig'))
    if args.latest_tag != args.version:
        print(f'Historical manifest retained; GitHub latest is {args.latest_tag}, latest.json unchanged')
        return
    # Both files enter one Git commit. Readers reject a mismatched pair during
    # raw CDN propagation and retain their previously verified cache.
    (root / 'latest.json').write_bytes(latest.read_bytes())
    (root / 'latest.json.sig').write_bytes(Path(str(latest) + '.sig').read_bytes())
    if destination.read_bytes() != manifest.read_bytes():
        raise ValueError('catalog bytes differ from GitHub Release manifest')
    print(f'Catalog latest matches GitHub Release {args.version}')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='command', required=True)
    for name in ('prepare', 'sync'):
        command = commands.add_parser(name)
        command.add_argument('--version', required=True)
        command.add_argument('--assets', required=True)
        command.add_argument('--public-key', required=True)
        if name == 'prepare':
            command.add_argument('--key', required=True)
            command.add_argument('--published-at', required=True)
            command.add_argument('--repository', default='oneprolabs/hypercdr')
        else:
            command.add_argument('--root', required=True)
            command.add_argument('--latest-tag', required=True)
    args = parser.parse_args()
    (prepare if args.command == 'prepare' else sync)(args)


if __name__ == '__main__':
    main()
