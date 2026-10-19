#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import pathlib
import shlex
import subprocess
import tempfile
import unittest

SERVICE = pathlib.Path(__file__).resolve().parents[2] / 'build/vm-dpu-mst.service'

class MSTOrdering(unittest.TestCase):
    def test_first_boot_creates_missing_mst_directory(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory) / 'mst'
            for line in SERVICE.read_text().splitlines():
                if line.startswith('ExecStartPre='):
                    subprocess.run(shlex.split(line.split('=', 1)[1].replace('/dev/mst', str(root))), check=True)
            self.assertTrue(root.is_dir())

    def test_remove_empty_fixture_before_vendor_mst(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            node = root / 'mt41692_pciconf0'
            node.touch()
            started = False
            for line in SERVICE.read_text().splitlines():
                if line.startswith('ExecStartPre='):
                    subprocess.run(shlex.split(line.split('=', 1)[1].replace('/dev/mst', directory)), check=True)
                if line.startswith('ExecStart='):
                    self.assertFalse(node.exists(), 'legacy fixture prevents mst from creating its character device')
                    started = True
            self.assertTrue(started)
            # Cleanup must preserve real device nodes and populated fixtures.
            for kind in ('symlink', 'populated'):
                if kind == 'symlink': node.symlink_to('/dev/null')
                else: node.write_text('legacy fixture data')
                for line in SERVICE.read_text().splitlines():
                    if line.startswith('ExecStartPre='):
                        subprocess.run(shlex.split(line.split('=', 1)[1].replace('/dev/mst', directory)), check=True)
                self.assertTrue(node.exists())
                node.unlink()

if __name__ == '__main__':
    unittest.main()
