#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class ReportTest(unittest.TestCase):
    def check_report(self, states, success=True):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / 'report.json'
            path.write_text(json.dumps([{
                'SuiteSucceeded': success,
                'SpecReports': [
                    {'LeafNodeText': 'get DPUCluster client', 'State': state}
                    for state in states
                ],
            }]))
            return subprocess.run(
                [sys.executable, str(pathlib.Path(__file__).with_name('assert-report.py')),
                 str(path), 'get DPUCluster client'],
                capture_output=True, text=True)

    def test_skipped_same_name_in_another_context_is_not_a_duplicate(self):
        for states in (['skipped', 'passed'], ['passed', 'skipped']):
            with self.subTest(states=states):
                result = self.check_report(states)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('Confirmed 1 upstream cases passed', result.stdout)

    def test_only_skipped_matches_do_not_count_as_a_pass(self):
        result = self.check_report(['skipped', 'skipped'])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('observed {}', result.stderr)

    def test_duplicate_executed_tests_are_rejected(self):
        result = self.check_report(['passed', 'passed'])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('duplicate selected test', result.stderr)

    def test_missing_selected_test_is_rejected(self):
        result = self.check_report([])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('observed {}', result.stderr)

    def test_failed_selected_test_is_rejected(self):
        result = self.check_report(['failed'])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("'get DPUCluster client': 'failed'", result.stderr)

    def test_failed_suite_is_rejected_even_if_selected_test_passed(self):
        result = self.check_report(['passed'], success=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('upstream suite failed', result.stderr)


if __name__ == '__main__':
    unittest.main()
