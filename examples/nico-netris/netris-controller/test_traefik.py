#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Regression for ingress restart loops during emulated controller boot."""
from pathlib import Path
import unittest
import yaml


class TraefikStartupTests(unittest.TestCase):
    def test_slow_start_is_gated_by_the_real_ping_endpoint(self):
        manifest = yaml.safe_load((Path(__file__).parent / 'build/traefik.yaml').read_text())
        values = yaml.safe_load(manifest['spec']['valuesContent'])
        startup = values['startupProbe']
        self.assertEqual(startup['httpGet'], {'path': '/ping', 'port': 9000})
        # A 90-second emulated startup must not hit the default liveness
        # deadline (three ten-second failures). Liveness resumes after /ping.
        self.assertGreater(startup['failureThreshold'] * startup['periodSeconds'], 90)
        self.assertLessEqual(startup['failureThreshold'] * startup['periodSeconds'], 600)
        self.assertGreaterEqual(startup['timeoutSeconds'], 10)
        for probe in ('livenessProbe', 'readinessProbe'):
            self.assertGreaterEqual(values[probe]['timeoutSeconds'], 10)
            self.assertNotIn('exec', values[probe])


if __name__ == '__main__':
    unittest.main()
