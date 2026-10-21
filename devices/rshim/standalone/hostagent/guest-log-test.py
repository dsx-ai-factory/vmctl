#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import base64
import pathlib
import subprocess
import sys
import unittest


class GuestLogTest(unittest.TestCase):
    def run_writer(self, *arguments):
        return subprocess.run([sys.executable, str(pathlib.Path(__file__).with_name('guest-log.py')),
                               *arguments], capture_output=True)

    def test_real_bfup_arguments_are_carried_without_synthesized_status(self):
        for arguments in [('Linux up',), ('DPU is ready',), ('arbitrary', 'guest', 'message')]:
            result = self.run_writer(*arguments)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue(result.stdout.startswith(b'\x1b]777;vmctl-rshim;0;'))
            encoded = result.stdout.removeprefix(b'\x1b]777;vmctl-rshim;0;').removesuffix(b'\x07\n')
            self.assertEqual(base64.b64decode(encoded, validate=True), ' '.join(arguments).encode())

    def test_bad_or_missing_messages_fail_without_publishing_any_status(self):
        for arguments in [(), ('',), ('x' * 901,), ('line\nbreak',), ('\x1bcontrol',), ('non-ASCII \u2603',)]:
            result = self.run_writer(*arguments)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout, b'')
            self.assertIn(b'rshim-bfrshlog:', result.stderr)


if __name__ == '__main__':
    unittest.main()
