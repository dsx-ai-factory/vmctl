# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('oob_smoke',
    Path(__file__).resolve().parents[1] / 'oob-switch/run.py')
smoke = importlib.util.module_from_spec(spec)
spec.loader.exec_module(smoke)


class OOBSmokeTests(unittest.TestCase):
    def invoke(self, negative):
        with patch.object(smoke.demo, 'verify_client'), patch.object(smoke.demo, 'wait_shell'), \
             patch.object(smoke.demo, 'command', return_value=subprocess.CompletedProcess([], 0, 'NAME STATE\n', '')) as command, \
             patch.object(smoke.subprocess, 'run', return_value=negative):
            try:
                smoke.main()
            finally:
                self.assertIn(['vm', 'kill', 'nico-netris-oob-smoke-switch'],
                              [call.args[0] for call in command.call_args_list])
                self.assertFalse(any(call.args[0][:2] == ['vm', 'stop'] for call in command.call_args_list))
                self.assertEqual(command.call_args.args[0][-2:], ['down', '--force'])

    def test_power_loss_uses_force_stop_without_acpi(self):
        self.invoke(subprocess.CompletedProcess([], 0, 'OOB_PATH_BLOCKED', ''))

    def test_guest_shell_failure_cannot_prove_isolation(self):
        with self.assertRaisesRegex(RuntimeError, 'Could not prove'):
            self.invoke(subprocess.CompletedProcess([], 1, '', 'guest unavailable'))

    def test_surviving_path_fails_even_if_shell_returns_zero(self):
        with self.assertRaisesRegex(RuntimeError, 'Could not prove'):
            self.invoke(subprocess.CompletedProcess([], 0, 'reply received', ''))
