# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(SCRIPTS))


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('.', '_'), SCRIPTS / name)
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


storage = load('storage_guest.py')
inventory = load('01_register_storage.py')
prepare = load('02_prepare_storage.py')


class NumberedScriptTests(unittest.TestCase):
    def volume(self, disk, signatures='', label='nico-netris-nfs'):
        calls = []
        def run(args):
            calls.append(args)
            if args[0] == 'lsblk':
                return json.dumps({'blockdevices': [dict(type='disk', size=34359738368, **disk)]})
            if args[0] == 'wipefs':
                return signatures
            if args[0] == 'blkid':
                return label if args[2] == 'LABEL' else 'volume-uuid'
            return ''
        return calls, run

    def test_blank_disk_formatted_once(self):
        calls, run = self.volume({'fstype': None, 'mountpoints': [None]})
        with patch.object(storage, 'run', run):
            self.assertEqual(storage.prepare_volume(), 'volume-uuid')
        self.assertEqual([c for c in calls if c[0] == 'mkfs.ext4'],
                         [['mkfs.ext4', '-L', 'nico-netris-nfs', '/dev/vdb']])

    def test_owned_ext4_reused_without_format(self):
        calls, run = self.volume({'fstype': 'ext4', 'mountpoints': ['/srv/nfs/vpc']})
        with patch.object(storage, 'run', run):
            self.assertEqual(storage.prepare_volume(), 'volume-uuid')
        self.assertFalse(any(c[0] in ('wipefs', 'mkfs.ext4') for c in calls))

    def test_unsafe_disks_never_formatted(self):
        for disk, signatures, label in [
                ({'fstype': None}, 'old signature', ''),
                ({'fstype': None, 'mountpoints': ['/other']}, '', ''),
                ({'fstype': 'xfs'}, '', ''),
                ({'fstype': 'ext4'}, '', 'unrelated'),
                ({'fstype': 'ext4', 'mountpoints': ['/other']}, '', 'nico-netris-nfs'),
                ({'children': [{'name': 'vdb1'}]}, '', '')]:
            with self.subTest(disk=disk):
                calls, run = self.volume(disk, signatures, label)
                with patch.object(storage, 'run', run), self.assertRaises(RuntimeError):
                    storage.prepare_volume()
                self.assertFalse(any(c[0] == 'mkfs.ext4' for c in calls))

    def test_template_collision_precedes_server_creation(self):
        writes = []
        def api(method, path, payload=None):
            if method != 'GET':
                writes.append((path, payload))
                return None
            return {'/api/v2/sites': [{'name': 'nico-netris-lab', 'id': 1}],
                    '/api/v2/ports': [{'id': 18, 'ifName': 'swp2',
                                      'switch': {'name': 'nico-netris-tor2'}}],
                    '/api/v2/hw': [],
                    '/api/v2/server-cluster-template': [{'name': inventory.TEMPLATE}]}[path]
        with self.assertRaisesRegex(RuntimeError, 'template already exists'):
            inventory.register(api)
        self.assertEqual(writes, [])

    def test_resume_reuses_only_matching_owned_inventory(self):
        writes = []
        server = {'id': 3, 'name': inventory.NAME, 'type': 'server',
                  'site': {'id': 1}, 'tags': [inventory.OWNER]}
        template = {'id': 1, 'name': inventory.TEMPLATE, 'vnets': [
            {'postfix': 'storage', 'type': 'l2vpn', 'vlan': 'untagged', 'vlanID': 'auto',
             'serverNics': ['eth1'], 'ipv4Gateway': '198.18.250.1/24', 'ipv4DhcpEnabled': False}]}
        def api(method, path, payload=None):
            if method != 'GET':
                writes.append((path, payload))
                return None
            return {'/api/v2/sites': [{'name': 'nico-netris-lab', 'id': 1}],
                    '/api/v2/ports': [{'id': 18, 'ifName': 'swp2', 'switch': {'name': 'nico-netris-tor2'}},
                                     {'id': 20, 'port': 'eth1', 'switch': {'id': 3}}],
                    '/api/v2/hw': [server], '/api/v2/server-cluster-template': [template],
                    '/api/v2/server-cluster-template/1': template,
                    '/api/v2/link': [{'local': {'id': 20}, 'remote': {'id': 18}}]}[path]
        self.assertEqual(inventory.register(api, resume=True)['server'], 3)
        self.assertFalse(writes)
        server['tags'] = []
        with self.assertRaisesRegex(RuntimeError, 'ownership'):
            inventory.register(api, resume=True)
        self.assertFalse(writes)

    def test_dpu_cache_discovers_public_init_images_and_sandbox(self):
        cache = load('00_dpu_image_cache.py')
        self.assertEqual(cache.references([{'spec': {
            'containers': [{'image': '192.168.50.250:32000/nico/agent:v1'}],
            'initContainers': [{'image': 'ghcr.io/example/init:v2'}]}}]),
            ['ghcr.io/example/init:v2', 'registry.k8s.io/pause:3.10.1'])
        compile(cache.mirror_payload(), '<mirrors>', 'exec')

    def test_fabric_waits_for_nico_to_write_bgp_after_hbn_ready(self):
        boot = load('02_boot_fabric.py')
        pods = [{'metadata': {'name': f'carbide-dpf-cluster-doca-hbn-{i}'},
                 'spec': {'nodeName': f'node-02-00-00-0{i}-00-04-device'},
                 'status': {'containerStatuses': [{'name': 'doca-hbn', 'ready': True}]}}
                for i in (1, 2)]
        queries = []
        def guest(machine, command, **kwargs):
            if 'pods' in command:
                return json.dumps({'items': pods})
            if 'exec' in command:
                queries.append(command)
                return '' if len(queries) == 1 else 'router bgp 4268060405\n'
            if command[0] == 'python3':
                return ''
            if 'show bgp ipv4 unicast summary json' in command:
                return json.dumps({'peers': {f'swp{i}': {'state': 'Established'} for i in range(1, 5)}})
            return ('router bgp 4200000111\nvrf Vrf_1\n vni 4\n'
                    'route-target import 4266030000:50400\nroute-target export 4266030000:50100\n')
        with patch.object(boot, 'guest', side_effect=guest), patch.object(boot, 'check_client'), \
             patch.object(boot.time, 'sleep') as sleep, patch.object(sys, 'argv', ['02_boot_fabric.py']):
            boot.main()
        self.assertEqual(len(queries), 3)
        sleep.assert_called_once_with(10)

    def test_payload_compiles_and_all_cli_help_is_offline(self):
        compile(prepare.payload(), '<storage guest>', 'exec')
        for script in sorted(SCRIPTS.glob('[0-9]*.py')):
            result = subprocess.run([sys.executable, str(script), '--help'],
                                    capture_output=True, text=True, check=True)
            self.assertIn('usage:', result.stdout)


if __name__ == '__main__':
    unittest.main()
