#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Select kernel OVS ports for the virtual fixture, then run the released CNI."""
import json
import subprocess
import sys


def adapt(data):
    if not data:
        return data
    config = json.loads(data)
    if not isinstance(config, dict):
        raise ValueError('CNI input must be a JSON object')
    if (config.get('type') == 'ovs' and config.get('interface_type') == 'dpdk'
            and config.get('bridge') in ('br-sfc', 'br-hbn')):
        config['interface_type'] = 'system'
        return json.dumps(config).encode()
    return data


def main(plugin='/opt/cni/bin/ovs'):
    try:
        data = sys.stdin.buffer.read(1024 * 1024 + 1)
        if len(data) > 1024 * 1024:
            raise ValueError('CNI input exceeds 1 MiB')
        # Preserve the real plugin's environment, result, diagnostics, and exit
        # status. It still creates the SF interface, OVS port, and IPAM lease.
        result = subprocess.run([plugin], input=adapt(data))
    except (OSError, ValueError) as error:
        print(json.dumps({'cniVersion': '0.3.1', 'code': 100,
                          'msg': 'RShim kernel OVS adapter failed',
                          'details': str(error)}))
        raise SystemExit(1)
    raise SystemExit(result.returncode if result.returncode >= 0 else 128 - result.returncode)


if __name__ == '__main__':
    main()
