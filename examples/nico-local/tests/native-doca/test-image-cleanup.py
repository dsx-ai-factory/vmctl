#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Execute image cleanup in a private filesystem with mocked package/services."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]

class Cleanup(unittest.TestCase):
    def test_removes_software_payload_and_preserves_native_tools(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            retired = ['usr/local/bin/flint', 'usr/local/bin/nico-hardware-shim',
                       'usr/local/bin/mlx5-backend', 'usr/local/libexec/mlx5-backend-start',
                       'usr/local/libexec/mlx5-backend-network', 'usr/local/libexec/mlx5-ovsdb-prepare',
                       'etc/systemd/system/mlx5-backend.service', 'etc/systemd/system/mlx5-ovs.service',
                       'etc/systemd/system/mlx5-ovsdb.service', 'etc/systemd/system/nico-hardware-shim.service',
                       'etc/systemd/system/vm-nico-dpu-agent.service', 'etc/systemd/system/vm-nico-dhcp-server.service',
                       'usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf',
                       'usr/src/mlx5-packet-dma-1.0/source.c', 'opt/mlx5-ovs/bin/ovs-vswitchd',
                       'dev/mst/mt41692_pciconf0']
            retained = ['usr/bin/flint', 'usr/bin/mst', 'usr/sbin/ovs-vswitchd',
                        'etc/systemd/system/vm-dpu-mst.service']
            for name in retired + retained:
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text('original')
            bin_dir = root / 'bin'
            bin_dir.mkdir()
            for command in ['systemctl', 'dkms', 'apt-get']:
                path = bin_dir / command
                path.write_text('#!/bin/sh\nprintf "%s\\n" "${0##*/} $*" >> "$CALLS"\n')
                path.chmod(0o755)
            script = (EXAMPLE / 'dpu/build/remove-software-stack.sh').read_text()
            for prefix in ['/usr/', '/etc/', '/dev/', '/opt/']:
                script = script.replace(prefix, str(root) + prefix)
            calls = root / 'calls'
            env = dict(os.environ, PATH=str(bin_dir)+':'+os.environ['PATH'], CALLS=str(calls))
            result = subprocess.run(['bash', '-c', script], env=env, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            for name in retired:
                self.assertFalse((root / name).exists(), name)
            for name in retained:
                self.assertEqual((root / name).read_text(), 'original', name)
            log = calls.read_text().splitlines()
            self.assertTrue(log[0].startswith('systemctl disable --now '))
            self.assertIn('dkms remove -m mlx5-packet-dma -v 1.0 --all', log)
            self.assertEqual(log[-1], 'systemctl daemon-reload')
            # Package-manager errors must stop the image build, not be ignored.
            (bin_dir / 'dkms').write_text('#!/bin/sh\nexit 37\n')
            result = subprocess.run(['bash', '-c', script], env=env, text=True, capture_output=True)
            self.assertEqual(result.returncode, 37)

if __name__ == '__main__':
    unittest.main()
