#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Qualify unattended EOS console bootstrap and always clean up its VM."""
import importlib.util
from pathlib import Path
import subprocess
import os
import signal
import sys
import tempfile

here = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('demo', here.parent.parent / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)
signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
demo.verify_client()
stack = ['vm', 'stack', '-f', str(here / 'vm.yaml')]
demo.command(stack + ['validate'])
existing = demo.command(stack + ['ps'], capture_output=True, text=True)
if len(existing.stdout.strip().splitlines()) > 1:
    raise RuntimeError('Refusing to adopt existing console-test VMs')
try:
    demo.command(stack + ['up'], timeout=600)
    with tempfile.TemporaryDirectory(prefix='netris-console-') as directory:
        key = Path(directory) / 'key'
        demo.command(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(key)])
        demo.command(['python3', str(here.parent.parent / 'bootstrap-switch.py'),
                      '--machine', 'nico-netris-console-test-tor', '--hostname', 'nico-netris-tor1',
                      '--address', '192.168.50.3/24', '--public-key', str(key) + '.pub',
                      '--known-host', str(Path(directory) / 'known-host')], timeout=2100)
finally:
    try:
        # Bootstrap uses only public keys, never passwords or enrollment tokens.
        result = subprocess.run(['vm', 'logs', 'nico-netris-console-test-tor'],
                                capture_output=True, timeout=60)
        if result.returncode == 0:
            directory = here.parent.parent / 'output'
            directory.mkdir(exist_ok=True)
            target = directory / 'switch-bootstrap-console.log'
            fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, 'wb') as log:
                log.write(result.stdout)
            print('Console evidence saved to ' + str(target), flush=True)
        else:
            print('Console evidence unavailable; continuing cleanup', file=sys.stderr)
    finally:
        demo.command(stack + ['down', '--force'], timeout=600)
