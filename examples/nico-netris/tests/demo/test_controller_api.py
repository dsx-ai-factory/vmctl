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
