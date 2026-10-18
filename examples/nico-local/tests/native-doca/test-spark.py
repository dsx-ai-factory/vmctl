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
            self.assertEqual(host['firmware'], str(EXAMPLE / 'host/build/output/host-firmware.fd'))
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
        config.read(EXAMPLE / 'dpu/build/00-vm-nico-pf.network')
        patterns = config['Match']['Name'].split()
        for name in ['en3f0pf0sf4', 'en3f1pf0sf17', 'hostpf0']:
            self.assertTrue(any(fnmatch.fnmatchcase(name, p) for p in patterns), name)
        self.assertEqual(config['Network']['DHCP'], 'no')
        self.assertEqual(config['Network']['LinkLocalAddressing'], 'no')

    def test_native_image_owns_vendor_startup(self):
        gate = (EXAMPLE / 'dpu/build/30-initial-config.conf').read_text()
        self.assertIn('ConditionPathExists=/run/nico-native-ovs-configured', gate)
        unit = (EXAMPLE / 'dpu/build/20-nico-doca.conf').read_text()
        self.assertIn('ExecStart=/usr/sbin/ovs-vswitchd ', unit)
        flavor = yaml.safe_load((EXAMPLE / 'flavors/doca-on-v1.yaml').read_text())
        self.assertEqual(flavor['spec']['ovs']['rawConfigScript'],
                         '#!/bin/bash\nset -euo pipefail\n/usr/local/libexec/nico-local-native-ovs\n')
        self.assertFalse(any('host-link' in f['path'] or 'backend' in f['path'] or 'proxy' in f['path']
                             for f in flavor['spec']['configFiles']))

if __name__ == '__main__':
    unittest.main()
