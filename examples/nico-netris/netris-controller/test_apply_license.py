#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import base64
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('license_boot', (Path(__file__).parent / 'build').joinpath('apply-license.py'))
license_boot = importlib.util.module_from_spec(spec)
spec.loader.exec_module(license_boot)


class LicenseTests(unittest.TestCase):
    def exercise(self, reply_key='test-license', success=True, input_key='test-license'):
        calls = []
        class API:
            def open(self, req, timeout):
                calls.append((req.method, req.full_url, json.loads(req.data) if req.data else None))
                data = {'isSuccess': success, 'data': {'key': reply_key}}
                return io.StringIO(json.dumps(data))
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            (state / 'hostname').write_text('controller.test')
            (state / 'admin-password').write_text('test-password')
            with patch.object(license_boot.urllib.request, 'build_opener', return_value=API()):
                license_boot.apply_license(input_key, state)
        return calls

    def test_boot_authenticates_applies_and_verifies_without_printing_key(self):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            calls = self.exercise()
        self.assertEqual([c[0] for c in calls], ['POST', 'PUT', 'GET'])
        self.assertEqual(calls[1][1:], ('https://127.0.0.1/api/v2/license', {'key': 'test-license'}))
        self.assertNotIn('test-license', output.getvalue())
        self.assertNotIn('test-password', output.getvalue())

    def test_encoded_multiline_license_preserves_api_value(self):
        key = 'test-header\ntest-body\ntest-footer'
        encoded = 'base64:' + base64.b64encode(key.encode()).decode()
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            calls = self.exercise(reply_key=key, input_key=encoded)
        self.assertEqual(calls[1][2], {'key': key})
        self.assertNotIn(key, output.getvalue())
        self.assertNotIn(encoded, output.getvalue())

    def test_invalid_encoding_fails_before_network_access(self):
        with patch.object(license_boot.urllib.request, 'build_opener') as opener:
            with self.assertRaisesRegex(RuntimeError, 'Encoded license input is invalid'):
                license_boot.apply_license('base64:not-valid!')
            opener.assert_not_called()

    def test_wrong_stored_key_is_failure(self):
        with self.assertRaisesRegex(RuntimeError, 'could not be verified'):
            self.exercise(reply_key='different')

    def test_api_rejection_is_failure(self):
        with self.assertRaisesRegex(RuntimeError, 'did not report success'):
            self.exercise(success=False)

    def test_missing_key_is_failure_before_network_access(self):
        with patch.object(license_boot.urllib.request, 'build_opener') as opener:
            with self.assertRaisesRegex(RuntimeError, 'empty'):
                license_boot.apply_license(' ')
            opener.assert_not_called()

    def test_entrypoint_consumes_runtime_env_and_redacts_failure(self):
        output = io.StringIO()
        with patch.dict(os.environ, {'NETRIS_LICENSE_KEY': 'test-license'}), \
             patch.object(license_boot, 'apply_license', side_effect=RuntimeError('test-license')) as apply, \
             contextlib.redirect_stderr(output):
            self.assertEqual(license_boot.main(), 1)
            apply.assert_called_once_with('test-license')
            self.assertNotIn('NETRIS_LICENSE_KEY', os.environ)
        self.assertNotIn('test-license', output.getvalue())


if __name__ == '__main__':
    unittest.main()
