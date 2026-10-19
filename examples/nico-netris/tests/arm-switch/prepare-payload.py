#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Assemble offline vm-build inputs on an ARM64 host.

Requires the pinned public Netris/FEX packages, a minimal x86 userspace archive,
and ARM Ubuntu dependency .debs. Never copies an enrolled guest or credentials.
Stage this payload with build-image.sh as described in images/arm-switch.md.
"""
import argparse
import hashlib
from pathlib import Path
import platform
import shutil
import subprocess
import tarfile
import tempfile

PINNED = {
    'agent': 'ece21957ba13e885743a146ff58fed4edac0161faa55223bb9c1ce3dc3c38ccc',
    'fex': '61c48ea8a775ac24b90cb21d0a8c49daee52231895f49970adb4813c8078da3f',
}


def digest(path):
    with path.open('rb') as source:
        return hashlib.file_digest(source, 'sha256').hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--agent', type=Path, required=True)
    parser.add_argument('--fex', type=Path, required=True)
    parser.add_argument('--rootfs', type=Path, required=True)
    parser.add_argument('--rootfs-sha256', required=True)
    parser.add_argument('--packages', type=Path, action='append', required=True,
                        help='Directory containing ARM/all dependency .debs; repeatable')
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    if platform.machine() != 'aarch64':
        parser.error('Run on ARM64 so the nv launcher is compiled natively')
    for key, expected in dict(PINNED, rootfs=args.rootfs_sha256).items():
        if digest(getattr(args, key)) != expected:
            parser.error('Checksum mismatch: ' + key)
    packages = sorted({p.resolve() for directory in args.packages for p in directory.glob('*.deb')})
    if not packages:
        parser.error('No dependency packages supplied')
    for package in packages:
        arch = subprocess.check_output(['dpkg-deb', '-f', str(package), 'Architecture'], text=True).strip()
        if arch not in ('arm64', 'all'):
            parser.error('Non-ARM dependency package: ' + str(package))
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
    (output / 'packages').mkdir()
    for package in packages:
        destination = output / 'packages' / package.name
        if destination.exists() and digest(destination) != digest(package):
            raise ValueError('Conflicting package filename: ' + package.name)
        shutil.copyfile(package, destination)
    shutil.copyfile(args.agent, output / 'agent.deb')
    subprocess.run(['cc', '-O2', '-Wall', '-Wextra', '-Werror',
                    str(Path(__file__).with_name('nv-launcher.c')), '-o', str(output / 'nv-launcher')], check=True)
    with tempfile.TemporaryDirectory(prefix='arm-switch-payload-') as directory:
        stage = Path(directory)
        subprocess.run(['dpkg-deb', '-x', str(args.fex), str(stage / 'fex')], check=True)
        subprocess.run(['dpkg-deb', '-x', str(args.agent), str(stage / 'agent')], check=True)
        root = stage / 'rootfs'
        root.mkdir()
        with tarfile.open(args.rootfs) as archive:
            archive.extractall(root, filter='data')
        with tarfile.open(output / 'runtime.tar', 'w') as archive:
            archive.add(stage / 'fex/usr', arcname='opt/netris/fex/usr')
            archive.add(root, arcname='opt/netris-x86-rootfs')
            archive.add(stage / 'agent/opt/netris/bin/vxpd-nvue', arcname='opt/netris/bin/vxpd-nvue')
    manifest = ''.join(digest(p) + '  ' + str(p.relative_to(output)) + '\n'
                       for p in sorted(output.rglob('*')) if p.is_file())
    (output / 'SHA256SUMS').write_text(manifest)
    print('Prepared offline payload: ' + str(output))


if __name__ == '__main__':
    main()
