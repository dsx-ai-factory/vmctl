#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Reconcile membership in a Netris Server Cluster using onboarded servers.

The caller supplies an approved template and registered physical topology.
NICo retains DPU ownership. This module never configures DPU interfaces or
creates independent VNets, VLANs, VNIs, or route targets.
"""

CLUSTERS = '/api/v2/server-cluster'
TEMPLATES = '/api/v2/server-cluster-template'
OWNER = 'managed-by=nico-netris-example'


def named(items, name, kind, optional=False):
    if not isinstance(items, list) or any(not isinstance(item, dict) for item in items):
        raise RuntimeError(f'Netris {kind} response must be a list of objects')
    matches = [item for item in items if item.get('name') == name]
    if optional and not matches:
        return None
    if len(matches) != 1:
        raise RuntimeError(f'Expected one Netris {kind} named {name}; found {len(matches)}')
    item = matches[0]
    if type(item.get('id')) is not int or item['id'] <= 0:
        raise RuntimeError(f'Netris {kind} {name} has no valid ID')
    return item


def ref(item):
    return {'id': item['id'], 'name': item['name']}


def members(items):
    if not isinstance(items, list):
        raise RuntimeError('Netris cluster membership must be a list')
    result = set()
    for item in items:
        if (not isinstance(item, dict) or type(item.get('id')) is not int
                or item['id'] <= 0 or type(item.get('shared')) is not bool):
            raise RuntimeError('Netris cluster returned invalid server membership')
        if any(identity == item['id'] for identity, _ in result):
            raise RuntimeError('Netris cluster returned duplicate server membership')
        result.add((item['id'], item['shared']))
    return result


def reconcile(request, *, name, site_name, admin_id, template_name,
              dedicated, shared=()):
    """Create or update only this example's cluster; return verified API state.

    A matching name is insufficient ownership evidence for an existing cluster.
    Membership updates replace the complete desired list, allowing callers to
    remove storage and verify isolation without deleting the underlying VNet.
    """
    names = [*dedicated, *shared]
    if len(names) != len(set(names)):
        raise ValueError('Cluster members must be unique across dedicated/shared lists')
    if type(admin_id) is not int or admin_id <= 0:
        raise ValueError('Cluster admin ID must be a positive integer')
    site = named(request('GET', '/api/v2/sites'), site_name, 'site')
    template = named(request('GET', TEMPLATES), template_name, 'template')
    vnets = template.get('vnets')
    if not isinstance(vnets, list) or not vnets:
        raise RuntimeError(f'Netris template {template_name} has no VNet definitions')
    nics = set()
    for vnet in vnets:
        if not isinstance(vnet, dict) or vnet.get('type') not in ('l2vpn', 'l3vpn'):
            raise RuntimeError('This Ethernet example requires l2vpn/l3vpn template entries')
        if shared and vnet['type'] == 'l3vpn':
            raise RuntimeError('Netris ignores l3vpn for shared endpoints; select an l2vpn template')
        server_nics = vnet.get('serverNics')
        if not isinstance(server_nics, list) or not server_nics or any(
                not isinstance(nic, str) or not nic for nic in server_nics):
            raise RuntimeError('Every Ethernet template entry must name its server NICs')
        nics.update(server_nics)
    inventory = request('GET', '/api/v2/hw')
    desired = []
    for server_name in names:
        server = named(inventory, server_name, 'server')
        if server.get('type') != 'server':
            raise RuntimeError(f'Netris inventory object {server_name} is not a server')
        if server.get('site', {}).get('id') != site['id']:
            raise RuntimeError(f'Netris server {server_name} belongs to a different site')
        if server.get('tenant', {}).get('id') != admin_id:
            raise RuntimeError(f'Netris server {server_name} belongs to a different administrative owner')
        # Links are the onboarded physical topology, not guessed Linux ifnames.
        detail = request('GET', f"/api/v2/hw/{server['id']}")
        if not isinstance(detail, dict):
            raise RuntimeError(f'Netris server {server_name} detail must be an object')
        if server.get('dpus') or detail.get('dpus'):
            raise RuntimeError(f'Netris server {server_name} has Netris-managed DPU inventory; '
                               'NICo/DPF must retain DPU ownership')
        links = detail.get('links', [])
        connected = {link.get('local', {}).get('name') for link in links
                     if isinstance(link, dict) and link.get('remote', {}).get('id')}
        missing = nics - connected
        if missing:
            raise RuntimeError(f'Netris server {server_name} lacks connected template NICs: '
                               + ', '.join(sorted(missing)))
        desired.append({**ref(server), 'shared': server_name in shared})
    existing = named(request('GET', CLUSTERS), name, 'cluster', optional=True)
    if existing:
        cluster = request('GET', f"{CLUSTERS}/{existing['id']}")
        for field, expected in (('site', site['id']), ('admin', admin_id),
                                ('srvClusterTemplate', template['id'])):
            if cluster.get(field, {}).get('id') != expected:
                raise RuntimeError(f'Netris cluster {name} has a conflicting {field}; refusing replacement')
        tags = cluster.get('tags', [])
        if not isinstance(tags, list) or OWNER not in tags:
            raise RuntimeError(f'Netris cluster {name} is not owned by this example')
        if members(cluster.get('servers', [])) != members(desired):
            request('PUT', f"{CLUSTERS}/{existing['id']}", {'tags': tags, 'servers': desired})
        identity = existing['id']
    else:
        request('POST', CLUSTERS, {
            'name': name, 'admin': {'id': admin_id}, 'site': ref(site),
            'vpc': {'id': 0, 'name': 'Create New'},
            'srvClusterTemplate': ref(template), 'tags': [OWNER], 'servers': desired})
        identity = named(request('GET', CLUSTERS), name, 'cluster')['id']
    result = request('GET', f'{CLUSTERS}/{identity}')
    if not isinstance(result, dict) or members(result.get('servers', [])) != members(desired):
        raise RuntimeError(f'Netris cluster {name} membership readback did not match the request')
    if type(result.get('vpc', {}).get('id')) is not int or result['vpc']['id'] <= 0:
        raise RuntimeError(f'Netris cluster {name} has no allocated VPC')
    # Netris 4.18 omits servers for an empty cluster; null remains invalid.
    result.setdefault('servers', [])
    return result
