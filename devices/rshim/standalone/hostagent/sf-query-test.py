#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""A queried SF name must survive the preceding udev rename queue."""
import importlib.util
import pathlib
import subprocess
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location('sf_query', pathlib.Path(__file__).with_name('sf-query.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class QueryTest(unittest.TestCase):
    def test_udev_rename_finishes_before_original_tool_takes_snapshot(self):
        state = {'name': 'eth3'}

        def settle(args, **kwargs):
            self.assertEqual(args, ['/usr/bin/udevadm', 'settle', '--timeout=60'])
            self.assertTrue(kwargs['check'])
            state['name'] = 'enp3s0f0s62'

        def query(path, args):
            self.assertEqual(state['name'], 'enp3s0f0s62', 'SF snapshot raced udev rename')
            self.assertEqual(path, '/sbin/mlnx-sf')
            self.assertEqual(args, ['/sbin/mlnx-sf', '-a', 'show', '-j'])

        with mock.patch.object(module.subprocess, 'run', side_effect=settle), \
                mock.patch.object(module.os, 'execv', side_effect=query) as execute:
            module.main(['-a', 'show', '-j'])
        execute.assert_called_once()

    def test_failed_settle_does_not_publish_unstable_names(self):
        failure = subprocess.CalledProcessError(1, ['udevadm', 'settle'])
        with mock.patch.object(module.subprocess, 'run', side_effect=failure), \
                mock.patch.object(module.os, 'execv') as execute:
            with self.assertRaises(subprocess.CalledProcessError) as caught:
                module.main(['-a', 'show', '-j'])
        self.assertIs(caught.exception, failure)
        execute.assert_not_called()


if __name__ == '__main__':
    unittest.main()
