#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Check staged source pins a usable Go release with canonical module manifests."""
from pathlib import Path
import runpy
import tempfile
import unittest

stage = runpy.run_path(str(Path(__file__).with_name('stage-go-source.py')))['stage']


class ToolchainPinTests(unittest.TestCase):
    def test_staged_build_selects_release(self):
        for directives, expected in (
            ('go 1.26.10\n', 'go1.26.10'),
            ('go 1.26.0\ntoolchain go1.26.10\n', 'go1.26.10'),
        ):
            with self.subTest(directives=directives), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp) / 'module'
                root.mkdir()
                (root / 'go.mod').write_text('module example.com/app\n' + directives)
                (root / 'main.go').write_text('package main\nfunc main() {}\n')
                destination = Path(tmp) / 'source'
                stage(root, destination, ['.'])
                self.assertEqual((destination / 'go-toolchain').read_text(), expected + '\n')
                self.assertEqual((destination / 'go.mod').read_bytes(), (root / 'go.mod').read_bytes())

    def test_unpinned_release_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / 'go.mod').write_text('module example.com/app\ngo 1.26\n')
            with self.assertRaises(ValueError):
                stage(root, root / 'source', ['.'])


if __name__ == '__main__':
    unittest.main()
