#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Wait for discovered machines and write a tenancy plan using live controller IDs."""
import argparse
import json
from pathlib import Path
import re
import time
from common import HERE, check_client, entry, guest, module, one


def ready_machines(rows):
    selected = []
    for number in (1, 2):
        matches = [row for row in rows if row.get('serialNumber') == f'020000{number:02d}0004']
        if len(matches) > 1:
            raise RuntimeError(f'Multiple machines match host {number}')
        if not matches or matches[0].get('status') != 'Ready':
            return None
        if matches[0].get('instanceId'):
            raise RuntimeError(f'Host {number} is already allocated')
        selected.append(matches[0])
    return selected


def make_plan(machines, site, tenant, os_image, block, asn):
    if any(m['siteId'] != site['id'] for m in machines):
        raise RuntimeError('Discovered hosts do not belong to the selected site')
    return {'netrisSiteName': 'nico-netris-lab', 'templateName': 'nico-netris-nfs',
        'netrisAdminId': 1, 'tor2Platform': 'nvue', 'tor2Address': '192.168.50.4',
        'tor2Asn': asn, 'nicoRtAsn': 4266030000,
        'storageServerName': 'nico-netris-demo-storage', 'storageAddress': '198.18.250.10',
        'nfsExport': '/srv/nfs/vpc', 'tenants': [
            {'name': f'nico-netris-tenant-{n}', 'siteId': site['id'], 'tenantId': tenant['id'],
             'machineId': machine['id'], 'operatingSystemId': os_image['id'],
             'providerIpBlockId': block['id'], 'prefixLength': 29,
             'hostVm': f'nico-netris-demo-host-{n}'} for n, machine in enumerate(machines, 1)]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('output', type=Path)
    parser.add_argument('--timeout', type=int, default=1800)
    parser.add_argument('--nico-api', default='http://127.0.0.1:19388/v2/org/ncx/nico')
    parser.add_argument('--nico-keycloak', default='http://127.0.0.1:19082')
    args = parser.parse_args()
    check_client()
    demo = module('demo', HERE / 'run-demo.py')
    def get(path):
        return demo.nico_request(args.nico_api, args.nico_keycloak, 'GET', path)
    deadline = time.monotonic() + args.timeout
    while True:
        rows = get('/machine?pageSize=100')
        machines = ready_machines(rows)
        if machines:
            break
        if time.monotonic() >= deadline:
            raise RuntimeError('Both discovered hosts did not become Ready before the deadline')
        print('Waiting for machines: ' + json.dumps([
            {k: m.get(k) for k in ('serialNumber', 'status')} for m in rows]), flush=True)
        time.sleep(15)
    site = one([s for s in get('/site?pageSize=100') if s['id'] == machines[0]['siteId']], 'machine site')
    tenant = get('/tenant/current')
    os_image = one([o for o in get('/operating-system?pageSize=100')
        if o['name'] == 'nico-local-ubuntu' and o['status'] == 'Ready'], 'Ready demo OS')
    block = one([b for b in get('/ipblock?pageSize=100')
        if b['name'] == 'nico-local-site-network' and b['siteId'] == site['id']
        and not b.get('tenantId') and b['status'] == 'Ready'], 'Ready provider IP block')
    running = guest('nico-netris-demo-tor2', ['vtysh', '-c', 'show running-config'])
    asn = int(one(re.findall(r'^router bgp (\d+)$', running, re.M), 'ToR2 ASN'))
    plan = make_plan(machines, site, tenant, os_image, block, asn)
    if args.output.exists() and json.loads(args.output.read_text()) != plan:
        raise RuntimeError('Existing plan differs from current controller inventory; choose a new output path')
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(plan, indent=2) + '\n')
    print('Both hosts are Ready; wrote plan: ' + str(args.output), flush=True)


if __name__ == '__main__':
    entry(main)
