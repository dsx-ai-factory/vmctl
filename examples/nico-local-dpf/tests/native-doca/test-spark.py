#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import configparser
import fnmatch
from pathlib import Path
import runpy
import unittest
import yaml

EXAMPLE = Path(__file__).resolve().parents[2]

class Spark(unittest.TestCase):
    def test_spark_hosts_use_example_firmware(self):
        stack = runpy.run_path(str(EXAMPLE / 'render-spark.py'))['render']()
        for n in range(1, 4):
            host = stack['vms'][f'nico-local-dpf-host-{n}']
            self.assertEqual(host['firmware'], str(EXAMPLE / 'host/output/host-firmware.fd'))
            self.assertEqual(host['cpu_model'], 'host')
            self.assertNotIn('machine_type', host)

    def test_native_authority_starts_before_host(self):
        stack = runpy.run_path(str(EXAMPLE / 'render-spark.py'))['render']()
        for n in range(1, 4):
            host = stack['vms'][f'nico-local-dpf-host-{n}']
            self.assertIn(f'nico-local-dpf-dpu-{n}', host['depends_on'])

    def test_direct_fabric_and_retained_bootstrap(self):
        stack = runpy.run_path(str(EXAMPLE / 'render-spark.py'))['render']()
        self.assertEqual(len(stack['vms']), 14)
        for n in range(1, 4):
            self.assertTrue(stack['devices'][f'mlx5nic-{n}']['build'].endswith('/cmd/mlx5-direct'))
            dpu = stack['vms'][f'nico-local-dpf-dpu-{n}']
            self.assertEqual((dpu['cpus'], dpu['memory_mib']), (8, 12288))
            self.assertNotIn('nic-server', dpu['devices'])
            self.assertEqual(len(dpu['nics']), 4)
            for key, suffix in [('nic-client', ''), ('nic-fabric-b', 'b')]:
                network = f'nico-local-dpf-uplink-{n}{suffix}'
                self.assertEqual(dpu['devices'][key]['network'], network)
                self.assertFalse(any(nic['network'] == network for nic in dpu['nics']))
        self.assertIn({'network': 'nico-local-dpf-fabric', 'mac': '52:54:00:30:00:fe'},
                      stack['vms']['nico-local-dpf-tor']['nics'])

    def test_native_sf_does_not_inherit_dhcp(self):
        config = configparser.ConfigParser()
        config.read(EXAMPLE / 'dpu/00-vm-nico-pf.network')
        patterns = config['Match']['Name'].split()
        for name in ['en3f0pf0sf4', 'en3f1pf0sf17', 'hostpf0']:
            self.assertTrue(any(fnmatch.fnmatchcase(name, p) for p in patterns), name)
        self.assertEqual(config['Network']['DHCP'], 'no')
        self.assertEqual(config['Network']['LinkLocalAddressing'], 'no')

    def test_mtu_has_encapsulation_headroom(self):
        values = yaml.safe_load((EXAMPLE / 'src/hbn-chart/values.yaml').read_text())
        mtu = values['labHardware']['uplinkMTU']
        self.assertGreaterEqual(mtu, 9000 + 50)
        self.assertLessEqual(mtu + 50, 9216)

    def test_flavor_gates_vendor_start_and_disables_backend(self):
        flavor = yaml.safe_load((EXAMPLE / 'flavors/doca-on-v4.yaml').read_text())
        files = {f['path']: f['raw'] for f in flavor['spec']['configFiles']}
        self.assertIn('/etc/nico-local-direct-device', files)
        self.assertIn('ConditionPathExists=!/etc/nico-local-direct-device', files['/etc/systemd/system/mlx5-backend.service.d/30-direct.conf'])
        self.assertIn('ConditionPathExists=/run/nico-native-ovs-configured', files['/etc/systemd/system/ovs-vswitchd.service.d/30-initial-config.conf'])

if __name__ == '__main__':
    unittest.main()
