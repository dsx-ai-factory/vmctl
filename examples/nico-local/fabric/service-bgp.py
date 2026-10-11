#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Render and install the example's filtered MetalLB peer in stock FRR."""
import ipaddress
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

BEGIN = '! BEGIN NICO METALLB\n'
END = '! END NICO METALLB\n'
POOL_NAMES = ('vip-pool-internal', 'vip-pool-external')


def prefixes(pools):
    result = []
    for name in POOL_NAMES:
        matches = [p for p in pools['items'] if p['metadata']['name'] == name]
        if len(matches) != 1 or not matches[0]['spec']['addresses']:
            raise ValueError(f'expected one nonempty MetalLB pool: {name}')
        pool = matches[0]
        for address in pool['spec']['addresses']:
            if '-' in address:
                start, end = map(ipaddress.IPv4Address, address.split('-'))
                result.extend(ipaddress.summarize_address_range(start, end))
            else:
                result.append(ipaddress.IPv4Network(address))
    if not result:
        raise ValueError('MetalLB service pools must not be empty')
    return sorted(set(result), key=lambda network: (int(network.network_address), network.prefixlen))


def block(control, pools):
    control = ipaddress.IPv4Address(control)
    lines = [BEGIN.rstrip()]
    for index, prefix in enumerate(prefixes(pools), 1):
        # Only per-service host routes, never an aggregate or default route.
        suffix = '' if prefix.prefixlen == 32 else ' ge 32 le 32'
        lines.append(f'ip prefix-list NICO-METALLB seq {index * 10} permit {prefix}{suffix}')
    lines += ['route-map NICO-METALLB-IN permit 10',
              ' match ip address prefix-list NICO-METALLB', 'exit',
              'route-map NICO-METALLB-OUT deny 10', 'exit',
              'router bgp 65000', f' neighbor {control} remote-as 64512',
              f' neighbor {control} description MicroK8s-MetalLB',
              ' address-family ipv4 unicast', f'  neighbor {control} activate',
              f'  neighbor {control} route-map NICO-METALLB-IN in',
              f'  neighbor {control} route-map NICO-METALLB-OUT out',
              ' exit-address-family', 'exit', END.rstrip()]
    return '\n'.join(lines) + '\n'


def merge(original, desired):
    if BEGIN in original:
        before, managed = original.split(BEGIN, 1)
        existing, after = managed.split(END, 1)
        if BEGIN + existing + END != desired:
            raise ValueError('MetalLB routing configuration has changed; plan migration before replacing the managed FRR block')
        return original
    return original.rstrip() + '\n!\n' + desired


def install(control, pools):
    target = Path('/etc/frr/frr.conf')
    original = target.read_text()
    desired = block(control, pools)
    rendered = merge(original, desired)
    metadata = target.stat()
    with tempfile.TemporaryDirectory(dir=target.parent) as directory:
        candidate = Path(directory) / 'frr.conf'
        candidate.write_text(rendered)
        subprocess.run(['vtysh', '-C', '-f', str(candidate)], check=True)
        os.chown(candidate, metadata.st_uid, metadata.st_gid)
        candidate.chmod(metadata.st_mode & 0o777)
        os.replace(candidate, target)
        # Apply only this additive block; preserve live DPU routing sessions and
        # avoid requiring the optional frr-pythontools reload package.
        candidate.write_text(desired)
        subprocess.run(['vtysh', '-f', str(candidate)], check=True)


if __name__ == '__main__':
    try:
        install(sys.argv[1], json.loads(sys.argv[2]))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        print(f'cannot configure MetalLB BGP on the ToR\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
