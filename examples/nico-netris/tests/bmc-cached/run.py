#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Boot fresh BMCs without a registry, DHCP server, or external egress."""
import importlib.util
from pathlib import Path
import signal
import sys

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('bmc', HERE.parent / 'bmc-oob/run.py')
bmc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bmc)


def cached(machine):
    return bmc.shell(machine, '''from pathlib import Path
import subprocess
assert Path('/etc/vm/bmc-offline').exists(), 'offline marker missing'
expected = Path('/etc/vm/bmc-cached-image-id').read_text().strip()
actual = subprocess.run(['podman', 'image', 'inspect',
 'localhost/nico-netris/bmc-mock:nico-local-5bd234db9575-vm', '--format', '{{.Id}}'],
 check=True, capture_output=True, text=True).stdout.strip()
assert actual == expected, 'cached BMC container identity changed'
print(actual)
''').strip()


def main():
    bmc.demo.verify_client()
    stack = ['vm', 'stack', '-f', str(HERE / 'vm.yaml')]
    bmc.demo.command(stack + ['validate'])
    if len(bmc.demo.command(stack + ['ps'], capture_output=True, text=True).stdout.strip().splitlines()) > 1:
        raise RuntimeError('Refusing to adopt existing cache-test VMs')
    try:
        bmc.demo.command(stack + ['up'], timeout=600)
        expected = {f'nico-netris-cache-{role}-target1': 'running' for role in ('host', 'dpu')}
        for role in ('host', 'dpu'):
            machine = f'nico-netris-cache-{role}-bmc1'
            target = f'nico-netris-cache-{role}-target1'
            bmc.NICO = machine  # Probe localhost; there is deliberately no NICo/registry VM.
            digest = bmc.retry('preloaded image in ' + machine, lambda: cached(machine), seconds=300)
            bmc.retry('offline Redfish in ' + machine,
                      lambda: bmc.redfish('127.0.0.1', role=role), seconds=300)
            bmc.redfish('127.0.0.1', 'ForceOff', role)
            expected[target] = 'stopped'
            bmc.retry('isolated ForceOff', lambda: bmc.verify_targets(expected), seconds=180)
            if bmc.redfish('127.0.0.1', role=role).get('PowerState') != 'Off':
                raise RuntimeError('Redfish did not report the stopped target')
            bmc.redfish('127.0.0.1', 'On', role)
            expected[target] = 'running'
            bmc.retry('isolated On', lambda: bmc.verify_targets(expected), seconds=180)
            print(f'PASS {role}: cached image {digest}, offline Redfish and isolated power control', flush=True)
    finally:
        bmc.demo.command(stack + ['down', '--force'], timeout=600)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    main()
