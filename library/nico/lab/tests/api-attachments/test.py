#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Keep API discovery replies on the load balancer's return path."""
import json
from pathlib import Path
import subprocess
import unittest

NICO = Path(__file__).resolve().parents[3]


class APIAttachmentsTest(unittest.TestCase):
    def select(self, architecture, networks):
        source = (NICO / architecture / 'build/attach-nico.sh').read_text()
        start = source.index('select_api_attachments() {')
        end = source.index('\n}', start) + 2
        return subprocess.run(['sh', '-c', source[start:end] + '\nselect_api_attachments "$1"',
                               'test', json.dumps(networks)], capture_output=True, text=True)

    def test_api_retains_only_fabric(self):
        fabric = {'name': 'vm-fabric', 'interface': 'fabric', 'ips': ['10.120.0.176/24']}
        for architecture in ('lab', 'lab-arm64'):
            with self.subTest(architecture=architecture):
                result = self.select(architecture, [fabric, {'name': 'vm-admin'}, {'name': 'vm-oob'}])
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(json.loads(result.stdout), [fabric])

    def test_missing_or_duplicate_fabric_fails(self):
        for architecture in ('lab', 'lab-arm64'):
            for networks in ([], [{'name': 'vm-oob'}], [{'name': 'vm-fabric'}] * 2):
                with self.subTest(architecture=architecture, networks=networks):
                    result = self.select(architecture, networks)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn('expected one API fabric attachment', result.stderr)


if __name__ == '__main__':
    unittest.main()
