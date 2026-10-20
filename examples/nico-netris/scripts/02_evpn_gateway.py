#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Install the image-owned EVPN gateway on existing ARM ToRs without rebuilding."""
import argparse
import base64
from common import HERE, check_client, entry, guest


def main():
    argparse.ArgumentParser(description=__doc__).parse_args()
    check_client()
    source = HERE / 'tests/arm-switch/build'
    for number in (1, 2):
        machine = f'nico-netris-demo-tor{number}'
        commands = ['set -eu', 'install -d -m 700 /var/lib/vm-netris-switch/gateway-install']
        for name in ('evpn-gateway.py', 'netris-evpn-gateway.service', 'netris-evpn-gateway.timer', 'install-evpn-gateway.sh'):
            data = base64.b64encode((source / name).read_bytes()).decode()
            commands.append(f"printf %s '{data}' | base64 -d > /var/lib/vm-netris-switch/gateway-install/{name}")
        commands.append('bash /var/lib/vm-netris-switch/gateway-install/install-evpn-gateway.sh --live')
        guest(machine, ['sh', '-s'], input='\n'.join(commands))
        print(f'Installed and started EVPN gateway: {machine}', flush=True)


if __name__ == '__main__':
    entry(main)
