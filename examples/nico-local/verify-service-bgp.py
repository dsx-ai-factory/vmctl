#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Verify established MetalLB peering and installed service routes on the ToR."""
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import subprocess
import sys
import time


def verify(vm, tor, control, transit, timeout=120):
    network = ipaddress.IPv4Network(transit)
    if network.prefixlen != 30:
        raise ValueError('provisioning transit must be an IPv4 /30')
    peer = str(network.network_address + 2)
    def run(machine, *args):
        return subprocess.run([vm, 'shell', machine, '--', 'sudo', '-n', *args],
                              check=True, text=True, capture_output=True).stdout
    services = json.loads(run(control, '/snap/bin/microk8s', 'kubectl', '--request-timeout=30s',
                              'get', 'services', '-A', '-o', 'json'))
    pools = json.loads(run(control, '/snap/bin/microk8s', 'kubectl', '--request-timeout=30s',
                          'get', 'ipaddresspools', '-n', 'metallb-system', '-o', 'json'))
    # Keep pool parsing shared with the FRR configuration generator.
    spec = importlib.util.spec_from_file_location('service_frr', Path(__file__).parent / 'fabric/service-bgp.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    allowed = module.prefixes(pools)
    expected = {entry['ip'] for service in services['items']
                for entry in service.get('status', {}).get('loadBalancer', {}).get('ingress', [])
                if 'ip' in entry and any(ipaddress.ip_address(entry['ip']) in prefix for prefix in allowed)}
    if not expected:
        raise ValueError('no allocated LoadBalancer service IPs in the configured pools')
    deadline = time.monotonic() + timeout
    while True:
        summary = json.loads(run(tor, 'vtysh', '-c', 'show bgp ipv4 unicast summary json'))
        state = summary.get('peers', {}).get(peer, {}).get('state')
        routes = json.loads(run(tor, 'ip', '-j', '-4', 'route', 'show', 'proto', 'bgp'))
        installed = {r['dst'].removesuffix('/32') for r in routes
                     if r.get('gateway') == peer or any(n.get('gateway') == peer for n in r.get('nexthops', []))}
        if state == 'Established' and expected <= installed:
            print(f'PASS: MetalLB peer {peer} established; {len(expected)} service routes installed via transit', flush=True)
            return expected
        if time.monotonic() >= deadline:
            raise ValueError(f'MetalLB convergence timed out; peer state: {state}; missing service routes: {sorted(expected - installed)}')
        time.sleep(2)


if __name__ == '__main__':
    try:
        verify(os.environ.get('VM_BIN', 'vm'), 'nico-local-dpf-tor', 'nico-local-dpf-nico',
               os.environ.get('NICO_LOCAL_PROVISIONING_TRANSIT_CIDR', '10.125.0.0/30'))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) and error.stderr else str(error)
        print(f'cannot verify service BGP\n  system error: {detail.strip()}', file=sys.stderr)
        sys.exit(1)
