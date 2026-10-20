#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Persist controller return routes for the plan's tenant provider blocks."""
import argparse
import ipaddress
import json
from pathlib import Path
from common import HERE, check_client, entry, guest, module


def prefixes(plan, request):
    result = set()
    for tenant in plan['tenants']:
        block = request('GET', '/ipblock/' + tenant['providerIpBlockId'])
        if block.get('siteId') != tenant['siteId'] or block.get('tenantId') or block.get('status') != 'Ready':
            raise RuntimeError('Expected a Ready provider IP block in the tenant plan site')
        network = ipaddress.IPv4Network(f"{block['prefix']}/{block['prefixLength']}")
        if not network.subnet_of(ipaddress.IPv4Network('10.123.0.0/24')):
            raise RuntimeError('Tenant return route is outside the demo provider network 10.123.0.0/24')
        result.add(str(network))
    if not result:
        raise RuntimeError('Tenant plan has no provider networks')
    return sorted(result, key=ipaddress.IPv4Network)


def configure(nico, plan, request):
    networks = prefixes(plan, request)
    discovery = module('admin_gateway', HERE.parent / 'nico-local/configure-admin-gateway.py')
    routes = discovery.return_routes({'prefixes': networks}, '10.125.0.0/30')
    script = discovery.write_script({
        '/etc/systemd/network/05-vm-nico-fabric.network.d/62-netris-tenants.conf': routes})
    guest(nico, ['sh', '-s'], input=script + 'networkctl reload\nnetworkctl reconfigure nico-vm-fabric\n')
    for network in networks:
        address = str(next(ipaddress.IPv4Network(network).hosts()))
        actual = json.loads(guest(nico, ['ip', '-j', 'route', 'get', address]))
        if len(actual) != 1 or actual[0].get('gateway') != '10.125.0.1' or actual[0].get('dev') != 'nico-vm-fabric':
            raise RuntimeError(f'Tenant return route for {network} does not use the fabric gateway')
    print('Controller tenant return routes verified: ' + ', '.join(networks), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('plan', type=Path)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    parser.add_argument('--nico-api', default='http://127.0.0.1:19388/v2/org/ncx/nico')
    parser.add_argument('--nico-keycloak', default='http://127.0.0.1:19082')
    args = parser.parse_args()
    check_client()
    demo = module('demo', HERE / 'run-demo.py')
    configure(args.nico_vm, json.loads(args.plan.read_text()),
              lambda method, path: demo.nico_request(args.nico_api, args.nico_keycloak, method, path))


if __name__ == '__main__':
    entry(main)
