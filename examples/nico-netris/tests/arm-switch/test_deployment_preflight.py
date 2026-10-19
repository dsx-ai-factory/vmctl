# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('preflight', HERE / 'deployment-preflight.py')
preflight = importlib.util.module_from_spec(spec)
spec.loader.exec_module(preflight)

class MigrationTests(unittest.TestCase):
    def test_real_tor1_dry_run_cannot_replace_live_fabric(self):
        intent = json.loads((HERE / 'fixtures/tor1-new.json').read_text())
        errors = preflight.check(intent, 1)
        self.assertEqual(sum('NICo peer swp' in error for error in errors), 4)
        self.assertTrue(any('Routed NICo uplink' in error for error in errors))
        self.assertTrue(any('EVPN import' in error for error in errors))
        self.assertFalse(any('Inter-switch' in error for error in errors))

    def test_real_tor2_dry_run_has_no_storage_attachment(self):
        intent = json.loads((HERE / 'fixtures/tor2-new.json').read_text())
        errors = preflight.check(intent, 2)
        self.assertTrue(any('Storage port' in error for error in errors))
        self.assertTrue(any('Storage gateway' in error for error in errors))
        self.assertTrue(any('EVPN export' in error for error in errors))
