#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import http.server
import json
import os
from pathlib import Path
import re
import socketserver
import subprocess
import tempfile
import threading
import time
import unittest

SCRIPT = (Path(__file__).resolve().parents[2] / 'verify-tenant.sh').read_text()


class HBNQuery(unittest.TestCase):
    def query(self, delay, status):
        requests = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                requests.append(self.path)
                time.sleep(delay)
                body = b'{"evpn":{"vni":{"62019":{}}}}'
                try:
                    self.send_response(status)
                    self.send_header('Content-Length', str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                except BrokenPipeError:
                    # Expected when checking the original five-second timeout.
                    return

            def log_message(self, *_args):
                return

        function = re.search(r'^hbn_api\(\) \{\n.*?^\}', SCRIPT, re.M | re.S)
        self.assertIsNotNone(function)
        # Replace only the guest transport and socket path. Run the production
        # function and real curl against a delayed native-API-shaped response.
        transport = '''
hbn() {
  shift
  local argument
  local -a command=()
  for argument in "$@"; do
    if [[ $argument == /run/nvue/nvue.sock ]]; then
      argument=$TEST_SOCKET
    fi
    command+=("$argument")
  done
  "${command[@]}"
}
'''
        with tempfile.TemporaryDirectory() as directory:
            path = str(Path(directory) / 'nvue.sock')
            with socketserver.UnixStreamServer(path, Handler) as server:
                server.timeout = 10
                worker = threading.Thread(target=server.handle_request)
                worker.start()
                try:
                    result = subprocess.run(
                        ['bash', '-ec', transport + function[0] + '\nhbn_api 1 vrf/vpc_62019'],
                        env=dict(os.environ, TEST_SOCKET=path),
                        capture_output=True, text=True, timeout=40)
                finally:
                    worker.join(timeout=10)
        self.assertEqual(requests, ['/nvue_v1/vrf/vpc_62019'])
        return result

    def test_slow_native_response_succeeds(self):
        result = self.query(6, 200)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {'evpn': {'vni': {'62019': {}}}})

    def test_api_error_still_fails(self):
        result = self.query(0, 503)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stdout, '')
        self.assertIn('503', result.stderr)


if __name__ == '__main__':
    unittest.main()
