#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""NVUE equivalents of the example's agent-managed EOS integration snippets."""
import json


def integer(value, maximum=4294967295):
    if type(value) is not int or not 1 <= value <= maximum:
        raise ValueError('Invalid policy integer')
    return value


def targets(imports, exports):
    return {'route-import': {'from-evpn': {'route-target': {x: {} for x in imports}}},
            'route-export': {'to-evpn': {'route-target': {x: {} for x in exports}}}}


def tenant(asn, rt_asn, vpc_id, vni):
    for x in (asn, rt_asn, vpc_id, vni):
        integer(x)
    integer(vni, 65535 if rt_asn > 65535 else 16777215)
    bgp = {'autonomous-system': asn, 'route-distinguisher': f'0:{vni}'}
    bgp.update(targets([f'0:{vni}', f'{rt_asn}:{vni}'], [f'0:{vni}', f'{rt_asn}:{vni}']))
    # Empty Server Clusters have no switch attachment yet, so the controller
    # does not generate this VRF. Use the verified VPC VNI to make it complete.
    return [{'set': {'vrf': {f'Vrf_{vpc_id}': {
        'evpn': {'vni': {str(vni): {}}}, 'router': {'bgp': bgp}}}}}]


def boot(asn, rt_asn, peer_asns, vpc_id=1, vni=4):
    integer(asn); integer(rt_asn); integer(vpc_id); integer(vni, 65535)
    if len(peer_asns) != 4:
        raise ValueError('Expected the four physical DPU links')
    neighbors = {f'swp{i}': {'type': 'unnumbered', 'remote-as': integer(peer), 'peer-group': 'NICO'}
                 for i, peer in enumerate(peer_asns, 1)}
    tenant_bgp = {'route-distinguisher': f'0:{vni}'}
    tenant_bgp.update(targets([f'0:{vni}', f'{rt_asn}:50400'], [f'0:{vni}', f'{rt_asn}:50100']))
    return [{'set': {'vrf': {
        'default': {'router': {'bgp': {'autonomous-system': asn, 'neighbor': neighbors,
            'peer-group': {'NICO': {'address-family': {'ipv4-unicast': {'enable': 'on'},
                                                       'l2vpn-evpn': {'enable': 'on'}}}}}}},
        f'Vrf_{vpc_id}': {'router': {'bgp': tenant_bgp}}}}}]


def serialize(document):
    # JSON is a YAML subset accepted by NVUE and avoids a host PyYAML dependency.
    return json.dumps(document, indent=2) + '\n'


def storage_attachment(cluster, vnet, ports, server_id, switch_id):
    """Project a verified Server Cluster attachment into an NVUE snippet.

    Required for the retained 4.6 controller / 4.18 NVUE agent combination.
    Never invent membership, a VLAN, a VNI, a gateway, or a physical port.
    """
    import ipaddress
    import re
    if server_id not in {server['id'] for server in cluster.get('servers', [])}:
        raise ValueError('Storage server is not a member of this cluster')
    if vnet['id'] not in {v['id'] for v in cluster['resources']['vnets']} or vnet['vpc']['id'] != cluster['vpc']['id']:
        raise ValueError('VNet does not belong to this Server Cluster')
    if vnet.get('vlanAware'):
        raise ValueError('Only the example single untagged storage VLAN is supported')
    links = [p for p in ports if p.get('switchId') == server_id and p.get('connectedTo')]
    by_id = {p['id']: p for p in ports}
    selected = [by_id[p['connectedTo']['portId']] for p in links
                if by_id[p['connectedTo']['portId']]['switchId'] == switch_id]
    if len(selected) != 1:
        raise ValueError('Expected one storage attachment on the selected switch')
    physical = selected[0]
    port = physical['port']
    if not re.fullmatch(r'swp[0-9]+', port):
        raise ValueError('Storage attachment is not a managed switch port')
    vid = str(integer(vnet['vlan'], 4094))
    vni = str(integer(vnet['vxlanID'], 16777215))
    vrf = 'Vrf_' + str(integer(vnet['vpc']['id']))
    addresses = {str(ipaddress.ip_interface(g['prefix'])): {} for g in vnet['gateways']}
    if not addresses:
        raise ValueError('Storage VNet has no gateway')
    return [{'set': {
        'interface': {
            port: {'bridge': {'domain': {'br_default': {'untagged': int(vid), 'vlan': {vid: {}}}}}},
            'vlan' + vid: {'type': 'svi', 'vlan': int(vid), 'link': {'mtu': min(9000, physical['mtu'] - 50)},
                          'ip': {'address': addresses, 'vrf': vrf, 'ipv4': {'forward': 'on'}}}},
        'bridge': {'domain': {'br_default': {'vlan': {vid: {'vni': {vni: {}}}}}}},
        'evpn': {'vni': {vni: {'route-distinguisher': '0:' + vni,
                             'route-target': {'import': {'0:' + vni: {}}, 'export': {'0:' + vni: {}}}}}}
    }}]
