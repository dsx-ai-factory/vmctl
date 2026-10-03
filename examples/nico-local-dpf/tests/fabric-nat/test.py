#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import contextlib
import io
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

FABRIC = Path(__file__).resolve().parents[2] / 'fabric'
SPEC = importlib.util.spec_from_file_location('nat', FABRIC / 'nat.py')
NAT = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(NAT)


class NATTest(unittest.TestCase):
    def test_default_route_selection(self):
        self.assertEqual(NAT.uplink([
            {'dst': 'default', 'dev': 'ens9', 'metric': 100},
            {'dst': 'default', 'dev': 'ens8', 'metric': 50}]), 'ens8')
        for routes in ([], [{'dst': 'default', 'dev': 'cp-uplink'}],
                       [{'dst': 'default', 'dev': 'dpu1'}],
                       [{'dst': 'default', 'dev': 'ens8'}, {'dst': 'default', 'dev': 'ens9'}]):
            with self.subTest(routes=routes), self.assertRaises(ValueError):
                NAT.uplink(routes)

    def test_atomic_rules_cover_cluster_links_without_tenant_prefix(self):
        rules = NAT.rules('ens8')
        self.assertIn('iifname { "dpu*", "cp-uplink" } oifname "ens8" counter masquerade', rules)
        self.assertNotIn('saddr', rules)
        self.assertNotIn('flush ruleset', rules)
        self.assertIn('flush table ip nico_cluster_nat', rules)

    def test_validate_before_mutation_and_reapply_identically(self):
        with patch.object(NAT.subprocess, 'run') as run:
            run.return_value.stdout = json.dumps([{'dst': 'default', 'dev': 'ens8'}])
            NAT.configure()
            first = run.call_args_list[:]
            NAT.configure()
            self.assertEqual(first, run.call_args_list[len(first):])
            self.assertEqual(first[1].args[0], ['nft', '--check', '-f', '-'])
            self.assertEqual(first[-1].args[0], ['nft', '-f', '-'])
            self.assertEqual(first[1].kwargs['input'], first[-1].kwargs['input'])

    def test_invalid_rules_do_not_enable_forwarding_or_apply(self):
        with patch.object(NAT.subprocess, 'run') as run:
            run.side_effect = [subprocess.CompletedProcess([], 0, '[{"dst":"default","dev":"ens8"}]'),
                               subprocess.CalledProcessError(1, ['nft'])]
            with self.assertRaises(subprocess.CalledProcessError):
                NAT.configure()
            self.assertEqual(run.call_count, 2)

    def test_missing_default_diagnostic(self):
        output = io.StringIO()
        with patch.object(NAT, 'configure', side_effect=ValueError(
                'no IPv4 default route with an output interface')):
            with contextlib.redirect_stderr(output):
                self.assertEqual(NAT.main(), 1)
        self.assertEqual(output.getvalue(), 'cannot configure cluster NAT\n'
                         '  system error: no IPv4 default route with an output interface\n')

    def test_image_boot_installs_nat_before_readiness_and_default_advertisement(self):
        recipe = (FABRIC / 'Image.pkr.hcl').read_text()
        self.assertIn('source      = "nat.py"', recipe)
        self.assertIn('nftables python3', recipe)
        boot = (FABRIC / 'first-boot.sh').read_text()
        self.assertLess(boot.index('/usr/local/libexec/nico-local-cluster-nat'),
                        boot.index('systemctl restart frr'))
        self.assertIn('  network 0.0.0.0/0', (FABRIC / 'frr.conf').read_text())


if __name__ == '__main__':
    unittest.main()
