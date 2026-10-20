#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Ask systemd to validate bootstrap ordering against cloud-init's boot contract."""
import configparser
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SERVICE = Path(__file__).resolve().parents[2] / 'netris-controller/build/netris-bootstrap.service'


def verify(service):
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory)
        # The installer is not run by verify; use an available executable so
        # this test checks the ordering graph without needing a built image.
        service = service.replace('/usr/local/libexec/netris/bootstrap.sh', '/bin/true')
        (root / 'netris-bootstrap.service').write_text(service)
        network = SERVICE.with_name('netris-network.service').read_text().replace(
            '/usr/local/libexec/netris/configure-network.sh', '/bin/true')
        (root / 'netris-network.service').write_text(network)
        for target in ('multi-user', 'cloud-init', 'network-online', 'sysinit', 'basic', 'shutdown'):
            (root / f'{target}.target').write_text('[Unit]\nDescription=Boot ordering fixture\n')
        (root / 'default.target').write_text('[Unit]\nDescription=Boot transaction\nWants=multi-user.target cloud-init.target\n')
        (root / 'cloud-final.service').write_text(
            '[Unit]\nDescription=Cloud-init final stage\nAfter=multi-user.target\n'
            '[Service]\nType=oneshot\nExecStart=/bin/true\nRemainAfterExit=yes\n')
        parser = configparser.ConfigParser(interpolation=None)
        parser.read_string(service)
        for target, unit in [('cloud-init.target', 'cloud-final.service'),
                             (parser['Install']['WantedBy'], 'netris-bootstrap.service'),
                             ('cloud-init.target', 'netris-network.service')]:
            wants = root / f'{target}.wants'
            wants.mkdir(exist_ok=True)
            (wants / unit).symlink_to(root / unit)
        environment = dict(os.environ, SYSTEMD_UNIT_PATH=str(root), SYSTEMD_LOG_LEVEL='warning')
        return subprocess.run(['systemd-analyze', 'verify', '--man=no',
                               str(root / 'default.target')],
                              env=environment, text=True, capture_output=True)


class OrderingTest(unittest.TestCase):
    def test_boot_graph_has_no_cycle(self):
        result = verify(SERVICE.read_text())
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('ordering cycle', result.stderr.lower(), result.stderr)

    def test_reproduces_original_multi_user_cycle(self):
        original = SERVICE.read_text().replace('WantedBy=cloud-init.target',
                                               'WantedBy=multi-user.target')
        result = verify(original)
        self.assertIn('ordering cycle', result.stderr.lower())


if __name__ == '__main__':
    unittest.main()
