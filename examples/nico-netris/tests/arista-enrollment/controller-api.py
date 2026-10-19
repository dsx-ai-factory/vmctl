#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run inside the disposable controller; keep credentials in the guest."""
import argparse
import http.cookiejar
import json
import os
from pathlib import Path
import ssl
import sys
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('method', choices=['GET', 'POST', 'PUT', 'DELETE'])
    parser.add_argument('path')
    parser.add_argument('--body', action='store_true', help='Read a JSON request body from stdin, including for DELETE')
    parser.add_argument('--save', type=Path, help='Save the full response privately instead of printing it')
    args = parser.parse_args()
    if not args.path.startswith('/api/') or any(c in args.path for c in '\r\n'):
        parser.error('expected a local /api/ path')
    state = Path('/var/lib/netris-bootstrap')
    host = (state / 'hostname').read_text().strip()
    # TLS is terminated by the self-signed lab ingress on this same guest.
    opener = urllib.request.build_opener(
        urllib.request.HTTPSHandler(context=ssl._create_unverified_context()),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def request(method, path, payload=None):
        req = urllib.request.Request('https://127.0.0.1' + path,
            data=None if payload is None else json.dumps(payload).encode(),
            headers={'Host': host, 'Content-Type': 'application/json'}, method=method)
        try:
            with opener.open(req, timeout=90) as response:
                return json.load(response)
        except urllib.error.HTTPError as error:
            # Request and error bodies may contain enrollment credentials.
            if path != '/api/auth':
                fd = os.open('/var/lib/netris-enrollment/api-error.json',
                    os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
                os.fchmod(fd, 0o600)
                with os.fdopen(fd, 'wb') as output:
                    output.write(error.read())
            raise RuntimeError(f'{method} {path}: HTTP {error.code}') from None

    request('POST', '/api/auth', {'user': 'netris',
        'password': (state / 'admin-password').read_text().strip(), 'auth_scheme_id': 1})
    payload = json.load(sys.stdin) if args.method in ('POST', 'PUT') or args.body else None
    result = request(args.method, args.path, payload)
    if args.save:
        fd = os.open(args.save, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, 'w') as output:
            json.dump(result, output)
        print('API response saved privately inside the controller')
    else:
        if args.path.endswith('/curl') or args.path == '/api/auth':
            raise ValueError('credential-bearing endpoints require --save')
        def scrub(value):
            if isinstance(value, dict):
                return {k: ('[redacted]' if any(s in k.lower() for s in
                    ('password', 'secret', 'token', 'auth', 'cookie', 'credential', 'apikey')) else scrub(v))
                    for k, v in value.items()}
            if isinstance(value, list):
                return [scrub(v) for v in value]
            return value
        print(json.dumps(scrub(result), indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError) as error:
        print(f'Controller API operation failed: {error}', file=sys.stderr)
        sys.exit(1)
