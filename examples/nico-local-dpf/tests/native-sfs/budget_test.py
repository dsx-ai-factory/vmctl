#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / 'dpu/sf-budget.py'
spec = importlib.util.spec_from_file_location('sf_budget', SCRIPT)
budget = importlib.util.module_from_spec(spec)
spec.loader.exec_module(budget)


class BudgetTests(unittest.TestCase):
    def setUp(self):
        services = {'hbn': 17, 'dhcp': 15, 'fmds': 1}
        self.deployment = {'spec': {
            'dpus': {'flavor': 'native'}, 'services': {name: {} for name in services},
            'serviceChains': {'switches': [{'ports': [
                {'serviceInterface': {'matchLabels': {'interface': 'physical'}}},
                {'service': {'name': name, 'interface': f'eth{number}'}}]}
                for name, count in services.items() for number in range(count)]}}}
        self.flavor = {'metadata': {'name': 'native'},
                       'spec': {'nvconfig': [{'parameters': ['PF_TOTAL_SF=63']}]}}

    def test_budget_comes_from_selected_topology_and_flavor(self):
        result = budget.calculate(self.deployment, self.flavor)
        self.assertEqual(result, {'required': 33, 'configured': 63,
                                 'services': {'hbn': 17, 'dhcp': 15, 'fmds': 1}})
        self.deployment['spec']['serviceChains']['switches'].pop()
        self.flavor['spec']['nvconfig'][0]['parameters'] = ['PF_TOTAL_SF=40']
        self.assertEqual(budget.calculate(self.deployment, self.flavor)['required'], 32)
        self.assertEqual(budget.calculate(self.deployment, self.flavor)['configured'], 40)

    def test_shared_endpoint_is_counted_once(self):
        switches = self.deployment['spec']['serviceChains']['switches']
        switches.append(copy.deepcopy(switches[0]))
        self.assertEqual(budget.calculate(self.deployment, self.flavor)['required'], 33)

    def test_insufficient_pool_fails_with_actionable_diagnostic(self):
        self.flavor['spec']['nvconfig'][0]['parameters'] = ['PF_TOTAL_SF=32']
        result = subprocess.run([sys.executable, str(SCRIPT)], text=True, capture_output=True,
                                input=json.dumps({'deployment': self.deployment, 'flavor': self.flavor}))
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stdout, '')
        self.assertEqual(result.stderr, 'Cannot validate the DPU SF budget\n'
                         '  system error: Service endpoints need 33 SFs per DPU; selected flavor configures 32\n'
                         '  hint: align the NICo topology, selected DPU flavor, and device capacity before provisioning\n')

    def test_missing_ambiguous_or_mismatched_flavor_is_rejected(self):
        for parameters in ([], ['PF_TOTAL_SF=0'], ['PF_TOTAL_SF=bad'],
                           ['PF_TOTAL_SF=32', 'PF_TOTAL_SF=63']):
            with self.subTest(parameters=parameters):
                self.flavor['spec']['nvconfig'][0]['parameters'] = parameters
                with self.assertRaises(ValueError):
                    budget.calculate(self.deployment, self.flavor)
        self.flavor['metadata']['name'] = 'other'
        with self.assertRaisesRegex(ValueError, 'does not match'):
            budget.calculate(self.deployment, self.flavor)


if __name__ == '__main__':
    unittest.main()
