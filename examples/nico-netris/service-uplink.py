#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Reconcile the root topology's filtered NICo service peer through Netris."""
import ipaddress

NAME = 'nico-netris-metallb'
OWNER = 'managed-by=nico-netris-example'


def service_prefixes(pools):
    result = set()
    for name in ('vip-pool-internal', 'vip-pool-external'):
        matches = [p for p in pools if p['metadata']['name'] == name]
        if len(matches) != 1 or not matches[0]['spec'].get('addresses'):
            raise ValueError('Expected one nonempty MetalLB pool: ' + name)
        for value in matches[0]['spec']['addresses']:
            if '-' in value:
                start, end = map(ipaddress.IPv4Address, value.split('-'))
                result.update(ipaddress.summarize_address_range(start, end))
            else:
                result.add(ipaddress.IPv4Network(value))
    if any(p.prefixlen == 0 or p.overlaps(ipaddress.IPv4Network('10.125.0.0/30')) for p in result):
        raise ValueError('Service pools overlap transit or include a default route')
    return sorted(result, key=lambda p: (int(p.network_address), p.prefixlen))


def reconcile(request, pools):
    prefixes = service_prefixes(pools)
    ports = [p for p in request('GET', '/api/v2/ports')
             if p.get('switch', {}).get('name') == 'nico-netris-tor1'
             and p.get('ifName') in ('Ethernet6', 'swp6')]
    if len(ports) != 1 or ports[0]['switch'].get('type') != 'switch':
        raise RuntimeError('Expected one ToR1 Ethernet6/swp6 service uplink')
    port = ports[0]
    for link in request('GET', '/api/v2/link'):
        if port['id'] in (link.get('local', {}).get('id'), link.get('remote', {}).get('id')):
            raise RuntimeError('Service uplink is already reserved by a topology link')
    switch = request('GET', '/api/v2/hw/' + str(port['switch']['id']))
    desired = {'name': NAME, 'site': {'id': switch['site']['id']},
               'hardware': {'id': switch['id']}, 'port': {'id': port['id']},
               'vnet': {'id': 'none'}, 'vlan': 3598, 'untagged': True,
               'ipFamily': 'ipv4', 'localIP': '10.125.0.1', 'remoteIP': '10.125.0.2',
               'prefixLength': 30, 'neighborAS': 64512, 'localAsn': 'switch-local-as',
               'state': 'enabled', 'removePrivateAs': 'disabled', 'tags': [OWNER],
               'description': 'NICo service VIPs only; no tenant or default routes',
               'bgpPassword': '', 'bgpCommunity': '',
               'prefixListInbound': '\n'.join('permit ' + str(p) + (' ge 32 le 32' if p.prefixlen < 32 else '') for p in prefixes),
               'prefixListOutbound': 'deny 0.0.0.0/0 le 32', 'prependInbound': 0,
               'prependOutbound': 0, 'allowAsIn': 0, 'localPreference': 100,
               'multihop': 0, 'neighborAddress': '', 'updateSource': 'Unspecified',
               'weight': 0, 'prefixInboundMax': 64, 'originate': 'disabled',
               'defaultOriginate': 'disabled', 'inboundRouteMap': False, 'outboundRouteMap': False}

    def owned(peers):
        matches = []
        for peer in peers:
            if peer.get('name') != NAME and peer.get('port', {}).get('id') != port['id']:
                continue
            if peer.get('name') != NAME or OWNER not in peer.get('tags', []):
                raise RuntimeError('Existing external peer conflicts with the service uplink')
            for field in ('localIP', 'remoteIP', 'prefixLength', 'neighborAS', 'state',
                          'ipFamily', 'untagged', 'prefixListInbound', 'prefixListOutbound',
                          'defaultOriginate', 'removePrivateAs', 'localAsn'):
                if peer.get(field) != desired[field]:
                    raise RuntimeError('Existing service peer differs in ' + field)
            if peer.get('port', {}).get('id') != port['id']:
                raise RuntimeError('Existing service peer uses a different port')
            matches.append(peer)
        if len(matches) > 1:
            raise RuntimeError('Duplicate service peers')
        return matches

    peers = owned(request('GET', '/api/v2/ebgp'))
    if not peers:
        for vnet in request('GET', '/api/v2/vnet'):
            if any(str(vnet.get(k)) == '3598' for k in ('vlan', 'vlanID')):
                raise RuntimeError('Service VLAN 3598 is already used by a VNet')
        request('POST', '/api/v2/ebgp', desired)
        peers = owned(request('GET', '/api/v2/ebgp'))
    if len(peers) != 1:
        raise RuntimeError('Service peer creation could not be verified')
    return peers[0]


def controller_resources(hostname, switch_asn):
    if not hostname or type(switch_asn) is not int or not 1 <= switch_asn <= 4294967295:
        raise ValueError('A controller hostname and valid switch ASN are required')
    metadata = {'name': NAME, 'namespace': 'metallb-system',
                'labels': {'app.kubernetes.io/managed-by': 'nico-netris-example'}}
    nodes = [{'matchLabels': {'kubernetes.io/hostname': hostname}}]
    return {'apiVersion': 'v1', 'kind': 'List', 'items': [
        {'apiVersion': 'metallb.io/v1beta2', 'kind': 'BGPPeer', 'metadata': metadata,
         'spec': {'myASN': 64512, 'peerASN': switch_asn, 'peerAddress': '10.125.0.1',
                  'sourceAddress': '10.125.0.2', 'nodeSelectors': nodes}},
        {'apiVersion': 'metallb.io/v1beta1', 'kind': 'BGPAdvertisement', 'metadata': metadata,
         'spec': {'ipAddressPools': ['vip-pool-internal', 'vip-pool-external'],
                  'peers': [NAME], 'aggregationLength': 32, 'nodeSelectors': nodes}}]}


def controller_network(admin_prefixes):
    hosts = [ipaddress.IPv4Network(p) for p in admin_prefixes]
    if len(set(hosts)) != 2 or any(p.prefixlen != 32 or
            not p.subnet_of(ipaddress.IPv4Network('192.168.49.0/24')) for p in hosts):
        raise ValueError('Expected two distinct discovered admin host /32 routes')
    return '[Network]\nAddress=10.125.0.2/30\nIPv4Forwarding=yes\n\n' + ''.join(
        f'[Route]\nDestination={p}\nGateway=10.125.0.1\n\n' for p in sorted(hosts))
