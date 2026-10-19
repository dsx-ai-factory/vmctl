# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""The deployment must contain the actual tenant path, not only controllers."""
from pathlib import Path
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]
PREFIX = 'nico-netris-demo-'


class TopologyTests(unittest.TestCase):
    def setUp(self):
        self.stack = yaml.safe_load((ROOT / 'vm.yaml').read_text())
        self.vms = self.stack['vms']

    def test_complete_inventory_and_references(self):
        roles = {'nico', 'netris', 'tor1', 'tor2', 'storage', 'storage-2'}
        roles.update(f'{role}-{n}' for n in (1, 2)
                     for role in ('host', 'dpu', 'host-bmc', 'dpu-bmc'))
        self.assertEqual(set(self.vms), {PREFIX + role for role in roles})
        self.assertFalse((ROOT / 'controllers.yaml').exists())
        for vm in self.vms.values():
            for target in vm.get('depends_on', []):
                self.assertIn(target, self.vms)
            for nic in vm.get('nics', []):
                self.assertIn(nic['network'], self.stack['networks'])
            for device in vm.get('devices', {}).values():
                self.assertIn(device['source'], self.stack['devices'])

    def test_hosts_share_native_nics_with_their_dpus(self):
        tor_links = [nic['network'] for nic in self.vms[PREFIX + 'tor1']['nics']]
        for n in (1, 2):
            host = self.vms[f'{PREFIX}host-{n}']
            dpu = self.vms[f'{PREFIX}dpu-{n}']
            self.assertEqual(host['nics'], [])  # No management bypass for NFS.
            self.assertFalse(host['allow_egress'])
            self.assertEqual(host['devices']['nic']['source'], f'mlx5nic-{n}')
            for port, link in [('nic-client', f'dpu{n}-a'), ('nic-fabric-b', f'dpu{n}-b')]:
                self.assertEqual(dpu['devices'][port]['source'], f'mlx5nic-{n}')
                self.assertEqual(dpu['devices'][port]['network'], link)
                self.assertIn(link, tor_links)
            for role in ('host', 'dpu'):
                bmc = self.vms[f'{PREFIX}{role}-bmc-{n}']
                self.assertEqual(bmc['power_target'], f'{PREFIX}{role}-{n}')
                self.assertEqual([nic['network'] for nic in bmc['nics']], ['oob'])

    def test_storage_path_and_persistence(self):
        storage = self.vms[PREFIX + 'storage']
        self.assertEqual([nic['network'] for nic in storage['nics']], ['storage'])
        self.assertFalse(storage['allow_egress'])
        self.assertEqual(storage['volumes'], [{'source': 'nfs-data'}])
        self.assertIn('nfs-data', self.stack['volumes'])
        self.assertEqual([nic['network'] for nic in self.vms[PREFIX + 'tor2']['nics']],
                         ['oob', 'tor-link', 'storage', 'storage-2'])
        second = self.vms[PREFIX + 'storage-2']
        self.assertEqual([nic['network'] for nic in second['nics']], ['storage-2'])
        self.assertEqual(second['volumes'], [{'source': 'nfs-data-2'}])
        self.assertIn('nfs-data-2', self.stack['volumes'])
        self.assertFalse(second['allow_egress'])
        self.assertNotEqual(second['nics'][0]['mac'], storage['nics'][0]['mac'])
        self.assertIn('tor-link', [nic['network'] for nic in self.vms[PREFIX + 'tor1']['nics']])


if __name__ == '__main__':
    unittest.main()
