#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Prove OOB forwarding and management without starting either controller."""
import importlib.util
from pathlib import Path
import signal
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('demo', HERE.parents[1] / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


def main():
    demo.verify_client()
    stack = ['vm', 'stack', '-f', str(HERE / 'vm.yaml')]
    demo.command(stack + ['validate'])
    if len(demo.command(stack + ['ps'], capture_output=True, text=True).stdout.strip().splitlines()) > 1:
        raise RuntimeError('Refusing to adopt existing OOB test VMs')
    try:
        demo.command(stack + ['up'], timeout=900)
        with tempfile.TemporaryDirectory(prefix='oob-test-') as directory:
            key = Path(directory) / 'key'
            demo.command(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(key)])
            demo.command(['python3', str(HERE.parents[1] / 'bootstrap-switch.py'),
                          '--machine', 'nico-netris-oob-smoke-switch', '--hostname', 'nico-netris-oob',
                          '--address', '192.168.50.13/24', '--public-key', str(key) + '.pub',
                          '--known-host', str(Path(directory) / 'known'), '--oob'], timeout=2100)
            for i in (1, 2):
                machine = f'nico-netris-oob-smoke-client{i}'
                demo.wait_shell(machine)
                script = f'''import pathlib, subprocess
nic = next(p.name for p in pathlib.Path('/sys/class/net').iterdir()
           if (p / 'address').read_text().strip() == '52:54:00:6f:00:0{i}')
subprocess.run(['ip', 'address', 'replace', '192.168.50.{20+i}/24', 'dev', nic], check=True)
subprocess.run(['ip', 'link', 'set', nic, 'up'], check=True)
'''
                demo.command(['vm', 'shell', machine, '--', 'sudo', 'python3', '-'], input=script, text=True)
            for i, peer in ((1, '192.168.50.22'), (2, '192.168.50.21')):
                for address in (peer, '192.168.50.13'):
                    demo.command(['vm', 'shell', f'nico-netris-oob-smoke-client{i}', '--',
                                  'ping', '-c', '3', '-W', '5', address], timeout=30)
            # Simulate switch power loss; do not depend on vendor ACPI shutdown support.
            # The clients have no shared network, so this must break the path.
            demo.command(['vm', 'kill', 'nico-netris-oob-smoke-switch'], timeout=120)
            result = subprocess.run(['vm', 'shell', 'nico-netris-oob-smoke-client1', '--',
                                     'sh', '-c', 'if ping -c 3 -W 3 192.168.50.22; then exit 1; else echo OOB_PATH_BLOCKED; fi'],
                                    capture_output=True, text=True, timeout=30)
            if result.returncode or 'OOB_PATH_BLOCKED' not in result.stdout:
                raise RuntimeError('Could not prove that forwarding depends on the OOB switch')
            print('PASS: bidirectional forwarding, VLAN management, and switch-removal isolation', flush=True)
    finally:
        demo.command(stack + ['down', '--force'], timeout=600)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    main()
