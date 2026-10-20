#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Register the demo storage server, ToR2 link and empty-cluster template."""
import argparse
import json
from common import check_client, entry, one, request_for

OWNER = 'managed-by=nico-netris-example'
NAME = 'nico-netris-demo-storage'
TEMPLATE = 'nico-netris-nfs'


def register(api, resume=False):
    site = one([s for s in api('GET', '/api/v2/sites')
                if s['name'] == 'nico-netris-lab'], 'Netris lab site')
    port = one([p for p in api('GET', '/api/v2/ports')
                if p.get('ifName') in ('Ethernet2', 'swp2')
                and p.get('switch', {}).get('name') == 'nico-netris-tor2'], 'storage switch port')
    desired = {'name': TEMPLATE, 'vnets': [{'postfix': 'storage', 'type': 'l2vpn',
        'vlan': 'untagged', 'vlanID': 'auto', 'serverNics': ['eth1'],
        'ipv4Gateway': '198.18.250.1/24', 'ipv4DhcpEnabled': False}]}
    servers = [s for s in api('GET', '/api/v2/hw') if s['name'] == NAME]
    templates = [t for t in api('GET', '/api/v2/server-cluster-template') if t['name'] == TEMPLATE]
    if servers and not resume:
        raise RuntimeError('Storage server already exists; inspect it before continuing')
    if templates and not resume:
        raise RuntimeError('Storage template already exists; inspect it before continuing')
    if servers:
        server = one(servers, 'storage server')
        if (OWNER not in server.get('tags', []) or server.get('type') != 'server'
                or server.get('site', {}).get('id') != site['id']):
            raise RuntimeError('Existing storage server has conflicting ownership or site')
    if templates:
        template = one(templates, 'storage template')
        detail = api('GET', '/api/v2/server-cluster-template/' + str(template['id']))
        actual = detail.get('vnets', [])
        if len(actual) != 1 or any(actual[0].get(k) != v for k, v in desired['vnets'][0].items()):
            raise RuntimeError('Existing storage template differs from the demo template')
    links = api('GET', '/api/v2/link')
    occupied = [link for link in links if port['id'] in
                (link.get('local', {}).get('id'), link.get('remote', {}).get('id'))]
    nic = None
    if servers:
        nic = one([p for p in api('GET', '/api/v2/ports')
                   if p.get('switch', {}).get('id') == server['id'] and p.get('port') == 'eth1'], 'storage NIC')
    if occupied and (len(occupied) != 1 or nic is None or
            {occupied[0].get('local', {}).get('id'), occupied[0].get('remote', {}).get('id')}
            != {nic['id'], port['id']}):
        raise RuntimeError('Storage switch port is already linked to another endpoint')
    if not servers:
        api('POST', '/api/v2/hw/server', {
            'name': NAME, 'description': 'NICo Netris persistent NFS storage endpoint',
            'type': 'server', 'site': {'id': site['id']}, 'tenant': {'id': 1},
            'srvRole': 'generic', 'portCount': 1, 'tags': [OWNER]})
        server = one([s for s in api('GET', '/api/v2/hw') if s['name'] == NAME], 'storage server')
        nic = one([p for p in api('GET', '/api/v2/ports')
                   if p.get('switch', {}).get('id') == server['id'] and p.get('port') == 'eth1'], 'storage NIC')
    if not occupied:
        api('POST', '/api/v2/link', {'local': {'id': nic['id']}, 'remote': {'id': port['id']}})
    if not templates:
        api('POST', '/api/v2/server-cluster-template', desired)
        template = one([t for t in api('GET', '/api/v2/server-cluster-template')
                        if t['name'] == TEMPLATE], 'storage template')
    return {'site': site['id'], 'server': server['id'], 'switchPort': port['id'],
            'template': template['id'], 'name': NAME, 'owner': OWNER}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--netris-vm', default='nico-netris-demo-netris')
    parser.add_argument('--resume', action='store_true', help='Reuse matching demo-owned inventory and finish missing setup')
    args = parser.parse_args()
    check_client()
    print(json.dumps(register(request_for(args.netris_vm), resume=args.resume), indent=2))


if __name__ == '__main__':
    entry(main)
