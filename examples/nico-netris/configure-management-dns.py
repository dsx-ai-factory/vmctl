#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Serve the isolated example's controller name on its management address."""
from pathlib import Path
import subprocess
import sys

ADDRESS = '192.168.50.2'
HOSTNAME = 'netris.nico-netris.test'


def configure(root):
    hosts = root / 'etc/hosts'
    lines = hosts.read_text().splitlines()
    found = False
    for line in lines:
        fields = line.split('#', 1)[0].split()
        if HOSTNAME in fields[1:]:
            if fields[0] != ADDRESS:
                raise ValueError('Controller hostname has a conflicting address\n'
                                 f'  hostname: {HOSTNAME}\n  expected address: {ADDRESS}\n'
                                 f'  actual address: {fields[0]}')
            found = True
    if not found:
        hosts.write_text('\n'.join(lines) + f'\n{ADDRESS} {HOSTNAME}\n')
    configuration = root / 'etc/systemd/resolved.conf.d/60-netris-management.conf'
    configuration.parent.mkdir(parents=True, exist_ok=True)
    configuration.parent.chmod(0o755)
    configuration.write_text(f'[Resolve]\nReadEtcHosts=yes\nDNSStubListenerExtra={ADDRESS}\n')
    configuration.chmod(0o644)


def main():
    configure(Path('/'))
    subprocess.run(['systemctl', 'restart', 'systemd-resolved'], check=True, timeout=30)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f'Management DNS configuration failed: {error}', file=sys.stderr)
        sys.exit(1)
