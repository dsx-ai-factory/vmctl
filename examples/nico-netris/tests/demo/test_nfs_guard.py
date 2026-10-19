# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / 'images/run.sh'


class NFSOwnershipTests(unittest.TestCase):
    def check_refusal(self, validate_code):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            scripts = {
                'readlink': '#!/bin/sh\necho /test/vm\n',
                'systemctl': '#!/bin/sh\necho 42\n',
                'cmp': '#!/bin/sh\nexit 0\n',
                'vm': '#!/bin/sh\nprintf "%s\\n" "$*" >> "$CALLS"\n'
                      'case "$*" in *validate*) exit "$VALIDATE_CODE";; *ps) printf "NAME STATE\\nexisting running\\n";; esac\n',
            }
            for name, content in scripts.items():
                path = root / name
                path.write_text(content)
                path.chmod(0o755)
            calls = root / 'calls'
            result = subprocess.run(['bash', str(SCRIPT)], capture_output=True, text=True,
                env=dict(os.environ, PATH=str(root) + ':' + os.environ['PATH'],
                         CALLS=str(calls), VALIDATE_CODE=str(validate_code)))
            self.assertNotEqual(result.returncode, 0)
            commands = calls.read_text().splitlines()
            self.assertFalse(any('down' in line or 'up ' in line for line in commands))
            return result

    def test_existing_vms_are_not_adopted_or_removed(self):
        self.assertIn('Refusing to adopt', self.check_refusal(0).stderr)

    def test_validation_failure_does_not_trigger_cleanup(self):
        self.check_refusal(2)


spec = importlib.util.spec_from_file_location('nfs_configure', Path(__file__).resolve().parents[2] / 'nfs-storage/build/configure.py')
nfs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(nfs)

class OpenExportTests(unittest.TestCase):
    def test_vpc_isolation_can_use_unrestricted_exports_with_root_squash(self):
        self.assertEqual(nfs.export_clients(['*']), '*(rw,sync,root_squash,no_subtree_check)')
        self.assertEqual(nfs.export_clients(['0.0.0.0/0']), '0.0.0.0/0(rw,sync,root_squash,no_subtree_check)')
    def test_invalid_client_is_rejected(self):
        with self.assertRaises(ValueError):
            nfs.export_clients(['0.0.0.0/33'])
    def test_explicit_cidr_remains_supported(self):
        self.assertEqual(nfs.export_clients(['10.123.0.16/29']), '10.123.0.16/29(rw,sync,root_squash,no_subtree_check)')
