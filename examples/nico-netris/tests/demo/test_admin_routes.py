# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

scripts = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(scripts))
spec = importlib.util.spec_from_file_location('admin_routes', scripts / '02_admin_routes.py')
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class AdminRoutesTests(unittest.TestCase):
    def guest(self, machine, args):
        if 'pods' in args:
            return json.dumps({'items': [{'metadata': {'name': 'hbn-' + str(i)},
                'spec': {'nodeName': 'dpu-' + str(i)},
                'status': {'containerStatuses': [{'name': 'doca-hbn', 'ready': True}]}}
                for i in (1, 2)]})
        if 'exec' in args:
            host = '192.168.49.6' if 'hbn-1' in args else '192.168.49.5'
            return (f'vrf vpc_1\n vni 100\n ip route {host}/32 vlan10\nexit-vrf\n'
                    'router bgp 65000 vrf vpc_1\n  route-target export 4266030000:50400\n'
                    '  route-target import 4266030000:50100\nexit\n')
        if args[0] == 'sh':
            self.writes.append(args[2])
            return ''
        if args[0] == 'ip':
            return json.dumps([{'gateway': '10.125.0.1', 'dev': self.device}])
        raise AssertionError(args)

    def setUp(self):
        self.writes = []
        self.device = 'nico-vm-fabric'

    def test_discovers_addresses_and_installs_more_specific_fabric_routes(self):
        with patch.object(m, 'guest', side_effect=self.guest):
            m.configure('nico')
        self.assertEqual(len(self.writes), 1)
        for suffix in (5, 6):
            self.assertIn(f'Destination=192.168.49.{suffix}/32\nGateway=10.125.0.1', self.writes[0])
        self.assertNotIn('Destination=192.168.49.0/24', self.writes[0])
        self.assertIn('networkctl reconfigure nico-vm-fabric', self.writes[0])

    def test_connected_admin_path_is_not_reported_as_success(self):
        self.device = 'nico-vm-admin'
        with patch.object(m, 'guest', side_effect=self.guest), self.assertRaisesRegex(RuntimeError, 'return route'):
            m.configure('nico')

    def test_missing_hbn_prevents_mutation(self):
        with patch.object(m, 'guest', return_value='{"items": []}') as guest:
            with self.assertRaisesRegex(RuntimeError, 'both DPUs'):
                m.configure('nico')
        guest.assert_called_once()
