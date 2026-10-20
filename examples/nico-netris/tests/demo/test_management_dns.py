# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('management_dns', Path(__file__).resolve().parents[2] / 'configure-management-dns.py')
dns = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dns)


class ManagementDNSTests(unittest.TestCase):
    def test_management_listener_and_record_survive_repeated_setup(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc').mkdir()
            hosts = root / 'etc/hosts'
            original = '127.0.0.1 localhost\n192.0.2.5 unrelated.example\n'
            hosts.write_text(original)
            previous = os.umask(0o077)
            try:
                dns.configure(root)
            finally:
                os.umask(previous)
            dns.configure(root)
            configuration = root / 'etc/systemd/resolved.conf.d/60-netris-management.conf'
            self.assertEqual(configuration.stat().st_mode & 0o777, 0o644)
            self.assertEqual(configuration.parent.stat().st_mode & 0o777, 0o755)
            self.assertEqual(hosts.read_text(), original + '192.168.50.2 netris.nico-netris.test\n')
            self.assertEqual((root / 'etc/systemd/resolved.conf.d/60-netris-management.conf').read_text(),
                             '[Resolve]\nReadEtcHosts=yes\nDNSStubListenerExtra=192.168.50.2\n')

    def test_conflicting_hostname_is_not_silently_replaced(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc').mkdir()
            hosts = root / 'etc/hosts'
            original = '192.0.2.9 netris.nico-netris.test\n'
            hosts.write_text(original)
            with self.assertRaisesRegex(ValueError, '192.0.2.9'):
                dns.configure(root)
            self.assertEqual(hosts.read_text(), original)
            self.assertFalse((root / 'etc/systemd').exists())
