#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import hashlib
from pathlib import Path
import runpy
import struct
import tempfile
import unittest

package = runpy.run_path(str(Path(__file__).resolve().parents[2] / 'sonic-disk/build/package.py'))['package']


class PackageTests(unittest.TestCase):
    def test_checksum_mismatch_preserves_previous_artifact(self):
        with tempfile.TemporaryDirectory() as directory:
            source, target = Path(directory) / 'source', Path(directory) / 'target'
            source.write_bytes(b'QFI\xfb' + struct.pack('>I', 3) + bytes(64) + b'payload')
            target.write_bytes(b'previous artifact')
            with self.assertRaisesRegex(ValueError, 'checksum mismatch'):
                package(source, '0' * 64, target)
            self.assertEqual(target.read_bytes(), b'previous artifact')
            self.assertFalse(target.with_suffix('.partial').exists())

    def test_backing_reference_rejected_even_with_matching_digest(self):
        with tempfile.TemporaryDirectory() as directory:
            source, target = Path(directory) / 'source', Path(directory) / 'target'
            data = b'QFI\xfb' + struct.pack('>IQI', 3, 72, 6) + bytes(52) + b'parent'
            source.write_bytes(data)
            with self.assertRaisesRegex(ValueError, 'backing file'):
                package(source, hashlib.sha256(data).hexdigest(), target)
            self.assertFalse(target.exists())

    def test_verified_copy_preserves_bytes(self):
        with tempfile.TemporaryDirectory() as directory:
            source, target = Path(directory) / 'source', Path(directory) / 'target'
            data = b'QFI\xfb' + struct.pack('>I', 3) + bytes(64) + b'payload'
            source.write_bytes(data)
            package(source, hashlib.sha256(data).hexdigest(), target)
            self.assertEqual(target.read_bytes(), data)


if __name__ == '__main__':
    unittest.main()
