#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Isolated real MicroK8s/MetalLB-to-FRR acceptance; always remove test VMs."""
import importlib.util
import json
import os
from pathlib import Path
import platform
import shlex
import subprocess
import sys
import tempfile
import time

import yaml

EXAMPLE = Path(__file__).resolve().parents[2]


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, EXAMPLE / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    work = Path(tempfile.mkdtemp(prefix='nico-service-bgp-'))
    print(f'Artifacts: {work}', flush=True)
    name = 'nico-bgp-test-' + os.urandom(4).hex()
    arch = platform.machine()
    if arch not in ('x86_64', 'aarch64') or not os.access('/dev/kvm', os.R_OK | os.W_OK):
        raise RuntimeError('Native ARM64 or AMD64 with accessible KVM is required')
    # Reuse the actual fabric fixture's mandatory DPU wiring, with no DPU VMs.
    stack = yaml.safe_load((EXAMPLE / 'tests/fabric-routing/vm.yaml').read_text()
                          .replace('FABRIC_TEST_NAME', name)
                          .replace('FABRIC_TEST_IMAGE', 'nico-local-dpf/fabric:latest')
                          .replace('FABRIC_TEST_ARCH', arch))
    stack['vms'] = {name + '-tor': stack['vms'][name + '-tor']}
    stack['vms'][name + '-cp'] = {
        'image': f"library/nico-deps-{'amd64' if arch == 'x86_64' else 'arm64'}:latest",
        'arch': arch, 'accelerator': 'kvm', 'cpu_model': 'host',
        'nics': [{'network': name + '-cp', 'mac': '52:54:00:40:00:fe'}],
        'allow_egress': True, 'wait_ready': True, 'ready_timeout': '15m',
    }
    if arch == 'aarch64':
        for machine in stack['vms'].values():
            machine['firmware'] = '/usr/share/AAVMF/AAVMF_CODE.fd'
    path = work / 'vm.yaml'
    path.write_text(yaml.safe_dump(stack))
    vm = os.environ.get('VM_BIN', 'vm')
    def run(label, args, timeout=180):
        result = subprocess.run(args, text=True, capture_output=True, timeout=timeout)
        (work / (label + '.log')).write_text(result.stdout + result.stderr)
        if result.returncode:
            raise RuntimeError(f'{label} failed: see {work / (label + ".log")}')
        return result.stdout
    def guest(role, label, script, timeout=180):
        return run(label, [vm, 'shell', name + '-' + role, '--', 'sudo', '-n', 'bash', '-ec', script], timeout)
    def apply(label, items):
        return guest('cp', label, "printf '%s\\n' " + shlex.quote(json.dumps({'apiVersion': 'v1', 'kind': 'List', 'items': items})) + ' | /snap/bin/microk8s kubectl apply -f -')
    bgp = load('bgp', 'configure-service-bgp.py')
    verifier = load('verifier', 'verify-service-bgp.py')
    try:
        run('up', [vm, 'stack', '-f', str(path), 'up'], 1200)
        print('Test VMs ready', flush=True)
        guest('tor', 'tor-transit', "mkdir -p /etc/systemd/network/05-nico-cp-uplink.network.d; printf '[Network]\\nAddress=10.125.0.1/30\\n' > /etc/systemd/network/05-nico-cp-uplink.network.d/50-test.conf; networkctl reload; networkctl reconfigure cp-uplink")
        guest('cp', 'cp-transit', "printf '[Match]\\nMACAddress=52:54:00:40:00:fe\\n[Network]\\nAddress=10.125.0.2/30\\n' > /etc/systemd/network/04-test-transit.network; networkctl reload; networkctl reconfigure $(basename $(dirname $(grep -l 52:54:00:40:00:fe /sys/class/net/*/address)))")
        for attempt in range(1, 4):
            try:
                guest('cp', f'enable-metallb-{attempt}', '/snap/bin/microk8s enable metallb:192.168.49.200-192.168.49.230', 600)
                break
            except RuntimeError as error:
                if attempt == 3:
                    raise
                print(f'warning: {error}; retrying addon initialization in 5 seconds', flush=True)
                time.sleep(5)
        pools = [{'apiVersion': 'metallb.io/v1beta1', 'kind': 'IPAddressPool',
                  'metadata': {'name': pool, 'namespace': 'metallb-system'},
                  'spec': {'addresses': [addresses], 'autoAssign': False}}
                 for pool, addresses in [('vip-pool-internal', '192.168.49.200-192.168.49.220'),
                                         ('vip-pool-external', '192.168.49.221-192.168.49.230')]]
        guest('cp', 'remove-addon-pool', '/snap/bin/microk8s kubectl delete ipaddresspool default-addresspool -n metallb-system --ignore-not-found')
        apply('pools', pools)
        pids = guest('tor', 'pids-before', 'pgrep -x zebra; pgrep -x bgpd')
        bgp.configure(vm, name + '-tor', name + '-cp', '10.125.0.0/30')
        bgp.configure(vm, name + '-tor', name + '-cp', '10.125.0.0/30')
        if guest('tor', 'pids-after', 'pgrep -x zebra; pgrep -x bgpd') != pids:
            raise RuntimeError('configuring service BGP restarted FRR')
        deployment = {'apiVersion': 'apps/v1', 'kind': 'Deployment', 'metadata': {'name': 'bgp-http'},
                      'spec': {'replicas': 1, 'selector': {'matchLabels': {'app': 'bgp-http'}},
                               'template': {'metadata': {'labels': {'app': 'bgp-http'}},
                                            'spec': {'containers': [{'name': 'http', 'image': 'nginx:1.27'}]}}}}
        services = [{'apiVersion': 'v1', 'kind': 'Service', 'metadata': {'name': 'bgp-' + suffix},
                     'spec': {'type': 'LoadBalancer', 'loadBalancerIP': address,
                              'selector': {'app': 'bgp-http'}, 'ports': [{'port': 80, 'targetPort': 80}]}}
                    for suffix, address in [('internal', '192.168.49.210'), ('external', '192.168.49.225')]]
        apply('http', [deployment, *services])
        guest('cp', 'http-ready', '/snap/bin/microk8s kubectl rollout status deployment/bgp-http --timeout=180s', 200)
        for stage in ('initial', 'after-frr-restart', 'after-networkd-restart'):
            if stage == 'after-frr-restart':
                guest('tor', stage, 'systemctl restart nico-local-fabric')
            if stage == 'after-networkd-restart':
                guest('tor', stage, 'systemctl restart systemd-networkd')
                guest('cp', stage + '-cp', 'systemctl restart systemd-networkd')
            verifier.verify(vm, name + '-tor', name + '-cp', '10.125.0.0/30')
            guest('tor', stage + '-http', 'curl --fail --max-time 10 http://192.168.49.210/ >/dev/null; curl --fail --max-time 10 http://192.168.49.225/ >/dev/null')
            print(f'PASS: {stage}: HTTP through both service routes', flush=True)
        # Ask the real speaker to advertise an extra pool outside the allowlist.
        # A received-but-denied counter proves this is filtering, not a missing advertisement.
        rogue_pool = {'apiVersion': 'metallb.io/v1beta1', 'kind': 'IPAddressPool',
                      'metadata': {'name': 'outside', 'namespace': 'metallb-system'},
                      'spec': {'addresses': ['192.0.2.99/32'], 'autoAssign': False}}
        rogue_ad = {'apiVersion': 'metallb.io/v1beta1', 'kind': 'BGPAdvertisement',
                    'metadata': {'name': 'outside', 'namespace': 'metallb-system'},
                    'spec': {'ipAddressPools': ['outside'], 'peers': ['nico-tor']}}
        rogue_service = json.loads(json.dumps(services[0]))
        rogue_service['metadata']['name'] = 'outside'
        rogue_service['spec']['loadBalancerIP'] = '192.0.2.99'
        apply('outside-pool', [rogue_pool, rogue_ad, rogue_service])
        deadline = time.monotonic() + 90
        while True:
            neighbor = json.loads(guest('tor', 'filter-neighbor', "vtysh -c 'show bgp neighbors 10.125.0.2 json'"))
            # FRR reports denied incoming updates separately from accepted prefixes.
            statistics = neighbor['10.125.0.2'].get('prefixStats', {})
            if statistics.get('inboundFiltered', 0):
                break
            if time.monotonic() >= deadline:
                raise RuntimeError('FRR did not report filtering the outside-pool advertisement')
            time.sleep(2)
        routes = json.loads(guest('tor', 'filter-routes', 'ip -j -4 route show proto bgp'))
        if any(r['dst'].removesuffix('/32') == '192.0.2.99' for r in routes):
            raise RuntimeError('ToR accepted a service route outside the configured pools')
        print('PASS: FRR rejected the outside-pool advertisement', flush=True)
        guest('cp', 'withdraw', '/snap/bin/microk8s kubectl delete service bgp-internal')
        deadline = time.monotonic() + 90
        while True:
            routes = json.loads(guest('tor', 'withdraw-routes', 'ip -j -4 route show proto bgp'))
            if not any(r['dst'].removesuffix('/32') == '192.168.49.210' for r in routes):
                break
            if time.monotonic() >= deadline:
                raise RuntimeError('deleted service route was not withdrawn')
            time.sleep(2)
        print('PASS: service deletion withdraws its BGP route', flush=True)
    finally:
        try:
            guest('cp', 'cp-diagnostics', "ip -4 address; ip -4 route; /snap/bin/microk8s kubectl --request-timeout=20s get pods -A; journalctl -u snap.microk8s.daemon-kubelite --no-pager -n 60")
        except (RuntimeError, subprocess.SubprocessError) as error:
            print(f'warning: diagnostic capture failed: {error}', flush=True)
        try:
            guest('tor', 'tor-diagnostics', "journalctl -u frr --no-pager -n 100; if test -f /var/log/frr/frr-reload.log; then cat /var/log/frr/frr-reload.log; fi; vtysh -c 'show bgp summary json'; cat /etc/frr/frr.conf")
        except (RuntimeError, subprocess.SubprocessError) as error:
            print(f'warning: diagnostic capture failed: {error}', flush=True)
        run('down', [vm, 'stack', '-f', str(path), 'down', '--force'], 300)
        print('Removed isolated BGP test stack', flush=True)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'Service BGP acceptance failed\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
