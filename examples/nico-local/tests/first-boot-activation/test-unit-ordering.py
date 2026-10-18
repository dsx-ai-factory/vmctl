# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check the installed readiness unit's boot transaction with systemd itself."""
import configparser
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

REPO = Path(__file__).resolve().parents[4]
UNIT = REPO / 'library/nico/lab/build/vm-nico-restore-ready.service'


def verify_transaction(unit_text):
    config = configparser.ConfigParser(interpolation=None, strict=False)
    config.read_string(unit_text)
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory)
        # Model the guest's actual cloud-init ordering; no services are started.
        units = {
            'default.target': '[Unit]\nWants=multi-user.target cloud-init.target\n',
            'multi-user.target': '[Unit]\nRequires=basic.target\nAfter=basic.target\n',
            'cloud-init.target': '[Unit]\nWants=cloud-final.service\nAfter=cloud-final.service\n',
            'cloud-final.service': '[Unit]\nAfter=multi-user.target\n[Service]\nType=oneshot\nExecStart=/bin/true\n',
        }
        for name in ('sysinit.target', 'basic.target', 'shutdown.target'):
            units[name] = '[Unit]\nDefaultDependencies=no\n'
        for dependency in config['Unit'].get('Wants', '').split():
            if dependency not in units:
                units[dependency] = '[Unit]\n[Service]\nType=oneshot\nExecStart=/bin/true\n'
        # Preserve every real ordering edge; replace only the guest executable.
        units[UNIT.name] = re.sub(r'^ExecStart=.*$', 'ExecStart=/bin/true', unit_text, flags=re.M)
        for name, contents in units.items():
            (root / name).write_text(contents)
        # Enabling a unit creates these dependency links; checking just the unit
        # file omits the implicit target ordering that caused the boot failure.
        for target in config['Install']['WantedBy'].split():
            wants = root / (target + '.wants')
            wants.mkdir()
            (wants / UNIT.name).symlink_to(root / UNIT.name)
        return subprocess.run(['systemd-analyze', 'verify', str(root / 'default.target')],
            env=dict(os.environ, SYSTEMD_UNIT_PATH=str(root), LC_ALL='C'),
            text=True, capture_output=True, timeout=10)


class BootOrdering(unittest.TestCase):
    def test_installed_restore_unit_has_runnable_boot_transaction(self):
        result = verify_transaction(UNIT.read_text())
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('ordering cycle', result.stderr.lower())

    def test_fixture_detects_original_multi_user_installation_cycle(self):
        old = re.sub(r'^WantedBy=.*$', 'WantedBy=multi-user.target', UNIT.read_text(), flags=re.M)
        result = verify_transaction(old)
        # systemd may return zero after deleting a wanted job to break a cycle.
        # That recovery is precisely the readiness omission we must reject.
        self.assertIn('ordering cycle', result.stderr.lower())
        self.assertIn(UNIT.name, result.stderr)
        self.assertIn('cloud-final.service', result.stderr)


if __name__ == '__main__':
    unittest.main()
