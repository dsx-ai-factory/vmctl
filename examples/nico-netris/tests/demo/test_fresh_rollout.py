# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

S = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(S))
spec = importlib.util.spec_from_file_location('fresh_rollout', S / 'fresh_rollout.py')
M = importlib.util.module_from_spec(spec)
spec.loader.exec_module(M)

class FreshRolloutTest(unittest.TestCase):
    def test_deployment_unqualified_status_runs_remaining_checks(self):
        def execute(command, **kwargs):
            if command[-1].endswith('run-demo.py'):
                raise subprocess.CalledProcessError(2, command)
        with patch.object(M.subprocess, 'run', side_effect=execute) as run:
            M.rollout(Path('/payload'), Path('/plan'), {})
        self.assertTrue(run.call_args_list[-1].args[0][-2].endswith('03_tenant_allocations.py'))

    def test_deployment_failure_stops_before_demo_steps(self):
        for status in (1, 143):
            with self.subTest(status=status):
                def execute(command, **kwargs):
                    if command[-1].endswith('run-demo.py'):
                        raise subprocess.CalledProcessError(status, command)
                with patch.object(M.subprocess, 'run', side_effect=execute) as run:
                    with self.assertRaises(subprocess.CalledProcessError):
                        M.rollout(Path('/payload'), Path('/plan'), {})
                self.assertEqual(run.call_count, 3)

    def test_build_failure_preserves_existing_lab(self):
        with patch.object(M.subprocess, 'run', side_effect=subprocess.CalledProcessError(1, 'build')) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                M.rollout(Path('/payload'), Path('/plan'), {})
        self.assertEqual(run.call_count, 1)

    def test_fresh_sequence_uses_image_gateway_and_keeps_result(self):
        with patch.object(M.subprocess, 'run') as run:
            M.rollout(Path('/payload'), Path('/plan'), {'NETRIS_LICENSE_KEY': 'fixture'})
        commands = [c.args[0] for c in run.call_args_list]
        self.assertEqual(commands[1][-3:], ['down', '--force', '--volumes'])
        self.assertTrue(commands[2][-1].endswith('run-demo.py'))
        self.assertTrue(commands[-1][-2].endswith('03_tenant_allocations.py'))
        self.assertFalse(any('--resume' in c or '--no-cache' in c for c in commands))
        self.assertFalse(any(any('02_evpn_gateway.py' in a for a in c) for c in commands))
        self.assertEqual(sum('down' in c for c in commands), 1)
        self.assertEqual(run.call_args_list[2].kwargs['env']['NETRIS_LICENSE_KEY'], 'fixture')

    def test_failed_license_read_does_not_expose_output(self):
        response = subprocess.CompletedProcess([], 1, 'private-fixture', 'private-error')
        with patch.dict(M.os.environ, {}, clear=True), patch.object(M.subprocess, 'run', return_value=response):
            with self.assertRaisesRegex(RuntimeError, '^Could not reuse the existing runtime license; contents withheld$'):
                M.license_environment('netris')

if __name__ == '__main__':
    unittest.main()
