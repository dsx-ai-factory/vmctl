#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import io
import json
from pathlib import Path
import unittest
from unittest.mock import patch

path = Path(__file__).resolve().parents[1] / 'arista-enrollment/controller-api.py'
spec = importlib.util.spec_from_file_location('controller_api', path)
api = importlib.util.module_from_spec(spec)
spec.loader.exec_module(api)


class DeleteBodyTests(unittest.TestCase):
    def invoke(self, body):
        requests = []
        class Opener:
            def open(self, request, timeout):
                requests.append(request)
                return io.BytesIO(b'{"isSuccess": true, "data": []}')
        argv = ['controller-api', 'DELETE', '/api/ebgproutemaps'] + (['--body'] if body else [])
        with patch.object(api.sys, 'argv', argv), patch.object(api.sys, 'stdin', io.StringIO('{"id": 1}')), \
             patch.object(api.Path, 'read_text', return_value='test-only'), \
             patch.object(api.urllib.request, 'build_opener', return_value=Opener()), \
             patch.object(api.sys, 'stdout', io.StringIO()):
            api.main()
        return requests[-1]

    def test_delete_transmits_explicit_json_body(self):
        request = self.invoke(True)
        self.assertEqual(request.method, 'DELETE')
        self.assertEqual(json.loads(request.data), {'id': 1})

    def test_delete_without_body_does_not_consume_stdin(self):
        self.assertIsNone(self.invoke(False).data)


class AuthenticationTests(unittest.TestCase):
    def invoke(self, outcomes):
        requests = []
        class Opener:
            def open(self, request, timeout):
                requests.append(request)
                outcome = outcomes.pop(0)
                if isinstance(outcome, int):
                    raise api.urllib.error.HTTPError(request.full_url, outcome,
                        'private response', {}, io.BytesIO(b'private credentials'))
                return io.BytesIO(json.dumps(outcome).encode())
        self.requests = requests
        with patch.object(api.sys, 'argv', ['controller-api', 'POST', '/api/inventoryProfiles']), \
             patch.object(api.sys, 'stdin', io.StringIO('{"name":"demo"}')), \
             patch.object(api.Path, 'read_text', return_value='private-password'), \
             patch.object(api.urllib.request, 'build_opener', return_value=Opener()), \
             patch.object(api.sys, 'stdout', io.StringIO()), \
             patch.object(api.sys, 'stderr', io.StringIO()) as stderr, \
             patch.object(api.time, 'sleep') as sleep:
            self.stderr = stderr
            self.sleep = sleep
            api.main()

    def test_two_gateway_failures_then_auth_success_sends_mutation_once(self):
        self.invoke([502, 502, {'isSuccess': True}, {'isSuccess': True}])
        self.assertEqual([r.full_url for r in self.requests],
            ['https://127.0.0.1/api/auth'] * 3 + ['https://127.0.0.1/api/inventoryProfiles'])
        self.assertEqual([c.args for c in self.sleep.call_args_list], [(2,), (4,)])
        self.assertNotIn('private', self.stderr.getvalue())

    def test_exhausted_auth_raises_without_sending_mutation(self):
        with self.assertRaisesRegex(api.APIError, '^POST /api/auth: HTTP 502$'):
            self.invoke([502, 502, 502])
        self.assertEqual(len(self.requests), 3)
        self.assertTrue(all(r.full_url.endswith('/api/auth') for r in self.requests))

    def test_invalid_credentials_are_not_retried(self):
        with self.assertRaisesRegex(api.APIError, 'HTTP 401'):
            self.invoke([401])
        self.assertEqual(len(self.requests), 1)
        self.sleep.assert_not_called()

    def test_logical_and_malformed_auth_failures_stop_before_mutation(self):
        for response in ({'isSuccess': False}, {}, [], None):
            with self.subTest(response=response):
                with self.assertRaisesRegex(RuntimeError, 'authentication rejected or invalid response'):
                    self.invoke([response])
                self.assertEqual(len(self.requests), 1)
                self.sleep.assert_not_called()

    def test_mutation_gateway_failure_is_not_replayed(self):
        with patch.object(api.os, 'open', return_value=123), \
             patch.object(api.os, 'fchmod'), \
             patch.object(api.os, 'fdopen', return_value=io.BytesIO()):
            with self.assertRaisesRegex(api.APIError, '^POST /api/inventoryProfiles: HTTP 502$'):
                self.invoke([{'isSuccess': True}, 502])
        self.assertEqual(len(self.requests), 2)
        self.sleep.assert_not_called()
