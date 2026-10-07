#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Harness correctness only: fake timings are never benchmark results."""
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('benchmark', Path(__file__).with_name('doca-discovery-benchmark.py'))
benchmark = importlib.util.module_from_spec(spec)
spec.loader.exec_module(benchmark)


class API:
    def __init__(self, counts):
        self.counts = iter(counts)
        self.live = set()
        self.created = self.destroyed = 0

    def create(self, device, rep_filter):
        if self.live:
            raise AssertionError('previous list leaked')
        entry = object()
        self.live.add(entry)
        self.created += 1
        return entry, next(self.counts)

    def destroy(self, entries):
        self.live.remove(entries)
        self.destroyed += 1


class Tests(unittest.TestCase):
    def test_lab_scale_releases_every_list(self):
        api = API([64] * 95)
        samples = benchmark.measure(api, None, 2, 64, 95)
        self.assertEqual((len(samples), api.created, api.destroyed), (95, 95, 95))
        self.assertFalse(api.live)

    def test_small_topology_fails_and_releases_list(self):
        api = API([3])
        with self.assertRaisesRegex(RuntimeError, 'expected at least 64.*got 3'):
            benchmark.measure(api, None, 2, 64, 95)
        self.assertEqual(api.destroyed, 1)
        self.assertFalse(api.live)

    def test_topology_changes_fail_and_release_list(self):
        api = API([64, 65])
        with self.assertRaisesRegex(RuntimeError, 'Topology changed'):
            benchmark.measure(api, None, 2, 64, 2)
        self.assertEqual(api.destroyed, 2)

    def test_cleanup_error_is_not_lost(self):
        api = API([64])
        def fail(entries):
            raise RuntimeError('cleanup failed')
        api.destroy = fail
        with self.assertRaisesRegex(RuntimeError, 'cleanup failed'):
            benchmark.measure(api, None, 2, 64, 1)

    def test_summary_uses_nearest_rank(self):
        samples = [{'create': {'wall_ms': i, 'user_ms': 1, 'system_ms': 2},
                    'destroy': {'wall_ms': 1, 'user_ms': 0, 'system_ms': 0}} for i in range(1, 96)]
        summary = benchmark.summarize(samples)['create']
        self.assertEqual(summary['p50_wall_ms'], 48)
        self.assertEqual(summary['p95_wall_ms'], 91)
        self.assertEqual(summary['total_wall_ms'], 4560)


if __name__ == '__main__':
    unittest.main()
