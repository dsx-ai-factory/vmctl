#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Connect the four DPU fabric links and exchange provisioning route targets."""
import argparse
import json
import re
import time
from common import HERE, check_client, entry, guest, module, one

OWNER = '# managed-by=nico-netris-example'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    parser.add_argument('--tor-vm', default='nico-netris-demo-tor1')
    args = parser.parse_args()
    check_client()
    k = ['/usr/local/libexec/nico-local-dpu-kubectl', '-n', 'dpf-operator-system']
    deadline = time.monotonic() + 1800
    while True:
        pods = json.loads(guest(args.nico_vm, k + ['get', 'pods', '-o', 'json']))['items']
        selected = [p for p in pods if p['metadata']['name'].startswith('carbide-dpf-cluster-doca-hbn-')
                    and not p['metadata'].get('deletionTimestamp')]
        if len(selected) == 2 and all(any(c['name'] == 'doca-hbn' and c.get('ready')
                    for c in p.get('status', {}).get('containerStatuses', [])) for p in selected):
            break
        if time.monotonic() >= deadline:
            raise RuntimeError('Both HBN containers did not become ready within 30 minutes')
        print('Waiting for both DPU HBN containers', flush=True)
        time.sleep(10)
    peers = []
    for index in (1, 2):
        pod = one([p for p in selected if f'node-02-00-00-0{index}-00-04-' in p['spec']['nodeName']],
                  f'HBN pod for DPU {index}')
        deadline = time.monotonic() + 900
        while True:
            config = guest(args.nico_vm, k + ['exec', pod['metadata']['name'], '-c', 'doca-hbn',
                                             '--', 'vtysh', '-c', 'show running-config'])
            matches = re.findall(r'(?m)^router bgp ([0-9]+)$', config)
            if matches:
                asn = int(one(matches, 'DPU default BGP ASN'))
                break
            if time.monotonic() >= deadline:
                raise RuntimeError(f'NICo did not configure BGP on DPU {index} within 15 minutes')
            print(f'Waiting for NICo BGP configuration on DPU {index}', flush=True)
            time.sleep(10)
        peers.extend([asn, asn])
    config = guest(args.tor_vm, ['vtysh', '-c', 'show running-config'])
    asn = int(one(re.findall(r'(?m)^router bgp ([0-9]+)$', config), 'ToR default BGP ASN'))
    vni = int(one(re.findall(r'(?m)^vrf Vrf_1\n vni ([0-9]+)$', config), 'service VRF VNI'))
    policy = module('arm_policy', HERE / 'arm-switch-policy.py')
    content = OWNER + '\n' + policy.serialize(policy.boot(asn, 4266030000, peers, vni=vni))
    payload = '''from pathlib import Path
path = Path('/opt/netris/etc/nvue/50-nico-boot.yaml')
content = ''' + repr(content) + '''
if path.exists() and not path.read_text().startswith('# managed-by=nico-netris-example\\n'):
    raise RuntimeError('Existing boot snippet is not owned by this demo')
path.parent.mkdir(parents=True, exist_ok=True)
pending = path.with_suffix('.pending')
pending.write_text(content)
pending.replace(path)
'''
    guest(args.tor_vm, ['python3', '-'], input=payload)
    deadline = time.monotonic() + 600
    while True:
        config = guest(args.tor_vm, ['vtysh', '-c', 'show running-config'])
        summary = json.loads(guest(args.tor_vm, ['vtysh', '-c', 'show bgp ipv4 unicast summary json']))
        neighbors = summary.get('peers', summary.get('ipv4Unicast', {}).get('peers', {}))
        if (all(neighbors.get(f'swp{i}', {}).get('state') == 'Established' for i in range(1, 5))
                and 'route-target import 4266030000:50400' in config
                and 'route-target export 4266030000:50100' in config):
            print('Four DPU peers established; boot route-target policy applied.', flush=True)
            return
        if time.monotonic() >= deadline:
            raise RuntimeError('DPU BGP peers and boot route-target policy did not converge within 10 minutes')
        print('Waiting for agent-applied DPU fabric peers and route targets', flush=True)
        time.sleep(10)


if __name__ == '__main__':
    entry(main)
