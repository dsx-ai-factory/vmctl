#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Verify and copy a standalone qcow2 in the vm image build workflow."""
import hashlib
import os
from pathlib import Path
import re
import struct
import sys


def package(source, expected, target):
    if not re.fullmatch(r'[0-9a-f]{64}', expected):
        raise ValueError('expected a lowercase SHA256 digest')
    target.parent.mkdir(parents=True, exist_ok=True)
    temporary = target.with_suffix('.partial')
    try:
        with source.open('rb') as src, temporary.open('wb') as dst:
            header = src.read(72)
            if len(header) != 72 or header[:4] != b'QFI\xfb':
                raise ValueError('source must be a qcow2 disk')
            if struct.unpack('>I', header[4:8])[0] not in (2, 3):
                raise ValueError('unsupported qcow2 version')
            if any(header[8:20]):
                raise ValueError('source disk must not depend on a backing file')
            digest = hashlib.sha256(header)
            dst.write(header)
            while chunk := src.read(4 * 1024 * 1024):
                digest.update(chunk)
                dst.write(chunk)
        if digest.hexdigest() != expected:
            raise ValueError(f'SONiC disk checksum mismatch: expected {expected}, observed {digest.hexdigest()}')
        temporary.replace(target)
    finally:
        temporary.unlink(missing_ok=True)


if __name__ == '__main__':
    try:
        package(Path(os.environ['SONIC_SOURCE_DISK']),
                os.environ['SONIC_SOURCE_SHA256'], Path('output/sonic/sonic.qcow2'))
    except (KeyError, OSError, ValueError) as error:
        print(f'Cannot package SONiC disk: {error}', file=sys.stderr)
        sys.exit(1)
