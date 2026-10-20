# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

S = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(S))
spec = importlib.util.spec_from_file_location('tenant_routes', S / '02_tenant_routes.py')
M = importlib.util.module_from_spec(spec)
spec.loader.exec_module(M)

class RoutesTest(unittest.TestCase):
    def setUp(self):
        self.plan = {'tenants': [{'siteId': 'site', 'providerIpBlockId': 'block'}]}
        self.block = {'siteId': 'site', 'status': 'Ready', 'prefix': '10.123.0.0', 'prefixLength': 24}

    def test_installs_provider_return_route(self):
        def guest(machine, args, **kwargs):
            if args[0] == 'sh':
                self.assertIn('Destination=10.123.0.0/24\nGateway=10.125.0.1', kwargs['input'])
                return ''
            return json.dumps([{'gateway': '10.125.0.1', 'dev': 'nico-vm-fabric'}])
        with patch.object(M, 'guest', side_effect=guest):
            M.configure('nico', self.plan, lambda *args: self.block)

    def test_rejects_management_default_route(self):
        with patch.object(M, 'guest', side_effect=['', '[{"gateway":"10.0.2.2","dev":"enp0s8"}]']):
            with self.assertRaisesRegex(RuntimeError, 'fabric gateway'):
                M.configure('nico', self.plan, lambda *args: self.block)

    def test_rejects_wrong_site_before_mutation(self):
        self.block['siteId'] = 'other'
        with patch.object(M, 'guest') as guest, self.assertRaisesRegex(RuntimeError, 'provider IP block'):
            M.configure('nico', self.plan, lambda *args: self.block)
        guest.assert_not_called()

if __name__ == '__main__':
    unittest.main()
