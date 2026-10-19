#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check that a failed first boot can retry without changing database credentials."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import yaml

spec = importlib.util.spec_from_file_location('bootstrap', (Path(__file__).parent / 'build').joinpath('bootstrap-helm.py'))
bootstrap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bootstrap)


class BootstrapTests(unittest.TestCase):
    def test_failed_controller_install_preserves_private_runtime_credentials_on_retry(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            cache = root / 'cache'
            state = root / 'state'
            cache.mkdir()
            state.mkdir()
            (cache / 'release.json').write_text(json.dumps({'k3s': 'v1.31.14+k3s1'}))
            (root / 'lab-values.yaml').write_text((Path(__file__).parent / 'build').joinpath('lab-values.yaml').read_text())
            (state / 'hostname').write_text('controller.example.test\n')
            (state / 'admin-password').write_text('runtime-test-password\n')
            fail = True
            calls = []
            def execute(args, **kwargs):
                calls.append(args)
                if fail and args[:4] == [str(cache / 'helm'), 'upgrade', '--install', 'netris-controller-ha']:
                    raise subprocess.CalledProcessError(1, ['helm'])
            previous_umask = os.umask(0o077)
            try:
                with patch.multiple(bootstrap, ROOT=root, CACHE=cache, STATE=state), \
                     patch.object(bootstrap, 'run', side_effect=execute), \
                     patch.object(bootstrap.subprocess, 'run', return_value=subprocess.CompletedProcess([], 0, stdout=json.dumps({'items': [{'metadata': {'name': 'initdb'}, 'status': {'conditions': [{'type': 'Complete', 'status': 'True', 'reason': 'JobComplete'}]}}]}))):
                    with self.assertRaises(subprocess.CalledProcessError):
                        bootstrap.main()
                    webhook = next(args for args in calls if args[:3] ==
                                   ['kubectl', 'patch', 'validatingwebhookconfiguration'])
                    self.assertEqual(webhook[3:6],
                                     ['mariadb-operator-webhook', '--type=strategic', '-p'])
                    self.assertEqual(json.loads(webhook[6]), {'webhooks': [
                        {'name': 'vmariadb-v1alpha1.kb.io', 'timeoutSeconds': 30}]})
                    operator = next(args for args in calls if args[:4] ==
                                    [str(cache / 'helm'), 'upgrade', '--install', 'mariadb-operator'])
                    controller = next(args for args in calls if args[:4] ==
                                      [str(cache / 'helm'), 'upgrade', '--install', 'netris-controller-ha'])
                    self.assertEqual(controller[controller.index('--post-renderer') + 1],
                                     str(root / 'lab-post-renderer.py'))
                    self.assertLess(calls.index(operator), calls.index(webhook))
                    self.assertLess(calls.index(webhook), calls.index(controller))
                    file = state / 'helm-values.yaml'
                    before = file.read_bytes()
                    values = yaml.safe_load(before)
                    self.assertEqual(file.stat().st_mode & 0o077, 0)
                    self.assertEqual(values['netris']['webPassword'], 'runtime-test-password')
                    self.assertEqual(values['mongodb']['auth']['passwords'], [values['mongodb']['auth']['password']])
                    self.assertNotEqual(values['mariadb']['auth']['password'], values['mongodb']['auth']['password'])
                    fail = False
                    bootstrap.main()
                    self.assertEqual(file.read_bytes(), before)
            finally:
                os.umask(previous_umask)


class InitializationTests(unittest.TestCase):
    def job(self, status, reason):
        return {'metadata': {'name': 'initdb'}, 'status': {'conditions': [
            {'type': 'Complete', 'status': status, 'reason': reason}]}}

    def test_completed_failure_is_not_success(self):
        with self.assertRaisesRegex(RuntimeError, 'initdb: JobFailed'):
            bootstrap.validate_sql_jobs([self.job('True', 'JobFailed')])

    def test_missing_or_pending_jobs_are_not_success(self):
        with self.assertRaisesRegex(RuntimeError, 'missing'):
            bootstrap.validate_sql_jobs([])
        with self.assertRaisesRegex(RuntimeError, 'did not succeed'):
            bootstrap.validate_sql_jobs([self.job('False', 'JobNotComplete')])

    def test_successful_initialization(self):
        bootstrap.validate_sql_jobs([self.job('True', 'JobComplete')])


if __name__ == '__main__':
    unittest.main()
