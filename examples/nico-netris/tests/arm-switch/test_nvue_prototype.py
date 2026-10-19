#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""CLI regression: unchanged NVUE intent must not trigger a real agent apply."""
import contextlib
import io
import json
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent


class DiffTests(unittest.TestCase):
    def invoke(self, candidate, applied, args=None, patch_document=None):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'candidate.json').write_text(json.dumps(candidate))
            (root / 'applied.json').write_text(json.dumps(applied))
            if patch_document is not None:
                (root / 'patch.yaml').write_text(json.dumps(patch_document))
            real_path = Path

            def redirect(value):
                value = str(value)
                if value == '/test-patch.yaml':
                    return root / 'patch.yaml'
                if value == '/var/lib/vm-netris-switch':
                    return root
                if value == '/var/log/netris-nv-probe.jsonl':
                    return root / 'calls.jsonl'
                return real_path(value)

            output = io.StringIO()
            with patch('pathlib.Path', side_effect=redirect), \
                    patch('sys.argv', ['nv'] + (args or ['config', 'diff', '-o', 'json'])), \
                    contextlib.redirect_stdout(output):
                runpy.run_path(str(HERE / 'build/nvue-prototype.py'), run_name='__main__')
            if patch_document is not None:
                return (root / 'generated.json').read_text()
            return output.getvalue()

    def test_system_build_is_a_string_for_agent_inventory(self):
        system = json.loads(self.invoke([], [], ['show', 'system', '-o', 'json']))
        self.assertIsInstance(system['build'], str)

    def test_system_declares_parseable_compatibility_version(self):
        system = json.loads(self.invoke([], [], ['show', 'system', '-o', 'json']))
        self.assertRegex(system['build'], r'Cumulus Linux 5\.12\.0')
        self.assertIn('Ubuntu', system['product-name'])

    def test_agent_snippet_patch_preserves_base_and_adds_tenant_policy(self):
        base = [{'set': {'vrf': {'Vrf_3': {'evpn': {'vni': {'3': {}}}}}}}]
        patch_doc = [{'set': {'vrf': {'Vrf_3': {'router': {'bgp': {'route-import': {'from-evpn': {'route-target': {'4266030000:3': {}}}}}}}}}}]
        result = json.loads(self.invoke(base, [], ['config', 'patch', '/test-patch.yaml'], patch_doc))
        vrf = result[0]['set']['vrf']['Vrf_3']
        self.assertIn('3', vrf['evpn']['vni'])
        self.assertIn('4266030000:3', vrf['router']['bgp']['route-import']['from-evpn']['route-target'])

    def test_equal_intent_has_no_output(self):
        intent = [{'set': {'interface': {'swp1': {'link': {'state': {'up': {}}}}}}}]
        self.assertEqual(self.invoke(intent, intent), '')

    def test_changed_intent_is_reported(self):
        candidate = [{'set': {'bridge': {'domain': {'br_default': {'vlan': {'381': {}}}}}}}]
        applied = [{'set': {}}]
        self.assertEqual(json.loads(self.invoke(candidate, applied)), candidate)


if __name__ == '__main__':
    unittest.main()
