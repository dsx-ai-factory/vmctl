#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Install controller return routes discovered from both DPU admin VRFs."""
import argparse
import json
from common import HERE, check_client, entry, guest, module


def configure(nico):
    discovery = module('admin_gateway', HERE.parent / 'nico-local/configure-admin-gateway.py')
    uplink = module('uplink', HERE / 'service-uplink.py')
    k = ['/usr/local/libexec/nico-local-dpu-kubectl', '-n', 'dpf-operator-system']
    pods = json.loads(guest(nico, k + ['get', 'pods', '-o', 'json']))['items']
    selected = [p for p in pods if not p['metadata'].get('deletionTimestamp') and
                any(c['name'] == 'doca-hbn' and c.get('ready')
                    for c in p.get('status', {}).get('containerStatuses', []))]
    if len(selected) != 2 or len({p['spec']['nodeName'] for p in selected}) != 2:
        raise RuntimeError('Expected ready HBN containers on both DPUs before route discovery')
    configs = [guest(nico, k + ['exec', p['metadata']['name'], '-c', 'doca-hbn',
                              '--', 'vtysh', '-c', 'show running-config']) for p in selected]
    settings = discovery.combine(configs)
    # Validate that only the two discovered host /32s override the connected admin subnet.
    uplink.controller_network(settings['prefixes'])
    routes = discovery.return_routes(settings, '10.125.0.0/30')
    script = discovery.write_script({
        '/etc/systemd/network/05-vm-nico-fabric.network.d/61-netris-admin.conf': routes})
    guest(nico, ['sh', '-ec', script + 'networkctl reload\nnetworkctl reconfigure nico-vm-fabric\n'])
    for prefix in settings['prefixes']:
        address = prefix.split('/')[0]
        actual = json.loads(guest(nico, ['ip', '-j', '-4', 'route', 'get', address]))
        if len(actual) != 1 or actual[0].get('gateway') != '10.125.0.1' or actual[0].get('dev') != 'nico-vm-fabric':
            raise RuntimeError(f'Controller return route for {address} does not use 10.125.0.1 on nico-vm-fabric')
    print('Controller return routes verified: ' + ', '.join(settings['prefixes']), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    args = parser.parse_args()
    check_client()
    configure(args.nico_vm)


if __name__ == '__main__':
    entry(main)
