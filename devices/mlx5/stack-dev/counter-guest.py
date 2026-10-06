#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Read kernel, qdisc and driver counters in root and SF router namespaces."""
import json
import pathlib
import subprocess
import sys


def run(*args):
    return subprocess.check_output(args, text=True)


def snapshot():
    links = json.loads(run('ip', '-j', '-s', 'link'))
    drivers = {}
    for link in links:
        name = link['ifname']
        link['device_path'] = str(pathlib.Path('/sys/class/net', name, 'device').resolve())
        if pathlib.Path('/sys/class/net', name, 'device/driver').resolve().name.startswith('mlx5'):
            drivers[name] = run('ethtool', '-S', name)
    return {'links': links, 'ethtool': drivers,
            'qdiscs': json.loads(run('tc', '-j', '-s', 'qdisc', 'show')),
            'softnet': pathlib.Path('/proc/net/softnet_stat').read_text(),
            'snmp': pathlib.Path('/proc/net/snmp').read_text(),
            'netstat': pathlib.Path('/proc/net/netstat').read_text()}


def main():
    # Driver queries on virtual interfaces may be unsupported. Discover mlx5
    # devices through sysfs instead, including SFs moved into this namespace.
    result = snapshot()
    result['devlink_ports'] = json.loads(run('devlink', '-j', 'port', 'show'))
    if len(sys.argv) == 1 and pathlib.Path('/run/netns/mlx5-dev').exists():
        result['sf_namespace'] = json.loads(run('ip', 'netns', 'exec', 'mlx5-dev',
                                               'python3', __file__, '--namespace'))
    print(json.dumps(result, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f'Cannot collect guest counters\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
