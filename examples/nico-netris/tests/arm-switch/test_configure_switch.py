# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('configure', Path(__file__).parent / 'build/configure-switch.py')
configure = importlib.util.module_from_spec(spec)
spec.loader.exec_module(configure)

class ManagementTests(unittest.TestCase):
    def test_networkd_can_read_management_file_under_private_umask(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'management.network'
            previous = os.umask(0o077)
            try:
                configure.write_management(path, '02:00:00:84:01:00', '192.168.50.91/24')
            finally:
                os.umask(previous)
            self.assertEqual(path.stat().st_mode & 0o777, 0o644)
            self.assertIn('Address=192.168.50.91/24', path.read_text())
            self.assertIn('DHCP=no', path.read_text())
