# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Regression coverage for image-owned network setup before K3s starts."""
from pathlib import Path
import subprocess
import tempfile
import unittest
import yaml

BUILD = Path(__file__).parent / 'build'

class NetworkStartupTests(unittest.TestCase):
    def test_network_is_installed_before_kubernetes_can_start(self):
        service = (BUILD / 'netris-bootstrap.service').read_text()
        self.assertIn('Requires=netris-network.service', service)
        self.assertIn('cloud-final.service netris-network.service', service)
        recipe = (BUILD / 'Image.pkr.hcl').read_text()
        self.assertIn('k3s.service.d/60-netris-network.conf', recipe)
        self.assertIn('Requires=netris-network.service', recipe)
        # Execute the real setup script against a temporary filesystem; external
        # network commands are stubbed so no host networking is changed.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            script = (BUILD / 'configure-network.sh').read_text().replace('/etc/', f'{root}/etc/')
            script = script.replace('netplan generate', ':').replace('netplan apply', ':')
            script = script.replace('ip -br address', ':').replace('ip route', ':')
            script = script.replace('python3 /usr/local/libexec/netris/configure-management-dns.py', ':')
            subprocess.run(['bash', '-c', script], check=True)
            net = yaml.safe_load((root/'etc/netplan/60-netris-offline.yaml').read_text())
            nic = net['network']['ethernets']['enp1s0']
            self.assertFalse(nic['dhcp4'])
            self.assertEqual(nic['addresses'], ['192.168.50.2/24'])
            k3s = yaml.safe_load((root/'etc/rancher/k3s/config.yaml.d/60-netris-network.yaml').read_text())
            self.assertEqual(k3s['node-ip'], '192.168.50.2')
            self.assertEqual(k3s['advertise-address'], '192.168.50.2')
            self.assertEqual(k3s['flannel-iface'], 'enp1s0')

    def test_runner_does_not_restart_bootstrap(self):
        script = (BUILD.parents[1]/'tests/netris-offline/controller-network.sh').read_text()
        self.assertNotIn('systemctl restart', script)
        self.assertNotIn('netplan apply', script)
        self.assertIn('is-active --quiet netris-network.service', script)

    def test_retry_preserves_previous_install_log(self):
        script = (BUILD/'bootstrap.sh').read_text()
        start = script.index('attempt_log=')
        end = script.index('if ! timeout', start)
        setup = script[start:end]
        with tempfile.TemporaryDirectory() as directory:
            for message in ('first failure', 'second failure'):
                subprocess.run(['bash', '-c', 'set -eu; umask 077; state="$1"; '+setup+'printf "%s" "$2" > "$attempt_log"', 'test', directory, message], check=True)
            logs = list(Path(directory).glob('install.*.log'))
            self.assertEqual({p.read_text() for p in logs}, {'first failure', 'second failure'})
            self.assertTrue(all(p.stat().st_mode & 0o777 == 0o600 for p in logs))
            self.assertEqual((Path(directory)/'install.log').read_text(), 'second failure')
