#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

EXAMPLE = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('disable_gro', EXAMPLE / 'dpu/build/disable-gro.py')
gro = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gro)


class GROTests(unittest.TestCase):
    def setUp(self):
        self.links = {'1': {'lo': 'on', 'p0': 'on', 'representor': 'off'},
                      '20': {'lo': 'on', 'pf0hpf_if': 'on'}}
        self.changes = []
        self.ignore_write = False

    def command(self, args):
        if args[0] == 'lsns':
            return json.dumps({'namespaces': [{'ns': p, 'pid': p} for p in self.links]})
        self.assertEqual(args[:2], ['nsenter', '--target'])
        pid = args[2]
        if args[5] == 'ip':
            return json.dumps([{'ifname': n} for n in self.links[pid]])
        self.assertEqual(args[5], 'ethtool')
        op, name = args[6:8]
        if op == '-k':
            return 'generic-receive-offload: ' + self.links[pid][name] + '\n'
        self.assertEqual(args[8:], ['gro', 'off'])
        self.changes.append((pid, name))
        if not self.ignore_write:
            self.links[pid][name] = 'off'
        return ''

    def test_host_and_hbn_namespaces_and_recreated_interfaces(self):
        with patch.object(gro, 'output', side_effect=self.command):
            self.assertEqual(gro.reconcile(), 2)
            self.assertEqual(self.changes, [('1', 'p0'), ('20', 'pf0hpf_if')])
            self.assertEqual(gro.reconcile(), 0)
            self.links['30'] = {'p0_if': 'on'}
            self.assertEqual(gro.reconcile(), 1)
            self.assertEqual(self.links['30']['p0_if'], 'off')
            self.assertEqual(self.links['1']['lo'], 'on')

    def test_failed_verification_is_not_success(self):
        self.ignore_write = True
        with patch.object(gro, 'output', side_effect=self.command):
            with self.assertRaisesRegex(RuntimeError, 'remains enabled'):
                gro.reconcile()

    def test_namespace_disappearance_reports_failure(self):
        with patch.object(gro, 'output', side_effect=subprocess.CalledProcessError(1, 'nsenter')):
            with self.assertRaises(subprocess.CalledProcessError):
                gro.reconcile()

    def test_image_installs_and_enables_timer(self):
        image = (EXAMPLE / 'dpu/build/Image.pkr.hcl').read_text()
        for name in ['nico-local-disable-gro', 'nico-local-disable-gro.service', 'nico-local-disable-gro.timer']:
            self.assertIn('destination = "/tmp/' + name + '"', image)
            self.assertIn('sudo install -m ', image)
        self.assertIn('sudo systemctl enable nico-local-disable-gro.timer', image)


if __name__ == '__main__':
    unittest.main()
