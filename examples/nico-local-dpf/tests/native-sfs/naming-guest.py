#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check actual udev policy selection for a native SF endpoint."""
from pathlib import Path
import subprocess
import sys


def properties(text):
    return dict(line.split('=', 1) for line in text.splitlines() if '=' in line)


def main():
    endpoints = sorted(Path('/sys/bus/auxiliary/devices').glob('mlx5_core.sf.*/net/*'))
    if not endpoints:
        raise RuntimeError('No native SF endpoint is available in the root namespace')
    endpoint = endpoints[0].resolve()
    info = subprocess.check_output(['udevadm', 'info', '--query=property', str(endpoint)], text=True)
    expected = properties(info).get('ID_NET_NAME_MAC')
    if not expected or expected == 'eth0':
        raise RuntimeError('udev did not generate a unique MAC name for the native SF')
    result = subprocess.run(['udevadm', 'test-builtin', 'net_setup_link', str(endpoint)],
                            text=True, capture_output=True, check=True)
    selected = properties(result.stdout).get('ID_NET_NAME')
    if selected != expected:
        raise RuntimeError(f'Native SF naming policy selected {selected!r}; expected {expected!r}')
    print(f'Native SF naming policy selects {selected}, distinct from pod eth0')


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        print(f'Native SF naming regression failed\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
