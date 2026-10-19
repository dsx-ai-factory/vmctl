#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Report real ARM kernel/FRR health to Netris; no synthetic ASIC health."""
import json
import os
from pathlib import Path
import subprocess
import sys
import yaml


def check():
    applied = json.loads(Path('/var/lib/vm-netris-switch/applied.json').read_text())
    generated = json.loads(Path('/var/lib/vm-netris-switch/generated.json').read_text())
    if applied != generated:
        raise ValueError('Latest controller intent is not applied')
    intent = applied[0]['set']
    subprocess.run(['systemctl', 'is-active', '--quiet', 'frr'], check=True)
    links = {x['ifname']: x for x in json.loads(subprocess.check_output(['ip', '-j', 'link']))}
    for port, attrs in intent.get('interface', {}).items():
        if not port.startswith('swp'):
            continue
        if port not in links:
            raise ValueError('Managed port missing: ' + port)
        wants_up = 'down' not in attrs.get('link', {}).get('state', {'up': {}})
        if wants_up and 'LOWER_UP' not in links[port]['flags']:
            raise ValueError('Managed port has no carrier: ' + port)
    wanted = intent.get('vrf', {}).get('default', {}).get('router', {}).get('bgp', {}).get('neighbor', {})
    if wanted:
        summary = json.loads(subprocess.check_output(['vtysh', '-c', 'show bgp summary json']))
        for family in ('ipv4Unicast', 'l2VpnEvpn'):
            peers = summary.get(family, {}).get('peers', {})
            for port in wanted:
                if peers.get(port, {}).get('state') != 'Established':
                    raise ValueError(f'{family} neighbor {port} is not established')
    all_vrfs = json.loads(subprocess.check_output(['vtysh', '-c', 'show bgp vrf all summary json']))
    for vrf, spec in intent.get('vrf', {}).items():
        if vrf == 'default':
            continue
        for peer, options in spec.get('router', {}).get('bgp', {}).get('neighbor', {}).items():
            for family in options.get('address-family', {}):
                key = {'ipv4-unicast': 'ipv4Unicast', 'ipv6-unicast': 'ipv6Unicast'}[family]
                if all_vrfs.get(vrf, {}).get(key, {}).get('peers', {}).get(peer, {}).get('state') != 'Established':
                    raise ValueError(f'{vrf} {family} neighbor {peer} is not established')
    print(f'OK: native ARM FRR active; {len(wanted)} BGP neighbors established; managed port carriers present; load {os.getloadavg()[0]:.2f}')


if __name__ == '__main__':
    try:
        check()
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        print('CRITICAL: ' + str(error))
        sys.exit(2)
