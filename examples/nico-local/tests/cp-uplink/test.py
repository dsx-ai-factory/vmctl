# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

import yaml

EXAMPLE = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location('renderer', EXAMPLE / 'render-stack.py')
RENDERER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(RENDERER)
UPLINK = {'network': 'nico-local-dpf-fabric', 'mac': '52:54:00:30:00:fe'}


class ControlPlaneUplinkTest(unittest.TestCase):
    def check_topology(self, stack, count):
        tor = stack['vms']['nico-local-dpf-tor']
        expected = [
            {'network': f'nico-local-dpf-uplink-{number}{suffix}',
             'mac': f'52:54:00:30:00:{number + offset:02x}'}
            for suffix, offset in (('', 0), ('b', 16))
            for number in range(1, 17)
        ]
        self.assertEqual(tor['nics'], expected + [UPLINK])
        self.assertLessEqual(len(tor['nics']), tor.get('max_nic_slots', 8))
        self.assertLessEqual(tor.get('max_nic_slots', 8), 33)
        self.assertIn(UPLINK['network'],
                      [nic['network'] for nic in stack['vms']['nico-local-dpf-nico']['nics']])

    def test_base_topology(self):
        self.check_topology(yaml.safe_load((EXAMPLE / 'vm.yaml').read_text()), 2)

    def test_rendered_topologies(self):
        for count in range(2, 8):
            with self.subTest(count=count):
                self.check_topology(RENDERER.render(count), count)

    def test_fresh_deployment_inventory_limit_is_independent_of_switch_capacity(self):
        with self.assertRaisesRegex(ValueError, '2 through 7'):
            RENDERER.render(8)

    def run_boot(self, cp_name, nat_failure=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            net = root / 'net'
            net.mkdir()
            for number, suffix, offset in ((n, suffix, offset) for n in range(1, 17) for suffix, offset in (('', 0), ('b', 16))):
                interface = net / f'dpu{number}{suffix}'
                interface.mkdir()
                (interface / 'address').write_text(f'52:54:00:30:00:{number + offset:02x}\n')
            if cp_name:
                (net / cp_name).mkdir()
                (net / cp_name / 'address').write_text(UPLINK['mac'] + '\n')
            binary = root / 'bin'
            binary.mkdir()
            log = root / 'calls'
            for command in ('ip', 'systemctl', 'awk', 'install', 'vtysh', 'touch', 'rm', 'nico-local-cluster-nat'):
                script = binary / command
                script.write_text('#!/bin/sh\nset -eu\nprintf "%s %s\\n" "${0##*/}" "$*" >> "$CALLS"\n')
                if command == 'nico-local-cluster-nat' and nat_failure:
                    script.write_text('#!/bin/sh\nexit 1\n')
                script.chmod(0o755)
            helper = binary / 'vm-tor-configure-port'
            helper.write_text((EXAMPLE.parents[1] / 'library/network/tor/configure-port.sh').read_text())
            helper.chmod(0o755)
            boot = root / 'first-boot.sh'
            boot.write_text((EXAMPLE / 'fabric/build/first-boot.sh').read_text().replace(
                '/usr/local/libexec/nico-local-cluster-nat', str(binary / 'nico-local-cluster-nat')).replace(
                '/usr/local/libexec/vm-tor-configure-port', str(helper)))
            result = subprocess.run(['sh', str(boot)],
                                    env={**os.environ, 'PATH': f'{binary}:{os.environ["PATH"]}',
                                         'NICO_LOCAL_HOST_COUNT': '2', 'TMPDIR': directory,
                                         'VM_TOR_SYS_CLASS_NET': str(net), 'CALLS': str(log)},
                                    text=True, capture_output=True)
            return result, log.read_text() if log.exists() else ''

    def test_mac_discovery_survives_interface_names(self):
        for name in ('enp0s11', 'enp99s7', 'cp-uplink'):
            with self.subTest(name=name):
                result, calls = self.run_boot(name)
                self.assertEqual(result.returncode, 0, result.stderr)
                if name != 'cp-uplink':
                    self.assertIn(f'ip link set dev {name} name cp-uplink\n', calls)
                self.assertIn('ip link set dev cp-uplink mtu 1500 up\n', calls)
                self.assertIn('touch /run/nico-fabric-ready\n', calls)
                self.assertIn('ip link set dev dpu16b mtu 9216 up\n', calls)
                self.assertIn('awk -v count=16 ', calls)

    def test_nat_failure_prevents_readiness_and_frr_restart(self):
        result, calls = self.run_boot('cp-uplink', nat_failure=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn('touch /run/nico-fabric-ready', calls)
        self.assertNotIn('systemctl restart frr', calls)

    def test_missing_uplink_is_terminal(self):
        result, calls = self.run_boot(None)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stderr, 'ToR port is missing\n'
                         '  port: cp-uplink\n'
                         '  expected MAC: 52:54:00:30:00:fe\n'
                         '  hint: attach the configured port to the ToR VM\n')
        self.assertNotIn('touch /run/nico-fabric-ready', calls)
        self.assertIn('rm -f /run/nico-fabric-ready', calls)


if __name__ == '__main__':
    unittest.main()
