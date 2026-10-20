#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
"""Read-only startup and health contract for the packaged NICo controller."""
import json
from pathlib import Path
import subprocess
import sys
import time

EXPECTED = {('nico-system', name) for name in
            ('nico-api', 'nico-pxe', 'nico-dhcp', 'nico-bmc-proxy', 'nico-local-dhcp-relay')}
EXPECTED.add(('nico-rest', 'nico-rest-api'))


def command(argv, timeout=8):
    return subprocess.run(argv, check=True, capture_output=True, text=True, timeout=timeout).stdout


def check():
    for name in ('nico-initialized', 'nico-local-control-plane-prepared', 'nico-local-provisioned'):
        if not Path('/var/lib/vm/' + name).is_file():
            raise RuntimeError('initialization is incomplete: ' + name)
    for path in ('/var/lib/vm/nico-cert-refresh', '/var/lib/vm/nico-configuration-pending'):
        if Path(path).exists():
            raise RuntimeError('startup configuration is incomplete: ' + path)
    if not Path('/var/lib/vm/nico-last-cert-refresh').is_dir():
        raise RuntimeError('certificate refresh history is missing')
    if not Path('/run/vm-nico-control-plane-ready').is_file():
        raise RuntimeError('image readiness has not been published')
    boot = json.loads(command(['cloud-init', 'status', '--format=json'], timeout=3))
    if boot.get('status') != 'done':
        raise RuntimeError('cloud-init has not completed successfully')
    certs = Path('/var/snap/microk8s/current/certs')
    if any(time.time() - (certs / name).stat().st_mtime < 30
           for name in ('server.crt', 'front-proxy-client.crt')):
        raise RuntimeError('certificates changed within the last 30 seconds')
    entered = int(command(['systemctl', 'show', 'snap.microk8s.daemon-kubelite.service',
                           '-p', 'ActiveEnterTimestampMonotonic', '--value'], timeout=3).strip()) / 1000000
    uptime = float(Path('/proc/uptime').read_text().split()[0])
    if entered <= 0 or uptime - entered < 30:
        raise RuntimeError('Kubernetes has not been stable for 30 seconds')
    kube = ['/snap/bin/microk8s', 'kubectl', '--request-timeout=5s']
    if command(kube + ['get', '--raw=/readyz']).strip() != 'ok':
        raise RuntimeError('Kubernetes API is not ready')
    items = json.loads(command(kube + ['get', 'deployments', '-A', '-o', 'json']))['items']
    workloads = {(item['metadata']['namespace'], item['metadata']['name']): item for item in items}
    for key in sorted(EXPECTED):
        item = workloads.get(key, {})
        replicas = item.get('spec', {}).get('replicas', 0)
        status = item.get('status', {})
        if replicas < 1 or status.get('observedGeneration', 0) < item.get('metadata', {}).get('generation', 1) or any(
                status.get(field, 0) != replicas for field in ('readyReplicas', 'updatedReplicas', 'availableReplicas')):
            raise RuntimeError('deployment is not ready: ' + '/'.join(key))
    links = json.loads(command(['ip', '-j', '-4', 'address', 'show', 'dev', 'nico-vm-oob'], timeout=3))
    if not any(address.get('local') == '192.168.50.250' and address.get('prefixlen') == 24
               for link in links for address in link.get('addr_info', [])):
        raise RuntimeError('NICo OOB address 192.168.50.250/24 is missing')
    # Recheck markers after observations; a repair may have started meanwhile.
    if any(Path(path).exists() for path in ('/var/lib/vm/nico-configuration-pending', '/var/lib/vm/nico-cert-refresh')) or not Path('/run/vm-nico-control-plane-ready').is_file():
        raise RuntimeError('readiness changed during inspection')


if __name__ == '__main__':
    try:
        check()
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError) as error:
        print('NICo controller is not ready: ' + str(error), file=sys.stderr)
        sys.exit(1)
    print('NICo controller initialization, discovery services, and OOB network are ready')
