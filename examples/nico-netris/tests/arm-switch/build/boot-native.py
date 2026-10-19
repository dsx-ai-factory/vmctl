#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Restore the configured ARM switch ports and last applied native intent."""
import json
from pathlib import Path
import re
import subprocess


def main():
    config = json.loads(Path('/etc/vm-netris-switch.json').read_text())
    links = json.loads(subprocess.check_output(['ip', '-j', 'link']))
    for name, mac in config['ports'].items():
        if not re.fullmatch(r'swp[0-9]+', name):
            raise ValueError('Invalid managed switch port: ' + name)
        matches = [link for link in links if link.get('address') == mac]
        if len(matches) != 1:
            raise ValueError('Expected one interface for managed port ' + name)
        old = matches[0]['ifname']
        if old != name:
            subprocess.run(['ip', 'link', 'set', old, 'down'], check=True)
            subprocess.run(['ip', 'link', 'set', old, 'name', name], check=True)
        subprocess.run(['ip', 'link', 'set', name, 'up'], check=True)
    subprocess.run(['modprobe', 'vrf'], check=True)
    state = Path('/var/lib/vm-netris-switch')
    state.mkdir(mode=0o700, exist_ok=True)
    if (state / 'applied.json').exists():
        subprocess.run(['/usr/bin/python3', '/usr/local/libexec/netris-apply-native.py', '--restore'], check=True)


if __name__ == '__main__':
    main()
