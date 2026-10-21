#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Keep the generated negative probe identical to the known rejected stream."""
import hashlib
import pathlib
import subprocess
import sys
import unittest


class NegativeBFBTest(unittest.TestCase):
    def test_marker_stream(self):
        stream = subprocess.run(
            [sys.executable, str(pathlib.Path(__file__).with_name('negative-bfb.py'))],
            check=True, capture_output=True, timeout=10).stdout
        self.assertEqual(len(stream), 80)
        self.assertEqual(hashlib.sha256(stream).hexdigest(),
                         'ba418045586b40da95d76f9b478c2690610330ee645b69b4197772e3aa9daada')


if __name__ == '__main__':
    unittest.main()
