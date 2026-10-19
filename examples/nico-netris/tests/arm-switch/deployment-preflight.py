#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check NVUE intent against the observed spark5 NICo fabric before cutover.

This is a migration gate for the existing deployment, not a general NVUE validator.
It does not modify a VM, a controller, or the configuration under inspection.
"""
import argparse
import json
from pathlib import Path
import sys


def check(document, tor):
    c = document[0]['set']
    interfaces = c.get('interface', {})
    vrfs = c.get('vrf', {})
    errors = []
    default = vrfs.get('default', {}).get('router', {}).get('bgp', {})
    peer = 'swp5' if tor == 1 else 'swp1'
    expected_as = 4200000312 if tor == 1 else 4200000311
    if default.get('neighbor', {}).get(peer, {}).get('remote-as') != expected_as:
        errors.append('Inter-switch unnumbered BGP peer missing or changed')
    if tor == 1:
        for port, asn in (('swp1', 4268060458), ('swp2', 4268060458),
                          ('swp3', 4268060462), ('swp4', 4268060462)):
            if default.get('neighbor', {}).get(port, {}).get('remote-as') != asn:
                errors.append(f'NICo peer {port} AS{asn} is missing')
        ip = interfaces.get('swp6', {}).get('ip', {})
        if ip.get('vrf') != 'Vrf_1' or '10.125.0.1/30' not in ip.get('address', {}):
            errors.append('Routed NICo uplink must be swp6, 10.125.0.1/30 in Vrf_1')
        bgp = vrfs.get('Vrf_1', {}).get('router', {}).get('bgp', {})
        if bgp.get('neighbor', {}).get('10.125.0.2', {}).get('remote-as') != 64512:
            errors.append('NICo MetalLB VRF peer is missing')
        targets = {'import': {'0:4', '4266030000:50400'},
                   'export': {'0:4', '4266030000:50100'}}
    else:
        membership = interfaces.get('swp2', {}).get('bridge', {}).get('domain', {}).get('br_default', {})
        if str(membership.get('untagged', membership.get('access'))) != '2':
            errors.append('Storage port swp2 has no untagged VLAN 2 attachment')
        ip = interfaces.get('vlan2', {}).get('ip', {})
        if ip.get('vrf') != 'Vrf_3' or '198.18.250.1/24' not in ip.get('address', {}):
            errors.append('Storage gateway 198.18.250.1/24 in Vrf_3 is missing')
        bgp = vrfs.get('Vrf_3', {}).get('router', {}).get('bgp', {})
        targets = {'import': {'0:3', '4266030000:3'},
                   'export': {'0:3', '4266030000:3'}}
    for direction, expected in targets.items():
        path = 'from-evpn' if direction == 'import' else 'to-evpn'
        found = bgp.get('route-' + direction, {}).get(path, {}).get('route-target', {})
        missing = expected - set(found)
        if missing:
            errors.append('EVPN ' + direction + ' targets missing: ' + ', '.join(sorted(missing)))
    return errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--tor', type=int, choices=(1, 2), required=True)
    parser.add_argument('intent', type=Path, help='JSON captured by nv config replace')
    args = parser.parse_args()
    errors = check(json.loads(args.intent.read_text()), args.tor)
    if errors:
        print('BLOCKED: generated intent does not preserve the existing fabric')
        for error in errors:
            print('  ' + error)
        return 1
    print('Required deployment intent present; native apply and traffic tests still required')
    return 0


if __name__ == '__main__':
    sys.exit(main())
