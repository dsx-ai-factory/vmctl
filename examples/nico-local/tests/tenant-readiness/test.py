# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


class TenantReadiness(unittest.TestCase):
    def run_fixture(self, scenario, wait=10):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ('verify-tenant.sh',):
                shutil.copy2(EXAMPLE / name, root / name)
            (root / 'topology.sh').write_text('host_numbers="1 2"\nexport NICO_LOCAL_HOST_COUNT=2\n')
            for name in ('vm', 'guest-dpu-kubectl.sh'):
                shutil.copy2(Path(__file__).parent / 'testdata/command.py', root / name)
                (root / name).chmod(0o755)
            # Poll promptly while preserving the real timeout command and clock.
            (root / 'sleep').write_text('#!/bin/sh\nexec /bin/sleep 0.02\n')
            (root / 'sleep').chmod(0o755)
            started = time.monotonic()
            result = subprocess.run(['bash', str(root / 'verify-tenant.sh')],
                env=dict(os.environ, VM_BIN=str(root / 'vm'), FIXTURE=str(root),
                         SCENARIO=scenario, NICO_LOCAL_TENANT_WAIT_SECONDS=str(wait),
                         PATH=str(root) + os.pathsep + os.environ['PATH']),
                text=True, capture_output=True, timeout=15)
            elapsed = time.monotonic() - started
            calls = [json.loads(line) for line in (root / 'calls').read_text().splitlines()]
            return result, elapsed, calls

    def test_transient_reads_retry_and_complete_packet_probes(self):
        for scenario in ('transient-address',):
            with self.subTest(scenario=scenario):
                result, _, calls = self.run_fixture(scenario)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('1500-byte packets passed', result.stdout)
                self.assertEqual(sum('ping' in call for call in calls), 2)
                self.assertEqual(sum('stop' in call for call in calls), 2)

    def test_working_traffic_does_not_require_bgp_snapshot(self):
        result, _, calls = self.run_fixture('idle-bgp')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(sum('ping' in call for call in calls), 2)
        self.assertIn('1500-byte packets passed', result.stdout)

    def test_failed_traffic_is_not_a_pass_and_listeners_are_cleaned_up(self):
        for scenario in ('http-failure', 'mtu-failure'):
            with self.subTest(scenario=scenario):
                result, _, calls = self.run_fixture(scenario)
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn('packets passed', result.stdout)
                self.assertEqual(sum('stop' in call for call in calls), 2)

    def test_hung_queries_respect_deadline_and_preserve_cleanup(self):
        for scenario, diagnostic in (('hung-address', 'tenant addresses'),):
            with self.subTest(scenario=scenario):
                result, elapsed, calls = self.run_fixture(scenario, wait=2)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(diagnostic, result.stderr)
                self.assertLess(elapsed, 6)
                self.assertNotIn('packets passed', result.stdout)
                self.assertEqual(sum('stop' in call for call in calls), 2)


if __name__ == '__main__':
    unittest.main()
