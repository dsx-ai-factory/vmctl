# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import configparser
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]

def load(name, file):
    spec = importlib.util.spec_from_file_location(name, ROOT / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module

bootstrap = load('arm_bootstrap', 'bootstrap-arm-switch.py')
installer = load('arm_installer', 'install-arm-agent.py')
enrollment = load('arm_enrollment', 'enroll-switches.py')
network = load('storage_network', 'nfs-storage/build/configure-network.py')
fabric = load('arm_fabric', 'tests/fabric-nfs/run.py')


class ArmIntegrationTests(unittest.TestCase):
    def test_port_mapping_matches_manifest(self):
        import yaml
        manifest = yaml.safe_load((ROOT / 'vm.yaml').read_text())
        for number in (1, 2):
            machine = manifest['vms'][f'nico-netris-demo-tor{number}']
            args = bootstrap.configure_args(f'nico-netris-tor{number}', f'192.168.50.{2+number}/24')
            ports = [args[i+1] for i, value in enumerate(args) if value == '--port']
            self.assertEqual(ports, [f'swp{i}={nic["mac"]}' for i, nic in enumerate(machine['nics'][1:], 1)])
            self.assertEqual(machine['arch'], 'aarch64')
            self.assertEqual(machine['accelerator'], 'kvm')

    def test_enrollment_preserves_auth_and_requires_identity(self):
        command = 'installer -- --hostname nico-netris-tor1 --auth test%credential'
        config = configparser.ConfigParser(interpolation=None)
        config.read_string(installer.configuration(command, 'tor1'))
        self.assertEqual(config['grpc']['auth_key'], 'test%credential')
        self.assertEqual(config['grpc']['tls_skip_verify'], 'no')
        with self.assertRaisesRegex(ValueError, 'identity'):
            installer.configuration(command, 'tor2')

    def test_native_frr_verifies_controller_change(self):
        with patch.object(enrollment, 'request', return_value={'platform': 'Cumulus', 'conductorVersion': '4.18'}), patch.object(enrollment, 'guest', return_value='applied') as guest:
            enrollment.verify_switches([('tor1', 1)], {1: {'asn': 4200000011, 'mgmtAddress': '192.168.50.3', 'nos': {'tag': 'cumulus_nvue'}}})
        self.assertIn('vm@192.168.50.3', guest.call_args.args[0])
        self.assertIn('sudo vtysh', guest.call_args.args[0])
        compile(guest.call_args.args[0], 'verification', 'exec')

    def test_storage_mtu_is_persistent(self):
        config = network.network('52:54:00:6e:01:01', '198.18.250.10/24', '198.18.250.1')
        parsed = configparser.ConfigParser()
        parsed.read_string(config)
        self.assertEqual(parsed['Link']['MTUBytes'], '9000')
        self.assertEqual(parsed['Network']['Address'], '198.18.250.10/24')
        with self.assertRaises(ValueError):
            network.network('52:54:00:6e:01:01', '198.18.250.10/24', '10.0.0.1')

    def test_arm_fabric_uses_tagged_trunk_and_untagged_access(self):
        for number, access, trunk in ((1, 'swp1', 'swp5'), (2, 'swp2', 'swp1')):
            commands = fabric.arm_commands(number)
            self.assertIn(['bridge', 'vlan', 'add', 'dev', access, 'vid', '4090', 'pvid', 'untagged'], commands)
            self.assertIn(['bridge', 'vlan', 'add', 'dev', trunk, 'vid', '4090'], commands)
            self.assertEqual(fabric.arm_commands(number, True)[-1], ['ip', 'link', 'del', 'br-qualify'])

    def test_fabric_bridge_name_fits_linux_interface_limit(self):
        for number in (1, 2):
            commands = fabric.arm_commands(number)
            bridge = commands[0][3]
            self.assertLessEqual(len(bridge.encode()), 15)
            self.assertEqual(fabric.arm_commands(number, True)[-1][3], bridge)

    def test_nfs_smoke_macs_do_not_collide_with_deployment(self):
        import yaml
        def macs(path):
            manifest = yaml.safe_load((ROOT / path).read_text())
            return {nic['mac'] for vm in manifest['vms'].values() for nic in vm.get('nics', [])}
        deployed = macs('vm.yaml')
        for path in ('tests/fabric-nfs/vm.yaml', 'tests/images/vm.yaml'):
            fixtures = macs(path)
            self.assertFalse(fixtures & deployed)
            for mac in fixtures:
                self.assertIn(mac, (ROOT / 'tests/images/run.sh').read_text())

    def test_enrollment_starts_inventory_before_async_reconciliation(self):
        import json
        import sys
        from types import SimpleNamespace
        response = json.dumps({'data': 'installer -- --hostname nico-netris-tor1 --auth test-key'})
        with patch.object(sys, 'argv', ['installer', '--switch', 'tor1', '--management', '192.168.50.3', '--loopback', '10.78.255.11']), \
             patch.object(installer.Path, 'read_text', return_value=response), \
             patch.object(installer.subprocess, 'run', return_value=SimpleNamespace(returncode=0)) as run:
            installer.main()
        script = run.call_args.kwargs['input']
        # Execute the guest program with filesystem and subprocess effects mocked.
        with patch.object(Path, 'write_text'), patch.object(Path, 'chmod'), \
             patch('os.umask'), patch('subprocess.run') as guest_run:
            exec(compile(script, 'guest-enrollment', 'exec'), {})
        calls = [call.args[0] for call in guest_run.call_args_list]
        self.assertEqual(calls[0], ['systemctl', 'enable', '--now', 'netris-arm-monitor.service', 'netris-arm-agent.timer'])
        self.assertEqual(calls[1], ['systemctl', 'restart', '--no-block', 'netris-arm-agent.service'])
