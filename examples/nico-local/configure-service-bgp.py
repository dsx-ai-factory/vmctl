#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Connect the single-node MicroK8s MetalLB speaker to the ToR transit peer."""
import ipaddress
import json
import os
import shlex
import subprocess
import sys


def resources(transit, hostname):
    network = ipaddress.IPv4Network(transit)
    if network.prefixlen != 30:
        raise ValueError('provisioning transit must be an IPv4 /30')
    tor, control = map(str, network.hosts())
    metadata = {'name': 'nico-tor', 'namespace': 'metallb-system'}
    selector = [{'matchLabels': {'kubernetes.io/hostname': hostname}}]
    return {'apiVersion': 'v1', 'kind': 'List', 'items': [
        {'apiVersion': 'metallb.io/v1beta2', 'kind': 'BGPPeer',
         'metadata': metadata, 'spec': {'myASN': 64512, 'peerASN': 65000,
          'peerAddress': tor, 'sourceAddress': control, 'nodeSelectors': selector}},
        {'apiVersion': 'metallb.io/v1beta1', 'kind': 'BGPAdvertisement',
         'metadata': metadata, 'spec': {'ipAddressPools': ['vip-pool-internal', 'vip-pool-external'],
          'peers': ['nico-tor'], 'aggregationLength': 32, 'nodeSelectors': selector}},
    ]}


def configure(vm, tor_machine, control_machine, transit):
    def kube(*args):
        return subprocess.run([vm, 'shell', control_machine, '--', 'sudo', '-n',
                               '/snap/bin/microk8s', 'kubectl', '--request-timeout=30s', *args],
                              check=True, text=True, capture_output=True, timeout=40).stdout
    nodes = json.loads(kube('get', 'nodes', '-o', 'json'))['items']
    if len(nodes) != 1:
        raise ValueError('service BGP requires the single-node control-plane cluster')
    manifest = resources(transit, nodes[0]['metadata']['labels']['kubernetes.io/hostname'])
    pools = json.loads(kube('get', 'ipaddresspools', '-n', 'metallb-system', '-o', 'json'))
    pools = {'items': [{'metadata': {'name': p['metadata']['name']},
                        'spec': {'addresses': p['spec']['addresses']}} for p in pools['items']]}
    payload = json.dumps(manifest)
    apply = f"printf '%s\\n' {shlex.quote(payload)} | /snap/bin/microk8s kubectl --request-timeout=30s apply -f -"
    # Validate against the actual CRDs before modifying FRR.
    subprocess.run([vm, 'shell', control_machine, '--', 'sudo', '-n', 'sh', '-ec',
                    apply + ' --dry-run=server'], check=True, timeout=150)
    subprocess.run([vm, 'shell', tor_machine, '--', 'sudo', '-n',
                    '/usr/local/libexec/nico-local-service-bgp',
                    manifest['items'][0]['spec']['sourceAddress'], json.dumps(pools)], check=True, timeout=150)
    subprocess.run([vm, 'shell', control_machine, '--', 'sudo', '-n', 'sh', '-ec', apply], check=True, timeout=150)


if __name__ == '__main__':
    try:
        configure(os.environ.get('VM_BIN', 'vm'), 'nico-local-dpf-tor', 'nico-local-dpf-nico',
                  os.environ.get('NICO_LOCAL_PROVISIONING_TRANSIT_CIDR', '10.125.0.0/30'))
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) and error.stderr else str(error)
        print(f'cannot configure service BGP\n  system error: {detail.strip()}', file=sys.stderr)
        sys.exit(1)
    print('MetalLB service BGP configured; verify convergence with verify-service-bgp.py.')
