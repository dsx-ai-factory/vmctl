#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Register the root stack's inter-switch underlay through the Netris Link API."""


def reconcile(request):
    ports = request('GET', '/api/v2/ports')
    endpoints = []
    for switch, interface in [('nico-netris-tor1', 'Ethernet5'),
                              ('nico-netris-tor2', 'Ethernet1')]:
        matches = [p for p in ports if p.get('switch', {}).get('name') == switch
                   and p.get('ifName') in (interface, interface.replace('Ethernet', 'swp'))]
        if len(matches) != 1 or type(matches[0].get('id')) is not int or matches[0]['id'] <= 0:
            raise RuntimeError(f'Expected one Netris port for {switch} {interface}')
        if matches[0]['switch'].get('type') != 'switch':
            raise RuntimeError(f'Netris inventory {switch} is not a switch')
        endpoints.append(matches[0]['id'])
    if len(set(endpoints)) != 2:
        raise RuntimeError('Inter-switch link endpoints must be distinct')

    def matching(links):
        result = []
        for link in links:
            actual = {link.get('local', {}).get('id'), link.get('remote', {}).get('id')}
            if not actual.intersection(endpoints):
                continue
            if actual != set(endpoints) or link.get('underlay') != 'enabled' or link.get('mclagPeerLink'):
                raise RuntimeError('Existing Netris link conflicts with the root stack inter-switch underlay')
            result.append(link)
        if len(result) > 1:
            raise RuntimeError('Duplicate Netris inter-switch links')
        return result

    links = matching(request('GET', '/api/v2/link'))
    if not links:
        request('POST', '/api/v2/link', {'local': {'id': endpoints[0]},
                                        'remote': {'id': endpoints[1]}, 'underlay': 'enabled'})
        links = matching(request('GET', '/api/v2/link'))
    if len(links) != 1 or type(links[0].get('id')) is not int or links[0]['id'] <= 0:
        raise RuntimeError('Netris inter-switch link creation could not be verified')
    return links[0]
