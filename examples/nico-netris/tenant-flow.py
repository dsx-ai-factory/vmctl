#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Empty Netris VPCs -> NICo VPCs -> SSH policy -> hosts -> storage -> NFS.

Run through run-demo.py --tenant-flow PLAN.json on an existing, onboarded lab.
The plan contains resource IDs, never credentials. This is a fresh allocation
workflow: existing names/machine allocations are rejected, never replaced.
"""
import base64
import importlib.util
import ipaddress
import json
from pathlib import Path
import re
import shlex
import subprocess
import time

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('server_cluster', HERE / 'server-cluster.py')
cluster = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cluster)
OWNER = 'managed-by=nico-netris-example'
spec = importlib.util.spec_from_file_location('arm_policy', HERE / 'arm-switch-policy.py')
arm_policy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(arm_policy)


def validate(plan):
    if not isinstance(plan, dict):
        raise ValueError('Tenant flow plan must be a JSON object')
    for key in ('netrisSiteName', 'templateName', 'storageServerName', 'nfsExport'):
        if not isinstance(plan.get(key), str) or not plan[key]:
            raise ValueError(f'Tenant flow requires {key}')
    if not plan['nfsExport'].startswith('/') or any(c.isspace() for c in plan['nfsExport']):
        raise ValueError('nfsExport must be an absolute path without whitespace')
    for key in ('netrisAdminId', 'tor2Asn', 'nicoRtAsn'):
        if type(plan.get(key)) is not int or not 1 <= plan[key] <= 4294967295:
            raise ValueError(f'Tenant flow requires a positive integer {key}')
    for key in ('tor2Address', 'storageAddress'):
        try:
            ipaddress.IPv4Address(plan.get(key, ''))
        except ipaddress.AddressValueError as error:
            raise ValueError(f'Tenant flow requires a valid IPv4 {key}') from error
    if plan.get('tor2Platform', 'eos') not in ('eos', 'nvue'):
        raise ValueError('tor2Platform must be eos or nvue')
    tenants = plan.get('tenants')
    if not isinstance(tenants, list) or len(tenants) != 2:
        raise ValueError('Tenant flow requires exactly two tenants; only the first receives storage')
    for tenant in tenants:
        if not isinstance(tenant, dict):
            raise ValueError('Each tenant must be a JSON object')
        if not isinstance(tenant.get('name'), str) or not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}', tenant.get('name', '')):
            raise ValueError('Tenant name must be 1-63 alphanumeric, dash or underscore characters')
        for key in ('siteId', 'tenantId', 'machineId', 'operatingSystemId', 'providerIpBlockId', 'hostVm'):
            if not isinstance(tenant.get(key), str) or not re.fullmatch(r'[A-Za-z0-9_-]+', tenant[key]):
                raise ValueError(f'Tenant {tenant["name"]} requires {key}')
        if type(tenant.get('prefixLength')) is not int or not 1 <= tenant['prefixLength'] <= 30:
            raise ValueError('Tenant prefixLength must be between 1 and 30')
    if tenants[0]['siteId'] != tenants[1]['siteId']:
        raise ValueError('Both NICo tenants must use the same lab site')
    for key in ('name', 'machineId', 'hostVm'):
        if tenants[0][key] == tenants[1][key]:
            raise ValueError(f'Tenants must have different {key} values')


def wait_ready(request, path, *, timeout=1800):
    deadline = time.monotonic() + timeout
    while True:
        resource = request('GET', path)
        status = resource.get('status')
        if status == 'Ready':
            return resource
        if status == 'Error':
            raise RuntimeError(f'{path} entered Error; inspect its controller diagnostics')
        if time.monotonic() >= deadline:
            raise RuntimeError(f'{path} did not reach Ready within {timeout} seconds; last status: {status}')
        time.sleep(10)


def snippet(asn, rt_asn, vpc_id, vni):
    for label, value, maximum in (('ASN', asn, 4294967295), ('RT ASN', rt_asn, 4294967295),
                                  ('VPC ID', vpc_id, 2147483647), ('VNI', vni, 16777215)):
        if type(value) is not int or not 1 <= value <= maximum:
            raise ValueError(f'Invalid {label}: {value!r}')
    if rt_asn > 65535 and vni > 65535:
        raise ValueError('A four-byte route-target ASN requires a VNI no greater than 65535')
    return (f'! {OWNER}\nrouter bgp {asn}\n   vrf Vrf_{vpc_id}\n'
            f'      route-target import evpn {rt_asn}:{vni}\n'
            f'      route-target export evpn {rt_asn}:{vni}\n!\n')


def policy_applied(config, plan, networks):
    if plan.get('tor2Platform', 'eos') == 'nvue':
        for network in networks:
            match = re.search(r'(?m)^router bgp ' + str(plan['tor2Asn']) +
                              r' vrf Vrf_' + str(network['netrisVpc']) + r'\n((?:[ ].*\n|!\n)*)', config + '\n')
            lines = {line.strip() for line in match.group(1).splitlines()} if match else set()
            for other in networks:
                if other['vni'] != network['vni'] and f"route-target import {plan['nicoRtAsn']}:{other['vni']}" in lines:
                    raise RuntimeError('Tenant VRF imports another tenant route target')
            if not all(f"route-target {direction} {plan['nicoRtAsn']}:{network['vni']}" in lines for direction in ('import', 'export')):
                return False
        return True
    """Check exact RT lines inside the intended BGP instance and VRFs."""
    section = re.search(r'(?m)^router bgp ' + str(plan['tor2Asn']) +
                        r'\n((?:[ ].*\n|!\n)*)', config + '\n')
    if not section:
        return False
    for network in networks:
        match = re.search(r'(?m)^   vrf Vrf_' + str(network['netrisVpc']) +
                          r'[ \t]*\n((?:      .*\n|   !\n)*)', section.group(1))
        lines = {line.strip() for line in match.group(1).splitlines()} if match else set()
        for other in networks:
            if other['vni'] != network['vni'] and (
                    f'route-target import evpn {plan["nicoRtAsn"]}:{other["vni"]}' in lines):
                raise RuntimeError(f'Vrf_{network["netrisVpc"]} imports the other tenant route target')
        if not all(f'route-target {direction} evpn {plan["nicoRtAsn"]}:{network["vni"]}'
                   in lines for direction in ('import', 'export')):
            return False
    return True


def sync_policy(controller, plan, networks):
    """Deliver via SSH, then observe the agent-applied policy before provisioning."""
    nvue = plan.get('tor2Platform', 'eos') == 'nvue'
    user = 'vm' if nvue else 'admin'
    ssh = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes',
           '-o', 'UserKnownHostsFile=/var/lib/netris-enrollment/known_hosts',
           '-i', '/var/lib/netris-enrollment/switch-key', user + '@' + plan['tor2Address']]
    def remote(command):
        result = subprocess.run(['vm', 'shell', controller, '--', 'sudo', *ssh, command],
                                capture_output=True, text=True, timeout=120)
        if result.returncode:
            raise RuntimeError('ToR2 SSH failed while syncing tenant policy; inspect switch connectivity')
        return result.stdout
    for network in networks:
        if nvue:
            content = '# ' + OWNER + '\n' + arm_policy.serialize(arm_policy.tenant(
                plan['tor2Asn'], plan['nicoRtAsn'], network['netrisVpc'], network['vni']))
            directory, extension = '/opt/netris/etc/nvue', '.yaml'
        else:
            content = snippet(plan['tor2Asn'], plan['nicoRtAsn'], network['netrisVpc'], network['vni'])
            directory, extension = '/mnt/flash/netris-snippets', '.conf'
        path = f'{directory}/60-nico-vpc-{network["netrisVpc"]}'
        marker = '# ' if nvue else '! '
        script = (f'set -eu; mkdir -p {directory}; '
                  f'test ! -e {path}{extension} || grep -qx "{marker}{OWNER}" {path}{extension}; '
                  f'printf %s {base64.b64encode(content.encode()).decode()} | base64 -d > {path}.pending; '
                  f'mv {path}.pending {path}{extension}')
        remote(('sudo sh -c ' if nvue else 'bash sudo sh -c ') + shlex.quote(script))
    deadline = time.monotonic() + 600
    while True:
        config = remote("sudo vtysh -c 'show running-config'" if nvue else 'show running-config section router bgp')
        if policy_applied(config, plan, networks):
            return
        if time.monotonic() >= deadline:
            raise RuntimeError('Netris agent did not apply both VPC route-target policies within 600 seconds')
        time.sleep(10)


def sync_storage_policy(controller, plan, networks, request):
    """Convert controller-owned membership into the retained NVUE compatibility snippet."""
    if plan.get('tor2Platform', 'eos') != 'nvue':
        return
    network = networks[0]
    state = request('GET', cluster.CLUSTERS + '/' + str(network['cluster']))
    servers = [server for server in state.get('servers', []) if server['name'] == plan['storageServerName']]
    switches = [hw for hw in request('GET', '/api/v2/hw') if hw.get('mgmtAddress') == plan['tor2Address']]
    if len(servers) != 1 or len(switches) != 1:
        raise RuntimeError('Cannot resolve the storage membership and receiving switch')
    vnets = state.get('resources', {}).get('vnets', [])
    if len(vnets) != 1:
        raise RuntimeError('Expected the single-VNet NFS Server Cluster template')
    vnet = request('GET', '/api/v2/vnet/' + str(vnets[0]['id']))
    ports = request('GET', '/api/v2/ports')
    document = arm_policy.storage_attachment(state, vnet, ports, servers[0]['id'], switches[0]['id'])
    content = '# ' + OWNER + '\n' + arm_policy.serialize(document)
    path = '/opt/netris/etc/nvue/70-nico-storage'
    script = (f'set -eu; test ! -e {path}.yaml || grep -qx "# {OWNER}" {path}.yaml; '
              f'printf %s {base64.b64encode(content.encode()).decode()} | base64 -d > {path}.pending; '
              f'mv {path}.pending {path}.yaml')
    result = subprocess.run(['vm', 'shell', controller, '--', 'sudo', 'ssh', '-o', 'BatchMode=yes',
        '-o', 'StrictHostKeyChecking=yes', '-o', 'UserKnownHostsFile=/var/lib/netris-enrollment/known_hosts',
        '-i', '/var/lib/netris-enrollment/switch-key', 'vm@' + plan['tor2Address'],
        'sudo sh -c ' + shlex.quote(script)], capture_output=True, text=True, timeout=120)
    if result.returncode:
        raise RuntimeError('Failed to synchronize controller-derived storage attachment')


def execute(plan, netris, nico, sync, qualify, *, ready=wait_ready, report=print, attach_policy=None, prepare_vni=None):
    """Run ordered stages; a failure propagates before any later stage executes."""
    validate(plan)
    tenants = plan['tenants']
    # Read-only preflight: never detach a working cluster or reallocate a host.
    existing_clusters = netris('GET', cluster.CLUSTERS)
    existing_vpcs = nico('GET', '/vpc?pageSize=100')
    if not isinstance(existing_clusters, list) or not isinstance(existing_vpcs, list):
        raise RuntimeError('Controller inventory must be a list')
    if len(existing_vpcs) >= 100:
        raise RuntimeError('NICo VPC inventory reaches the page limit; narrow this lab before provisioning')
    for tenant in tenants:
        for label, resources in (('Netris cluster', existing_clusters), ('NICo VPC', existing_vpcs)):
            if any(r.get('name') == tenant['name'] for r in resources):
                raise RuntimeError(f'{label} {tenant["name"]} already exists; fresh names are required')
        if nico('GET', '/instance?machineId=' + tenant['machineId'] + '&pageSize=100'):
            raise RuntimeError(f'Machine {tenant["machineId"]} is already allocated; refusing replacement')
        machine = nico('GET', '/machine/' + tenant['machineId'])
        if machine.get('status') != 'Ready' or machine.get('siteId') != tenant['siteId']:
            raise RuntimeError(f'Machine {tenant["machineId"]} must be Ready in site {tenant["siteId"]}')
        ready(nico, '/operating-system/' + tenant['operatingSystemId'])
    common = dict(site_name=plan['netrisSiteName'], admin_id=plan['netrisAdminId'],
                  template_name=plan['templateName'])
    networks = []
    report('1. Create empty Netris VPCs through the Server Cluster API')
    for tenant in tenants:
        result = cluster.reconcile(netris, name=tenant['name'], dedicated=(), **common)
        vpc = netris('GET', '/api/v2/vpc/' + str(result['vpc']['id']))
        vni = vpc.get('vni')
        snippet(plan['tor2Asn'], plan['nicoRtAsn'], result['vpc']['id'], vni)
        network = {'cluster': result['id'], 'netrisVpc': result['vpc']['id'], 'vni': vni}
        networks.append(network)
        report(f'{tenant["name"]}: cluster {result["id"]}, Netris VPC {network["netrisVpc"]}, VNI {vni}')
    if networks[0]['vni'] == networks[1]['vni']:
        raise RuntimeError('Netris allocated the same L3 VNI to both tenant VPCs')
    report('2. Create NICo VPCs with the allocated VNIs and compute prefixes')
    for tenant, network in zip(tenants, networks):
        if prepare_vni is not None:
            prepare_vni(network['vni'])
        vpc = nico('POST', '/vpc', {'name': tenant['name'], 'description': OWNER,
            'siteId': tenant['siteId'], 'networkVirtualizationType': 'FNN',
            'routingProfile': 'internal', 'vni': network['vni']})
        network['nicoVpc'] = vpc['id']
        vpc = ready(nico, '/vpc/' + vpc['id'])
        if vpc.get('vni') != network['vni']:
            raise RuntimeError(f'NICo VPC {vpc["id"]} VNI differs from Netris VNI {network["vni"]}')
        allocation = nico('POST', '/allocation', {'name': tenant['name'], 'description': OWNER,
            'tenantId': tenant['tenantId'], 'siteId': tenant['siteId'], 'allocationConstraints': [{
                'resourceType': 'IPBlock', 'resourceTypeId': tenant['providerIpBlockId'],
                'constraintType': 'OnDemand', 'constraintValue': tenant['prefixLength']}]})
        block_id = allocation['allocationConstraints'][0]['derivedResourceId']
        ready(nico, '/ipblock/' + block_id)
        prefix = nico('POST', '/vpc-prefix', {'name': tenant['name'], 'vpcId': vpc['id'],
            'ipBlockId': block_id, 'prefixLength': tenant['prefixLength']})
        prefix = ready(nico, '/vpc-prefix/' + prefix['id'])
        network.update(prefix=prefix['id'], cidr=prefix['prefix'])
    report('3. Sync per-VPC route-target policy through SSH; wait for agent application')
    sync(plan, networks)
    report('4. Provision both compute hosts onto their NICo VPCs')
    for tenant, network in zip(tenants, networks):
        instance = nico('POST', '/instance', {'name': tenant['name'], 'description': OWNER,
            'tenantId': tenant['tenantId'], 'machineId': tenant['machineId'],
            'vpcId': network['nicoVpc'], 'operatingSystemId': tenant['operatingSystemId'],
            'phoneHomeEnabled': True, 'interfaces': [{'vpcPrefixId': network['prefix'], 'isPhysical': True}]})
        network['instance'] = instance['id']
    for tenant, network in zip(tenants, networks):
        instance = ready(nico, '/instance/' + network['instance'])
        if (instance.get('machineId') != tenant['machineId'] or
                instance.get('vpcId') != network['nicoVpc']):
            raise RuntimeError(f'Instance {network["instance"]} does not match its requested machine/VPC')
    report('5. Attach storage to VPC 1 through Netris Server Cluster membership')
    attached = cluster.reconcile(netris, name=tenants[0]['name'],
                                 dedicated=(plan['storageServerName'],), **common)
    if attached['vpc']['id'] != networks[0]['netrisVpc']:
        raise RuntimeError('Storage attachment changed the original Netris VPC')
    isolated = netris('GET', cluster.CLUSTERS + '/' + str(networks[1]['cluster']))
    if cluster.members(isolated.get('servers', [])) != set():
        raise RuntimeError('VPC 2 unexpectedly has Netris server attachments')
    if plan.get('tor2Platform', 'eos') == 'nvue':
        if attach_policy is None:
            raise RuntimeError('NVUE flow requires storage attachment synchronization')
        attach_policy(plan, networks)
    report('6. Qualify NFS: VPC 1 succeeds; VPC 2 is blocked')
    qualify(plan, networks)
    return networks


def run(demo, args, *, prepare_vni=None):
    plan = json.loads(Path(args.tenant_flow).read_text())
    validate(plan)
    demo.verify_client()
    def netris(method, path, body=None):
        return demo.netris_request(args.netris_vm, method, path, body)
    def nico(method, path, body=None):
        return demo.nico_request(args.nico_api, args.nico_keycloak, method, path, body)
    def qualify(plan, networks):
        script = (HERE / 'tests/tenant-nfs/isolation.py').read_text()
        # Recheck the positive host after the negative test, so a storage outage
        # during the negative probe cannot masquerade as isolation.
        for attempt, index in enumerate((0, 1, 0)):
            tenant, network = plan['tenants'][index], networks[index]
            demo.wait_shell(tenant['hostVm'])
            demo.command(['vm', 'shell', tenant['hostVm'], '--', 'sudo', 'python3', '-',
                '--server', plan['storageAddress'], '--export', plan['nfsExport'],
                '--tenant-cidr', network['cidr'], '--expect', 'allow' if index == 0 else 'deny',
                '--wait-seconds', '600' if attempt == 0 else '0'],
                input=script, text=True, timeout=780 if attempt == 0 else 180)
    options = {}
    if prepare_vni is not None:
        options['prepare_vni'] = prepare_vni
    if plan.get('tor2Platform', 'eos') == 'nvue':
        options['attach_policy'] = lambda p, n: sync_storage_policy(args.netris_vm, p, n, netris)
    execute(plan, netris, nico, lambda p, n: sync_policy(args.netris_vm, p, n), qualify, **options)
    return 'VPC 1 NFS read/write passed; VPC 2 TCP/NFS isolation passed'
