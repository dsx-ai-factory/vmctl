#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Install control-plane return routes for discovered admin host addresses."""
import ipaddress
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys

EXAMPLE = Path(__file__).resolve().parent
BEGIN = '! BEGIN NICO ADMIN GATEWAY\n'
END = '! END NICO ADMIN GATEWAY\n'


def discover(config):
    # Select by NICo's admin route target, not a lab run's allocated VRF ID.
    blocks = re.findall(r'^router bgp \d+ vrf (\S+)\n(.*?)(?=^exit\n)',
                        config, re.M | re.S)
    admins = [(name, body) for name, body in blocks
              if re.search(r'^  route-target export \d+:50400$', body, re.M)]
    if len(admins) != 1:
        raise ValueError('expected one HBN admin VRF exporting route-target :50400')
    name, body = admins[0]
    if not re.fullmatch(r'vpc_\d+', name):
        raise ValueError('invalid HBN admin VRF name')
    vrfs = re.findall(r'^vrf ' + re.escape(name) + r'\n(.*?)^exit-vrf$',
                      config, re.M | re.S)
    if len(vrfs) != 1:
        raise ValueError('missing HBN admin VRF definition')
    vnis = re.findall(r'^ vni (\d+)$', vrfs[0], re.M)
    if len(vnis) != 1 or not 1 <= int(vnis[0]) <= 16777215:
        raise ValueError('invalid HBN admin VNI')
    hosts = re.findall(r'^ ip route (\S+/32) (vlan\d+)$', vrfs[0], re.M)
    if not hosts:
        raise ValueError('HBN has not installed admin host routes')
    hosts = [(str(ipaddress.IPv4Network(prefix)), interface) for prefix, interface in hosts]
    export = re.findall(r'^  route-target export (\d+:50400)$', body, re.M)
    service = re.findall(r'^  route-target import (\d+:50100)$', body, re.M)
    if len(export) != 1 or len(service) != 1:
        raise ValueError('expected one admin and service route-target pair')
    return {'vni': int(vnis[0]), 'admin_rt': export[0], 'service_rt': service[0],
            'hosts': hosts}


def combine(configs, count):
    if len(configs) != count:
        raise ValueError(f'expected {count} HBN pods, found {len(configs)}')
    result = discover(configs[0])
    hosts = []
    for config in configs:
        item = discover(config)
        if any(item[k] != result[k] for k in ('vni', 'admin_rt', 'service_rt')):
            raise ValueError('HBN pods disagree on admin VNI or route targets')
        hosts.extend(prefix for prefix, interface in item['hosts'])
    if len(set(hosts)) != count:
        raise ValueError('expected one unique admin host route per DPU')
    result['prefixes'] = sorted(set(hosts), key=ipaddress.IPv4Network)
    return result


def return_routes(settings, transit):
    network = ipaddress.IPv4Network(transit)
    if network.prefixlen != 30:
        raise ValueError('provisioning transit must be an IPv4 /30')
    gateway = next(network.hosts())
    return '\n'.join(f'[Route]\nDestination={p}\nGateway={gateway}\n'
                     for p in settings['prefixes'])


def write_script(files):
    # Refuse to silently replace a retained deployment's different allocation.
    lines = ['set -eu']
    for path, contents in files.items():
        target, value = shlex.quote(path), shlex.quote(contents.rstrip())
        lines += [f'if [ -f {target} ] && [ "$(cat {target})" != {value} ]; then',
                  f'  echo "existing admin gateway configuration differs: {path}; migrate it explicitly" >&2',
                  '  exit 1', 'fi']
    for path, contents in files.items():
        lines += [f'mkdir -p {shlex.quote(str(Path(path).parent))}',
                  f"printf '%s\\n' {shlex.quote(contents.rstrip())} > {shlex.quote(path)}"]
    return '\n'.join(lines) + '\n'


def main():
    vm = os.environ.get('VM_BIN', 'vm')
    namespace = os.environ.get('NICO_LOCAL_DPF_NAMESPACE', 'dpf-operator-system')
    def run(args):
        return subprocess.run(args, check=True, text=True, capture_output=True).stdout
    def dpu(*args):
        return run([str(EXAMPLE / 'guest-dpu-kubectl.sh'), '--request-timeout=30s',
                    '-n', namespace, *args])
    def guest(machine, script):
        return run([vm, 'shell', 'nico-local-dpf-' + machine, '--', 'sudo', 'sh', '-ec', script])
    try:
        count = int(os.environ.get('NICO_LOCAL_HOST_COUNT', '2'))
        if not 2 <= count <= 8:
            raise ValueError('host count must be between 2 and 8')
        pods = json.loads(dpu('get', 'pods', '-o', 'json'))['items']
        names = [p['metadata']['name'] for p in pods
                 if not p['metadata'].get('deletionTimestamp') and
                 any(c['name'] == 'doca-hbn' for c in p['spec']['containers'])]
        configs = [dpu('exec', name, '-c', 'doca-hbn', '--', 'vtysh', '-c',
                       'show running-config') for name in names]
        settings = combine(configs, count)
        # The ToR image owns EVPN discovery and all VNI forwarding contexts.
        # This workflow only asks it to reconcile and installs CP return routes.
        guest('tor', 'systemctl start nico-local-evpn-gateway.service\n')
        routes = return_routes(settings, os.environ.get('NICO_LOCAL_PROVISIONING_TRANSIT_CIDR', '10.125.0.0/30'))
        guest('nico', write_script({
            '/etc/systemd/network/05-vm-nico-fabric.network.d/60-nico-admin.conf': routes}) +
            'networkctl reload\nnetworkctl reconfigure nico-vm-fabric\n')
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
        print(f'cannot configure admin service gateway\n  system error: {detail}', file=sys.stderr)
        return 1
    print(f"Admin VNI {settings['vni']} connected to routed services for {count} hosts.")
    return 0


if __name__ == '__main__':
    sys.exit(main())
