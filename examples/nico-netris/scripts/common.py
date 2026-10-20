# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Shared host-side plumbing for the numbered demo steps."""
import importlib.util
from pathlib import Path
import shutil
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent.parent


def module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


def check_client():
    client = shutil.which('vm')
    service = subprocess.run(
        ['systemctl', '--user', 'show', 'vm-daemon.service', '-p', 'MainPID', '--value'],
        check=True, capture_output=True, text=True).stdout.strip()
    if not client or not service.isdigit() or int(service) == 0:
        raise RuntimeError('Expected an installed vm client and running user vm-daemon.service')
    if Path(client).read_bytes() != Path('/proc', service, 'exe').read_bytes():
        raise RuntimeError('Installed vm client differs from the running daemon executable')


def guest(machine, command, *, input=None, timeout=200):
    return subprocess.run(['vm', 'shell', machine, '--', 'sudo', *command],
                          input=input, check=True, capture_output=True, text=True,
                          timeout=timeout).stdout


def request_for(machine):
    demo = module('demo', HERE / 'run-demo.py')

    def request(method, path, payload=None):
        deadline = time.monotonic() + 300
        while True:
            try:
                return demo.netris_request(machine, method, path, payload)
            except RuntimeError as error:
                if (method != 'GET' or not any(code in str(error) for code in
                        ('HTTP 502', 'HTTP 503', 'HTTP 504')) or time.monotonic() >= deadline):
                    raise
                print('Waiting for Netris read availability: ' + path, flush=True)
                time.sleep(5)
    return request


def one(rows, description):
    if len(rows) != 1:
        raise RuntimeError(f'Expected one {description}; found {len(rows)}')
    return rows[0]


def entry(main):
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'Demo step failed: {error}', file=sys.stderr)
        if isinstance(error, subprocess.CalledProcessError) and error.stderr:
            print(error.stderr, file=sys.stderr)
        sys.exit(1)
