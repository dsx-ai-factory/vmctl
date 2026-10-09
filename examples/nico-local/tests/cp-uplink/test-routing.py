# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location('uplink', EXAMPLE / 'configure-service-uplink.py')
UPLINK = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(UPLINK)


class ReturnRouteTest(unittest.TestCase):
    def test_route_follows_allocation_and_transit_inputs(self):
        configs = UPLINK.configuration({'NICO_LOCAL_TENANT_IP_PREFIX': '10.124.0.4',
                                        'NICO_LOCAL_VPC_PREFIX_LENGTH': '30',
                                        'NICO_LOCAL_SITE_IP_PREFIX': '10.124.0.0',
                                        'NICO_LOCAL_PROVISIONING_TRANSIT_CIDR': '10.123.0.0/30'})
        self.assertIn('Address=10.123.0.1/30', configs['tor'][2])
        self.assertIn('Address=10.123.0.2/30', configs['nico'][2])
        self.assertIn('[Route]\nDestination=10.124.0.4/30\nGateway=10.123.0.1\n', configs['nico'][2])

    def test_invalid_or_overlapping_transit(self):
        for cidr in ('10.123.0.0/30', '192.168.49.0/30', '192.168.50.0/30', '192.168.51.0/30',
                     '10.120.0.0/30', '10.125.0.0/24', 'garbage'):
            with self.subTest(cidr=cidr), self.assertRaises(ValueError):
                UPLINK.configuration({'NICO_LOCAL_PROVISIONING_TRANSIT_CIDR': cidr})

    def test_persistent_dropins_are_idempotent_and_reject_changed_routes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / 'bin'
            binary.mkdir()
            for command in ('ip', 'networkctl'):
                script = binary / command
                script.write_text('#!/bin/sh\nexit 0\n')
                script.chmod(0o755)
            network = root / 'network'
            network.mkdir()
            env = {**os.environ, 'PATH': f'{binary}:{os.environ["PATH"]}'}
            configs = UPLINK.configuration({})
            for role, values in configs.items():
                interface, filename, contents = values
                base = network / filename
                base.write_text('base network file\n')
                script = UPLINK.guest_script(*values).replace('/etc/systemd/network', str(network))
                for attempt in range(2):
                    result = subprocess.run(['sh', '-ec', script], env=env, capture_output=True, text=True)
                    self.assertEqual(result.returncode, 0, result.stderr)
                target = network / (filename + '.d') / '50-nico-provisioning.conf'
                self.assertEqual(target.read_text(), contents)
                self.assertEqual(base.read_text(), 'base network file\n')
                # Regenerating the CP base file on reboot retains the drop-in.
                base.write_text('regenerated base\n')
                self.assertEqual(target.read_text(), contents)
                changed = UPLINK.guest_script(interface, filename, contents.replace('10.125.0.', '10.126.0.'))
                changed = changed.replace('/etc/systemd/network', str(network))
                result = subprocess.run(['sh', '-ec', changed], env=env, capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(target.read_text(), contents)
                self.assertEqual(result.stderr, 'provisioning routing configuration has changed\n'
                                 f'  existing configuration: {target}\n'
                                 '  hint: plan migration of the retained transit and tenant routes before replacing this file\n')


if __name__ == '__main__':
    unittest.main()
