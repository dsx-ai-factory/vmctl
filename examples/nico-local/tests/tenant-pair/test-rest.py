#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise REST orchestration with real curl against a local fixture API."""
import http.server
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[4]
HELPERS = ROOT / 'library/nico/lab/build'
FIXTURE = Path(__file__).with_name('testdata') / 'curl'


class RestTests(unittest.TestCase):
    def configure(self, mode):
        requests = []
        refreshes = []
        with tempfile.TemporaryDirectory() as directory:
            class Handler(http.server.BaseHTTPRequestHandler):
                def do_GET(self):
                    requests.append(('GET', self.path))
                    status = 200
                    response = subprocess.run(['bash', str(FIXTURE), 'http://lab' + self.path],
                        input='', text=True, capture_output=True,
                        env={**os.environ, 'REQUEST_LOG': directory + '/requests'})
                    body = response.stdout
                    if mode == 'refresh-new' and self.path.startswith('/instance?'):
                        body = '[]'
                    if mode == 'refresh-new' and self.path.startswith('/machine/host'):
                        body = json.dumps({'siteId': 'site', 'status': 'Ready'})
                    if mode.startswith('refresh') and self.path == '/instance/instance':
                        if self.headers.get('Authorization') != 'Bearer renewed-token':
                            status, body = 401, 'expired allocation token'
                    if self.path == '/vpc/vpc':
                        if mode == 'unauthorized':
                            status, body = 401, 'unauthorized'
                        elif mode == 'transient' and requests.count(('GET', self.path)) == 1:
                            status, body = 503, 'temporarily unavailable'
                        elif mode == 'unavailable':
                            status, body = 503, 'temporarily unavailable'
                    if self.path.startswith('/vpc?') and mode == 'duplicate':
                        body = json.dumps(json.loads(body) * 2)
                    if self.path.startswith('/vpc?') and mode == 'malformed':
                        body = 'invalid JSON'
                    self.send_response(status)
                    self.end_headers()
                    self.wfile.write(body.encode())

                def do_POST(self):
                    requests.append(('POST', self.path))
                    self.send_response(200 if mode == 'refresh-new' and self.path == '/instance' else 500)
                    self.end_headers()
                    self.wfile.write(b'{"id":"instance"}')

                def log_message(self, *_):
                    pass

            token_command = Path(directory) / 'get-token'
            token_command.write_text('#!/bin/sh\necho refresh >> "' + directory + '/refreshes"\necho renewed-token\n')
            token_command.chmod(0o755)
            server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler)
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                result = subprocess.run(['sh', str(HELPERS / 'configure-vpc.sh')],
                    input='fixture-token\n', text=True, capture_output=True, timeout=12,
                    env={**os.environ, 'NICO_LOCAL_REST_API': f'http://127.0.0.1:{server.server_port}',
                         'NICO_REST_TOKEN_FILE': '-',
                         'NICO_REST_TOKEN_COMMAND': str(token_command) if mode.startswith('refresh') else '',
                         'NICO_LOCAL_VERIFY_UNALLOCATED_HOST': 'false',
                         'NICO_LOCAL_VPC_WAIT_SECONDS': '2'})
            finally:
                server.shutdown()
                server.server_close()
                thread.join()
            if mode.startswith('refresh'):
                refreshes = (Path(directory) / 'refreshes').read_text().splitlines() if (Path(directory) / 'refreshes').exists() else []
                self.assertEqual(len(refreshes), 2, 'refresh before each instance readiness wait')
        return result, requests

    def test_refresh_after_new_allocation(self):
        result, requests = self.configure('refresh-new')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(requests.count(('POST', '/instance')), 2)

    def test_refresh_before_waiting_for_existing_allocations(self):
        result, requests = self.configure('refresh-existing')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(any(method == 'POST' for method, _ in requests))

    def test_transient_read_retries(self):
        result, requests = self.configure('transient')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(requests.count(('GET', '/vpc/vpc')), 2)

    def test_auth_failure_is_terminal(self):
        result, requests = self.configure('unauthorized')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(requests.count(('GET', '/vpc/vpc')), 1)

    def test_unavailable_read_is_bounded(self):
        result, _ = self.configure('unavailable')
        self.assertNotEqual(result.returncode, 0)

    def test_ambiguous_lookup_does_not_create(self):
        result, requests = self.configure('duplicate')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('ambiguous matching resources', result.stderr)
        self.assertFalse(any(method == 'POST' for method, _ in requests))

    def test_malformed_lookup_does_not_create(self):
        result, requests = self.configure('malformed')
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any(method == 'POST' for method, _ in requests))

    def test_readiness_rejects_late_success(self):
        with tempfile.TemporaryDirectory() as directory:
            curl = Path(directory) / 'curl'
            curl.write_text('#!/bin/sh\nsleep 2\nprintf 200\n')
            curl.chmod(0o755)
            result = subprocess.run(['sh', str(HELPERS / 'wait-rest-api.sh')],
                input='fixture-token\n', text=True, capture_output=True, timeout=5,
                env={**os.environ, 'CURL_BIN': str(curl), 'NICO_REST_URL': 'http://unused',
                     'NICO_REST_TOKEN_FILE': '-', 'NICO_REST_READY_TIMEOUT': '1',
                     'NICO_REST_READY_SUCCESSES': '1'})
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('did not become ready within 1s', result.stderr)


if __name__ == '__main__':
    unittest.main()
