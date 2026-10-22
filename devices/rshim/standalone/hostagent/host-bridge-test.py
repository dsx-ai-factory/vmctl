#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import configparser
import importlib.util
import pathlib
import shutil
import subprocess
import tempfile
import unittest

import yaml

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location('host_bridge', HERE / 'host-bridge.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


@unittest.skipUnless(shutil.which('netplan'), 'requires the Linux Netplan generator')
class HostBridgeTest(unittest.TestCase):
    def test_dpf_mtu_update_preserves_uplink_membership_after_reboot(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary)
            netplan = root / 'etc/netplan'
            netplan.mkdir(parents=True)
            documents = {
                '50-runtime.yaml': {'network': {'version': 2, 'ethernets': {
                    'runtime': {'match': {'name': 'e*'}, 'dhcp4': True},
                }}},
                '90-host-bridge.yaml': module.configuration('enp0s4', '52:54:00:12:34:56'),
                # The released DPF agent addresses existing bridge members by
                # their real interface names when persisting the MTU.
                '99-br-dpu-interfaces-mtu.yaml': {'network': {'version': 2,
                    'ethernets': {'enp0s4': {'mtu': 1500}},
                    'bridges': {'br-dpu': {'mtu': 1500}},
                }},
            }
            for name, data in documents.items():
                path = netplan / name
                path.write_text(yaml.safe_dump(data))
                path.chmod(0o600)
            subprocess.run(['netplan', 'generate', '--root-dir', str(root)],
                           check=True, capture_output=True, text=True)
            # This is networkd's first matching file after a cold boot. The
            # old alias generated a later file, leaving this one MTU-only.
            config = configparser.ConfigParser()
            config.read(root / 'run/systemd/network/10-netplan-enp0s4.network')
            self.assertEqual(config.get('Network', 'Bridge', fallback=None), 'br-dpu')
            self.assertEqual(config.get('Link', 'MTUBytes'), '1500')
            self.assertNotEqual(config.get('Network', 'DHCP', fallback='no'), 'yes')
            self.assertEqual(config.get('Match', 'Name', fallback=None), 'enp0s4')


if __name__ == '__main__':
    unittest.main()
