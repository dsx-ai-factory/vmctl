# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest

path = Path(__file__).resolve().parents[2] / 'verify-admin-routes.py'
spec = importlib.util.spec_from_file_location('readiness', path)
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)


class ReadinessTest(unittest.TestCase):
    def test_rejects_missing_wrong_and_unusable_return_routes(self):
        for route in ({'dst': 'default', 'dev': 'svc-br'},
                      {'dst': '192.168.49.7', 'dev': 'oob'},
                      {'dst': '192.168.49.7', 'dev': 'svc-br', 'type': 'unreachable'},
                      {'dst': '192.168.49.7', 'dev': 'svc-br', 'flags': ['linkdown']}):
            with self.assertRaises(ValueError):
                gate.require_route([route], '192.168.49.7', dev='svc-br')
        gate.require_route([{'dst': '192.168.49.7/32', 'dev': 'svc-br'}],
                           '192.168.49.7', dev='svc-br')

    def test_transient_success_does_not_release_gate(self):
        now = [0]
        calls = []
        def sleep(seconds):
            now[0] += seconds
        def check():
            calls.append(now[0])
            if now[0] in (0, 4):
                raise ValueError('return route missing')
        gate.wait_ready(check, timeout=20, stable_seconds=4,
                        clock=lambda: now[0], sleep=sleep)
        self.assertEqual(calls, [0, 2, 4, 6, 8, 10])

    def test_timeout_preserves_last_failure(self):
        now = [0]
        def check():
            raise ValueError('missing DPU service route')
        def sleep(seconds):
            now[0] += seconds
        with self.assertRaises(TimeoutError) as caught:
            gate.wait_ready(check, timeout=4, clock=lambda: now[0], sleep=sleep)
        self.assertIn('missing DPU service route', str(caught.exception.__cause__))


if __name__ == '__main__':
    unittest.main()
