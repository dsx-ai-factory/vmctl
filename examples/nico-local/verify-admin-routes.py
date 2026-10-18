#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Wait for installed admin routes in both directions before Scout allocation.

This is a routing and service readiness check, not a synthetic host dataplane
probe: HBN's VRF loopback does not share the host's return route.
"""
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import subprocess
import sys
import time

EXAMPLE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('admin_gateway', EXAMPLE / 'configure-admin-gateway.py')
gateway = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gateway)


def require_route(routes, address, **expected):
    matches = [r for r in routes if r.get('dst', '').removesuffix('/32') == address
               and r.get('type', 'unicast') == 'unicast'
               and not {'dead', 'linkdown'} & set(r.get('flags', []))
               and all(r.get(k) == v for k, v in expected.items())]
    if not matches:
        raise ValueError(f'missing installed route to {address}; expected {expected}; observed {routes}')


def wait_ready(check, timeout=240, stable_seconds=10, clock=time.monotonic, sleep=time.sleep):
    deadline = clock() + timeout
    stable_since = None
    last_error = None
    while True:
        try:
            if clock() >= deadline:
                raise TimeoutError(f'admin routing readiness deadline elapsed; last failure: {last_error}') from last_error
            check(deadline)
        except (ValueError, subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            stable_since = None
            last_error = error
            detail = error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
            print(f'Admin route readiness pending: {detail}', file=sys.stderr, flush=True)
            if clock() >= deadline:
                raise TimeoutError(f'admin routing did not converge within {timeout}s: {detail}') from error
        else:
            now = clock()
            if stable_since is None:
                stable_since = now
            if now >= deadline:
                raise TimeoutError('admin routes did not remain stable before the deadline')
            if now - stable_since >= stable_seconds:
                return
        sleep(2)


def verify():
    vm = os.environ.get('VM_BIN', 'vm')
    namespace = os.environ.get('NICO_LOCAL_DPF_NAMESPACE', 'dpf-operator-system')
    transit = ipaddress.IPv4Network(os.environ.get('NICO_LOCAL_PROVISIONING_TRANSIT_CIDR', '10.125.0.0/30'))
    if transit.prefixlen != 30:
        raise ValueError('provisioning transit must be an IPv4 /30')
    tor_ip, cp_ip = str(transit.network_address + 1), str(transit.network_address + 2)
    deadline = 0.0
    def run(args):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError('admin routing readiness deadline elapsed')
        return subprocess.run(args, check=True, capture_output=True, text=True,
                              timeout=min(35, remaining)).stdout
    def guest(name, *args):
        return run([vm, 'shell', 'nico-local-dpf-' + name, '--', 'sudo', '-n', *args])
    def dpu(*args):
        return run([str(EXAMPLE / 'guest-dpu-kubectl.sh'), '--request-timeout=20s', '-n', namespace, *args])
    def check(attempt_deadline):
        nonlocal deadline
        deadline = attempt_deadline
        pods = json.loads(dpu('get', 'pods', '-o', 'json'))['items']
        names = [p['metadata']['name'] for p in pods
                 if not p['metadata'].get('deletionTimestamp') and
                 any(c['name'] == 'doca-hbn' and c.get('ready')
                     for c in p.get('status', {}).get('containerStatuses', []))]
        configs = [dpu('exec', n, '-c', 'doca-hbn', '--', 'vtysh', '-c', 'show running-config') for n in names]
        settings = gateway.combine(configs)
        services = json.loads(guest('nico', '/snap/bin/microk8s', 'kubectl', '--request-timeout=20s',
                                    'get', 'svc', '-n', 'nico-system', '-o', 'json'))['items']
        required = ('nico-pxe-external', 'unbound-external-udp', 'nico-api-external')
        vips = {}
        for name in required:
            matches = [s for s in services if s['metadata']['name'] == name]
            if len(matches) != 1:
                raise ValueError(f'missing required service {name}')
            addresses = matches[0].get('status', {}).get('loadBalancer', {}).get('ingress', [])
            if not addresses or not addresses[0].get('ip'):
                raise ValueError(f'service {name} is waiting for a LoadBalancer address')
            vips[name] = str(ipaddress.IPv4Address(addresses[0]['ip']))
        tor_routes = json.loads(guest('tor', 'ip', '-j', '-4', 'route', 'show'))
        cp_routes = json.loads(guest('nico', 'ip', '-j', '-4', 'route', 'show'))
        for prefix in settings['prefixes']:
            host = prefix.removesuffix('/32')
            require_route(tor_routes, host, dev='nbr' + str(settings['vni']), protocol='bgp')
            require_route(cp_routes, host, gateway=tor_ip, dev='nico-vm-fabric')
        for vip in vips.values():
            require_route(tor_routes, vip, gateway=cp_ip, dev='cp-uplink')
        for name, config in zip(names, configs):
            vrf = 'vpc_' + str(gateway.discover(config)['vni'])
            routes = json.loads(dpu('exec', name, '-c', 'doca-hbn', '--', 'ip', '-j', '-4', 'route', 'show', 'vrf', vrf))
            for vip in vips.values():
                require_route(routes, vip, protocol='bgp')
        arch = os.environ.get('NICO_LOCAL_HOST_ARCH', 'x86_64')
        if arch not in ('aarch64', 'x86_64'):
            raise ValueError('unsupported host architecture')
        url = f"http://{vips['nico-pxe-external']}:8080/public/blobs/internal/{arch}/ipxe.efi"
        # Use the routed transit, never the control-plane's OOB interface.
        guest('tor', 'curl', '--fail', '--silent', '--show-error', '--noproxy', '*',
              '--interface', tor_ip, '--connect-timeout', '3', '--max-time', '10',
              '--range', '0-15', '--output', '/dev/null', url)
    wait_ready(check)
    print('Admin routes stable: DPU service routes, ToR host returns, '
          'control-plane returns, and routed PXE HTTP fetch passed.')


if __name__ == '__main__':
    try:
        verify()
    except (OSError, ValueError, KeyError, IndexError, subprocess.SubprocessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
        print(f'cannot verify admin routes\n  system error: {detail}', file=sys.stderr)
        sys.exit(1)
