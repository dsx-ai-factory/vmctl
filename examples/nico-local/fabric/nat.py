#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Masquerade routed cluster traffic through the ToR's management uplink."""
import json
import subprocess
import sys


def uplink(routes):
    candidates = [route for route in routes
                  if route.get('dst') == 'default' and route.get('dev')
                  and route.get('type', 'unicast') == 'unicast']
    if not candidates:
        raise ValueError('no IPv4 default route with an output interface')
    metric = min(route.get('metric', 0) for route in candidates)
    devices = {route['dev'] for route in candidates if route.get('metric', 0) == metric}
    if len(devices) != 1:
        raise ValueError('IPv4 default route has multiple output interfaces')
    device = devices.pop()
    if device == 'cp-uplink' or device.startswith('dpu'):
        raise ValueError('IPv4 default route points back into the cluster')
    return device


def rules(device):
    # Flush only our table, in the same atomic transaction as its replacement.
    # Match ingress links rather than one tenant prefix: allocations can change.
    return f'''table ip nico_cluster_nat {{}}
flush table ip nico_cluster_nat
table ip nico_cluster_nat {{
    chain postrouting {{
        type nat hook postrouting priority srcnat; policy accept;
        iifname {{ "dpu*", "cp-uplink" }} oifname {json.dumps(device)} counter masquerade
    }}
}}
'''


def configure():
    routes = subprocess.run(['ip', '-j', '-4', 'route', 'show', 'default'],
                            check=True, capture_output=True, text=True)
    desired = rules(uplink(json.loads(routes.stdout)))
    subprocess.run(['nft', '--check', '-f', '-'], input=desired, text=True, check=True)
    subprocess.run(['sysctl', '-w', 'net.ipv4.ip_forward=1'], check=True)
    subprocess.run(['nft', '-f', '-'], input=desired, text=True, check=True)


def main():
    try:
        configure()
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(f'cannot configure cluster NAT\n  system error: {error}', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
