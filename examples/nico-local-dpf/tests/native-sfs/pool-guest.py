#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the example's complete boot pool under its systemd startup deadline."""
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time


def main():
    spec = importlib.util.spec_from_file_location('native_sfs', '/tmp/nico-native-sfs.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    parents = [p for p in Path('/sys/bus/pci/devices').iterdir()
               if (p / 'vendor').read_text().strip() == '0x15b3'
               and (p / 'device').read_text().strip() == '0xa2d6']
    if len(parents) != 1:
        raise RuntimeError(f'Expected one DPU client, found {len(parents)}')
    parent = parents[0]
    # Match the example image's Ethernet-only module configuration.
    Path('/etc/modprobe.d/mlx5-ethernet-only.conf').write_text('blacklist mlx5_ib\n')
    if Path('/sys/module/mlx5_ib').exists():
        module.run('rmmod', 'mlx5_ib')
    module.run('devlink', 'dev', 'eswitch', 'set', f'pci/{parent.name}', 'mode', 'switchdev')
    # Forwarding also needs the parent ports. Keep them up while allocating
    # SFs so their active queues count against the shared firmware budget.
    for interface in sorted((parent / 'net').iterdir()):
        maximums = module.run('ethtool', '-l', interface.name).split('Current hardware settings:')[0]
        channels = re.search(r'^Combined:\s+(\d+)$', maximums, re.MULTILINE)
        if channels is None or int(channels[1]) < 1:
            raise RuntimeError(f'No combined-channel capacity for parent port: {interface.name}')
        module.run('ethtool', '-L', interface.name, 'combined', channels[1])
        module.run('ip', 'link', 'set', 'dev', interface.name, 'mtu', '9216', 'up')
        print(f'Parent port {interface.name}: {channels[1]} combined channels', flush=True)
    started = time.monotonic()
    ensure_sf = module.ensure_sf

    def measured_sf(parent, number):
        ensure_sf(parent, number)
        print(f'SF {number} ready; elapsed {time.monotonic() - started:.2f}s', flush=True)

    module.ensure_sf = measured_sf
    count = module.ensure_pool(parent)
    elapsed = time.monotonic() - started
    attached = [info for name, info in module.ports().items()
                if name.startswith(f'pci/{parent.name}/') and info.get('flavour') == 'pcisf'
                and info.get('function', {}).get('opstate') == 'attached']
    if len(attached) != count:
        raise RuntimeError(f'Expected {count} attached SFs, found {len(attached)}')
    for info in attached:
        auxiliary = module.sf_aux(parent, info['sfnum'])
        endpoint = next(auxiliary.glob('net/*')).name
        channels = module.run('ethtool', '-l', endpoint).split('Current hardware settings:')[-1]
        if not re.search(r'^Combined:\s+1$', channels, re.MULTILINE):
            raise RuntimeError(f'SF endpoint does not have one combined queue: {endpoint}')
        for interface in (endpoint, info['netdev']):
            link = json.loads(module.run('ip', '-j', 'link', 'show', 'dev', interface))[0]
            if link['mtu'] != 9216 or 'UP' not in link['flags']:
                raise RuntimeError(f'SF interface is not ready: {interface}')
    module.ensure_sf = ensure_sf
    before = time.monotonic()
    if module.ensure_pool(parent) != count:
        raise RuntimeError('Capacity changed on reconciliation')
    reconcile_elapsed = time.monotonic() - before
    # Stock OVS CNI moves the endpoint before renaming it in the pod. A pod
    # already has primary eth0, so exercise that namespace boundary directly.
    first = module.sf_aux(parent, min(info['sfnum'] for info in attached))
    endpoint = next(first.glob('net/*')).name
    namespace = f'nico-sf-naming-{os.getpid()}'
    module.run('ip', 'netns', 'add', namespace)
    try:
        module.run('ip', '-n', namespace, 'link', 'add', 'eth0', 'type', 'dummy')
        module.run('ip', 'link', 'set', 'dev', endpoint, 'netns', namespace)
        module.run('ip', '-n', namespace, 'link', 'show', 'dev', endpoint)
        module.run('ip', '-n', namespace, 'link', 'show', 'dev', 'eth0')
        module.run('ip', '-n', namespace, 'link', 'set', 'dev', endpoint, 'netns', '1')
    finally:
        module.run('ip', 'netns', 'delete', namespace)
    print('MLX5_NATIVE_SF_POD_NAMESPACE_NAME_PASSED', flush=True)
    print(json.dumps({'count': count, 'initial_seconds': elapsed,
                      'reconcile_seconds': reconcile_elapsed}), flush=True)
    print(Path('/proc/meminfo').read_text(), flush=True)
    print('MLX5_NATIVE_BOOT_POOL_PASSED', flush=True)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, RuntimeError,
            StopIteration, subprocess.CalledProcessError) as error:
        print(f'Native SF boot-pool acceptance failed\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
