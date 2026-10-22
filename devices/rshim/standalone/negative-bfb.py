#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Generate CRC-valid marker records for the DMS rejection probe, not firmware."""
import struct
import sys
import zlib


def records():
    result = bytearray()
    for image_id, following, payload in [(62, 1, b'kernel-marker'), (63, 0, b'initramfs')]:
        padded = payload + bytes(-len(payload) % 8)
        header = 0x13026642 | 1 << 32 | 2 << 36 | 3 << 52 | image_id << 56
        result += struct.pack('<QQQ', header, len(payload) | zlib.crc32(padded) << 32,
                              following << 63) + padded
    return bytes(result)


if __name__ == '__main__':
    sys.stdout.buffer.write(records())
