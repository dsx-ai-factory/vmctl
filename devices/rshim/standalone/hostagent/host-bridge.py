#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Configure the disposable host's existing egress interface as a bridge port."""
import json
import pathlib
import subprocess

import yaml


def configuration(interface, mac):
    # DPF persists bridge-member MTUs under the kernel interface name. Use
    # that same Netplan ID so those settings merge into this bridge port.
    return {'network': {'version': 2, 'ethernets': {
        interface: {'dhcp4': False, 'dhcp6': False},
    }, 'bridges': {'br-dpu': {
        'interfaces': [interface], 'macaddress': mac, 'dhcp4': True,
        'parameters': {'stp': False, 'forward-delay': 0},
    }}}}


def main():
    routes = json.loads(subprocess.check_output(['ip', '-j', 'route', 'show', 'default']))
    if any(route['dev'] == 'br-dpu' for route in routes):
        return
    if len(routes) != 1:
        raise ValueError(f'expected one egress default route, got {routes}')
    interface = routes[0]['dev']
    mac = pathlib.Path('/sys/class/net', interface, 'address').read_text().strip()
    path = pathlib.Path('/etc/netplan/90-rshim-host-bridge.yaml')
    path.write_text(yaml.safe_dump(configuration(interface, mac)))


if __name__ == '__main__':
    main()
