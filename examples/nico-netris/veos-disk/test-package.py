#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import hashlib
import os
from pathlib import Path
import runpy
import struct
import subprocess
import sys
import tempfile
import unittest

SCRIPT = (Path(__file__).parent / 'build/package.py').resolve()
package = runpy.run_path(str(SCRIPT))['package']


class VendorInputTests(unittest.TestCase):
    def test_missing_input_fails_with_actionable_warning(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / 'missing.qcow2'
            result = subprocess.run([sys.executable, str(SCRIPT)], cwd=directory,
                                    env={**os.environ, 'VEOS_SOURCE_DISK': str(source)},
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 1)
            self.assertIn('Checking user-supplied vEOS disk:', result.stdout)
            self.assertIn('WARNING: required vEOS disk is missing', result.stderr)
            self.assertIn(f'expected path: {source}', result.stderr)
            self.assertIn('PKR_VAR_source_disk=', result.stderr)
            self.assertFalse((Path(directory) / 'output').exists())

    def test_present_input_logs_digest_and_copies_unchanged(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / 'vendor.qcow'
            data = b'QFI\xfb' + struct.pack('>I', 3) + bytes(96) + b'payload'
            source.write_bytes(data)
            digest = hashlib.sha256(data).hexdigest()
            result = subprocess.run([sys.executable, str(SCRIPT)], cwd=directory,
                                    env={**os.environ, 'VEOS_SOURCE_DISK': str(source),
                                         'VEOS_SOURCE_SHA256': digest}, capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn('Found user-supplied vEOS disk:', result.stdout)
            self.assertIn(digest, result.stdout)
            self.assertEqual((Path(directory) / 'output/veos/veos.qcow2').read_bytes(), data)

    def test_invalid_inputs_preserve_previous_artifact(self):
        header = b'QFI\xfb' + struct.pack('>I', 3) + bytes(96)
        cases = (
            (b'', '', 'empty'),
            (b'<html>download denied</html>', '', 'QCOW2'),
            (header[:8] + struct.pack('>Q', 104) + header[16:], '', 'backing file'),
            (header[:72] + struct.pack('>Q', 4) + header[80:], '', 'external data'),
            (header, '0' * 64, 'checksum mismatch'),
        )
        for data, digest, message in cases:
            with self.subTest(message=message), tempfile.TemporaryDirectory() as directory:
                source, target = Path(directory) / 'input', Path(directory) / 'output.qcow2'
                source.write_bytes(data)
                target.write_bytes(b'previous artifact')
                with self.assertRaisesRegex(ValueError, message):
                    package(source, target, digest)
                self.assertEqual(target.read_bytes(), b'previous artifact')
                self.assertFalse(target.with_suffix('.partial').exists())


if __name__ == '__main__':
    unittest.main()
