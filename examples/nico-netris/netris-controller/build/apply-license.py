#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
import base64
import http.cookiejar
import json
from pathlib import Path
import ssl
import sys
import urllib.error
import urllib.request


def apply_license(key, state=Path("/var/lib/netris-bootstrap")):
    key = key.strip()
    if key.startswith('base64:'):
        try:
            key = base64.b64decode(key[7:], validate=True).decode('utf-8').strip()
        except (ValueError, UnicodeError):
            raise RuntimeError('Encoded license input is invalid') from None
    if not key:
        raise RuntimeError('License input is empty')
    host = (state / 'hostname').read_text().strip()
    opener = urllib.request.build_opener(
        urllib.request.HTTPSHandler(context=ssl._create_unverified_context()),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def request(method, path, payload=None):
        req = urllib.request.Request('https://127.0.0.1' + path,
            data=None if payload is None else json.dumps(payload).encode(),
            headers={'Host': host, 'Content-Type': 'application/json'}, method=method)
        try:
            with opener.open(req, timeout=90) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            raise RuntimeError(f'{method} {path}: HTTP {error.code}') from None
        if result.get('isSuccess') is not True:
            raise RuntimeError(f'{method} {path}: API did not report success')
        return result

    request('POST', '/api/auth', {'user': 'netris',
        'password': (state / 'admin-password').read_text().strip(), 'auth_scheme_id': 1})
    request('PUT', '/api/v2/license', {'key': key})
    result = request('GET', '/api/v2/license')
    data = result.get('data')
    if not isinstance(data, dict) or data.get('key') != key:
        raise RuntimeError('Stored license could not be verified')
    print('Netris license installed and exact key verified; key omitted')


def main():
    try:
        apply_license(os.environ.pop('NETRIS_LICENSE_KEY', ''))
    except (OSError, ValueError, RuntimeError):
        print('Netris license application failed; check NETRIS_LICENSE_KEY and controller readiness. Credential details omitted.', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
