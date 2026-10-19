#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Validate user-supplied vEOS media before publishing a disk artifact."""
import hashlib
import os
from pathlib import Path
import re
import struct
import sys


def package(source, target, expected=''):
    source = source.resolve()
    print(f'Checking user-supplied vEOS disk: {source}', flush=True)
    if not source.is_file():
        raise ValueError(
            f'WARNING: required vEOS disk is missing or is not a regular file.\n'
            f'  expected path: {source}\n'
            '  hint: Download vEOS-lab from Arista and place the disk here, or pass '
            'PKR_VAR_source_disk=/absolute/path/to/the/download with build-image.sh. '
            'Vendor media is not downloaded automatically; inputs/ is ignored by Git.')
    if source.stat().st_size == 0:
        raise ValueError(f'vEOS disk is empty: {source}')
    print(f'Found user-supplied vEOS disk: {source}', flush=True)
    if expected and not re.fullmatch(r'[0-9a-f]{64}', expected):
        raise ValueError('expected checksum must be a lowercase SHA256 digest')
    if source == target.resolve():
        raise ValueError('source disk and output artifact must be different files')
    target.parent.mkdir(parents=True, exist_ok=True)
    temporary = target.with_suffix('.partial')
    try:
        with source.open('rb') as src, temporary.open('wb') as dst:
            header = src.read(104)
            if len(header) < 72 or header[:4] != b'QFI\xfb':
                raise ValueError('vEOS input must be a QCOW2 disk, regardless of filename extension')
            version = struct.unpack('>I', header[4:8])[0]
            if version not in (2, 3):
                raise ValueError('unsupported QCOW2 version')
            if any(header[8:20]):
                raise ValueError('vEOS input must not reference a backing file')
            if version == 3:
                if len(header) < 104:
                    raise ValueError('truncated QCOW2 v3 header')
                if struct.unpack('>Q', header[72:80])[0] & 4:
                    raise ValueError('vEOS input must not reference an external data file')
            digest = hashlib.sha256(header)
            dst.write(header)
            while chunk := src.read(4 * 1024 * 1024):
                digest.update(chunk)
                dst.write(chunk)
        observed = digest.hexdigest()
        print(f'vEOS source SHA256: {observed}', flush=True)
        if expected and observed != expected:
            raise ValueError(f'vEOS checksum mismatch: expected {expected}, observed {observed}')
        temporary.replace(target)
        print(f'Packaged unchanged vEOS disk: {target}', flush=True)
    finally:
        temporary.unlink(missing_ok=True)


if __name__ == '__main__':
    try:
        package(Path(os.environ['VEOS_SOURCE_DISK']), Path('output/veos/veos.qcow2'),
                os.environ.get('VEOS_SOURCE_SHA256', ''))
    except (KeyError, OSError, ValueError) as error:
        print(f'Cannot package vEOS image: {error}', file=sys.stderr)
        sys.exit(1)
