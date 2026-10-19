#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Prevent inherited host DNS searches delaying qualified NICo service names."""
import argparse
import json
from pathlib import Path
import subprocess
import sys
import time


def kubernetes(argv, *, timeout=45, capture_output=False, text=True, check=True):
    """Tolerate bootstrap API restarts without retrying rejected mutations."""
    deadline = time.monotonic() + 180
    transient = ('connection refused', 'connection reset by peer', 'unexpected eof',
                 'tls handshake timeout', 'i/o timeout', 'serviceunavailable',
                 'server is currently unable to handle the request')
    while True:
        try:
            result = subprocess.run(argv, capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            if time.monotonic() >= deadline:
                raise RuntimeError('NICo Kubernetes API did not recover within 180 seconds') from None
        else:
            if result.returncode == 0:
                if not capture_output and result.stdout:
                    print(result.stdout, end='', flush=True)
                return result
            if not any(message in (result.stderr or '').lower() for message in transient):
                result.check_returncode()
            if time.monotonic() >= deadline:
                raise RuntimeError('NICo Kubernetes API did not recover within 180 seconds')
        print('Waiting for NICo Kubernetes API during bootstrap', flush=True)
        time.sleep(5)


def runtime_dns_link(links):
    matches = [link['ifname'] for link in links
               if link.get('address') == '52:54:00:12:34:56'
               and any(a.get('local') == '10.0.2.15' for a in link.get('addr_info', []))]
    if len(matches) > 1:
        raise RuntimeError('Multiple interfaces match the VM runtime egress network')
    return matches[0] if matches else None


def configure_runtime_dns():
    # The VM user-mode network exposes DNS at .3; .2 is its gateway only.
    links = json.loads(subprocess.run(['ip', '-j', 'address'], check=True,
        capture_output=True, text=True, timeout=30).stdout)
    interface = runtime_dns_link(links)
    if not interface or not Path('/run/systemd/network/10-netplan-runtime.network').exists():
        return
    path = Path('/etc/systemd/network/10-netplan-runtime.network.d/50-nico-dns.conf')
    desired = '[Network]\nDNS=\nDNS=10.0.2.3\nDomains=\n\n[DHCPv4]\nUseDNS=no\nUseDomains=no\n'
    if path.exists() and path.read_text() == desired:
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(desired)
    for command in (['networkctl', 'reload'], ['networkctl', 'reconfigure', interface],
                    ['resolvectl', 'flush-caches']):
        subprocess.run(command, check=True, timeout=30)
    # CoreDNS inherits upstream resolvers when its pod starts.
    kubernetes(['/snap/bin/microk8s', 'kubectl', '-n', 'kube-system',
                    'rollout', 'restart', 'deployment/coredns'], check=True, timeout=45)


def dns_patch(spec, namespace='nico-system', server='10.152.183.10'):
    config = dict(spec.get('dnsConfig', {}))
    options = [item for item in config.get('options', []) if item['name'] != 'ndots']
    options.append({'name': 'ndots', 'value': '2'})
    config['options'] = options
    config['nameservers'] = [server]
    config['searches'] = [namespace + '.svc.cluster.local', 'svc.cluster.local', 'cluster.local']
    return {'spec': {'template': {'spec': {'dnsPolicy': 'None', 'dnsConfig': config}}}}



def workload_patch(spec, namespace, name, server='10.152.183.10'):
    result = dns_patch(spec, namespace, server)
    if namespace == 'dpf-operator-system' and name == 'argo-cd-argocd-repo-server':
        # The full probe performs a TLS/gRPC self-check. On this lab it succeeds
        # in about four seconds, exceeding the upstream one-second deadline.
        containers = []
        for original in spec.get('containers', []):
            container = dict(original)
            if container['name'] == 'repo-server' and 'livenessProbe' in container:
                probe = dict(container['livenessProbe'])
                probe['timeoutSeconds'] = max(10, probe.get('timeoutSeconds', 1))
                container['livenessProbe'] = probe
            containers.append(container)
        result['spec']['template']['spec']['containers'] = containers
    return result


def needs_dns_configuration(namespace, name):
    return namespace in ('nico-system', 'nico-rest', 'flow', 'temporal') or (
        namespace == 'dpf-operator-system' and name == 'argo-cd-argocd-repo-server')


def cached_dpf_containers(spec, cached):
    """Use bundled DPF control-plane images without a registry refresh."""
    return [{'name': c['name'], 'imagePullPolicy': 'IfNotPresent'}
            for c in spec.get('containers', [])
            if c.get('imagePullPolicy') == 'Always' and c['image'] in cached]


def guest():
    base = ['/snap/bin/microk8s', 'kubectl', '--request-timeout=30s']
    deadline = time.monotonic() + 600
    while True:
        result = kubernetes(base + ['get', 'deployments,statefulsets', '-A', '-o', 'json'],
                                capture_output=True, text=True, timeout=45)
        if result.returncode == 0:
            workloads = json.loads(result.stdout)
            if any(item['metadata']['name'] == 'nico-api' for item in workloads['items']):
                break
        if time.monotonic() >= deadline:
            raise RuntimeError('NICo workload API was not available within 10 minutes')
        print('Waiting for NICo workloads before configuring DNS', flush=True)
        time.sleep(10)
    configure_runtime_dns()
    server = json.loads(kubernetes(base + ['-n', 'kube-system', 'get', 'service', 'kube-dns', '-o', 'json'],
        check=True, capture_output=True, text=True, timeout=45).stdout)['spec']['clusterIP']
    for item in workloads['items']:
        meta = item['metadata']
        namespace, name = meta['namespace'], meta['name']
        spec = item['spec']['template']['spec']
        if namespace == 'dpf-operator-system' and name in ('kamaji', 'carbide-dpf-cluster'):
            cached = set(subprocess.run(['/snap/bin/microk8s', 'ctr', 'images', 'ls', '-q'],
                check=True, capture_output=True, text=True, timeout=45).stdout.splitlines())
            containers = cached_dpf_containers(spec, cached)
            if containers:
                kubernetes(base + ['-n', namespace, 'patch', item['kind'], name,
                    '--type=strategic', '-p', json.dumps({'spec': {'template': {'spec': {
                        'containers': containers}}}})], check=True, timeout=45)
        if not needs_dns_configuration(namespace, name):
            continue
        patch = workload_patch(spec, namespace, name, server)
        if all(spec.get(key) == value for key, value in patch['spec']['template']['spec'].items()):
            continue
        kubernetes(base + ['-n', namespace, 'patch', item['kind'], name,
                               '--type=merge', '-p', json.dumps(patch)], check=True, timeout=45)

    # Ordered StatefulSet rollouts can stall behind unhealthy pods created
    # before this repair. Replace only site-agent pods with the old DNS config.
    agents = json.loads(kubernetes(base + ['-n', 'nico-rest', 'get', 'pods', '-o', 'json'],
        check=True, capture_output=True, text=True, timeout=45).stdout)
    for pod in agents['items']:
        if not any(owner.get('kind') == 'StatefulSet' and owner.get('name') == 'nico-rest-site-agent'
                   for owner in pod['metadata'].get('ownerReferences', [])):
            continue
        desired = dns_patch(pod['spec'], 'nico-rest', server)['spec']['template']['spec']
        if pod['spec'].get('dnsPolicy') != 'None' or pod['spec'].get('dnsConfig') != desired['dnsConfig']:
            kubernetes(base + ['-n', 'nico-rest', 'delete', 'pod', pod['metadata']['name'],
                                   '--wait=false', '--ignore-not-found'], check=True, timeout=45)


def resume_boot():
    deadline = time.monotonic() + 1200
    while time.monotonic() < deadline:
        result = subprocess.run(['cloud-init', 'status', '--format=json'],
                                capture_output=True, text=True, timeout=30)
        status = json.loads(result.stdout)['status']
        if status != 'running':
            break
        print('Waiting for NICo first-boot setup', flush=True)
        time.sleep(20)
    else:
        raise RuntimeError('NICo first-boot setup did not finish within 20 minutes')
    if Path('/run/vm-nico-control-plane-ready').exists():
        print('NICo first-boot setup is ready', flush=True)
        return
    if status != 'error':
        # restore-ready runs after cloud-final and clears the marker while it
        # revalidates. Observe that transition without rerunning first boot.
        deadline = time.monotonic() + 300
        while time.monotonic() < deadline:
            if Path('/run/vm-nico-control-plane-ready').exists():
                print('NICo readiness revalidation passed', flush=True)
                return
            print('Waiting for NICo readiness revalidation', flush=True)
            time.sleep(5)
        raise RuntimeError('NICo readiness marker was not published within 300 seconds; '
                           'inspect vm-nico-restore-ready.service and cloud-final.service')
    print('Retrying failed NICo first boot once after DNS repair', flush=True)
    import os
    fd = os.open('/var/log/nico-netris-resume.log', os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.fchmod(fd, 0o600)
    with os.fdopen(fd, 'w') as output:
        result = subprocess.run(['/usr/local/libexec/vm-first-boot'],
                                stdout=output, stderr=subprocess.STDOUT, timeout=1800)
    if result.returncode:
        raise RuntimeError('NICo first-boot retry failed; inspect /var/log/nico-netris-resume.log in the guest')
    if not Path('/run/vm-nico-control-plane-ready').exists():
        raise RuntimeError('NICo first-boot retry did not publish readiness')
    print('NICo first-boot retry passed', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--machine', default='nico-netris-demo-nico')
    parser.add_argument('--guest', action='store_true')
    parser.add_argument('--resume-first-boot', action='store_true')
    args = parser.parse_args()
    if args.guest:
        guest()
        if args.resume_first_boot:
            resume_boot()
    else:
        subprocess.run(['vm', 'shell', args.machine, '--', 'sudo', 'python3', '-', '--guest'] +
                       (['--resume-first-boot'] if args.resume_first_boot else []),
                       input=Path(__file__).read_text(), text=True, check=True, timeout=3900)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'NICo DNS configuration failed: {error}', file=sys.stderr)
        sys.exit(1)
