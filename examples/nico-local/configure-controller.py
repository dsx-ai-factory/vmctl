#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Prevent inherited host DNS searches delaying qualified NICo service names."""
import argparse
import fcntl
from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import time


execution_deadline = None


def execute(argv, **kwargs):
    if execution_deadline is not None:
        remaining = execution_deadline - time.monotonic()
        if remaining <= 0:
            raise RuntimeError('NICo startup configuration exceeded its one-hour deadline')
        kwargs['timeout'] = min(kwargs.get('timeout', remaining), remaining)
    return subprocess.run(argv, **kwargs)


def kubernetes(argv, *, timeout=45, capture_output=False, text=True, check=True):
    """Allow three retries while the controller is bootstrapping."""
    for attempt in range(4):
        try:
            result = execute(argv, capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired as error:
            cause = error
            detail = f'command timed out after {timeout} seconds'
        else:
            if result.returncode == 0:
                if not capture_output and result.stdout:
                    print(result.stdout, end='', flush=True)
                return result
            cause = subprocess.CalledProcessError(result.returncode, argv,
                                                  output=result.stdout, stderr=result.stderr)
            detail = (result.stderr or '').strip() or f'command exited with status {result.returncode}'
        if attempt == 3:
            raise RuntimeError('NICo Kubernetes command failed after 4 attempts\n'
                               '  system error: ' + detail) from cause
        print(f'NICo Kubernetes command failed; retry {attempt + 1}/3 in 5 seconds\n'
              f'  system error: {detail}', flush=True)
        time.sleep(5)


def runtime_dns_link(links):
    matches = [link['ifname'] for link in links
               if link.get('address') == '52:54:00:12:34:56'
               and any(a.get('local') == '10.0.2.15' for a in link.get('addr_info', []))]
    if len(matches) > 1:
        raise RuntimeError('Multiple interfaces match the VM runtime egress network')
    return matches[0] if matches else None


def configure_runtime_dns():
    # Runtime DHCP supplies the DNS proxy address; it varies by network backend.
    links = json.loads(execute(['ip', '-j', 'address'], check=True,
        capture_output=True, text=True, timeout=30).stdout)
    interface = runtime_dns_link(links)
    if not interface or not Path('/run/systemd/network/10-netplan-runtime.network').exists():
        return
    path = Path('/etc/systemd/network/10-netplan-runtime.network.d/50-nico-dns.conf')
    desired = '[Network]\nDNS=\nDomains=\n\n[DHCPv4]\nUseDNS=yes\nUseDomains=no\n'
    if path.exists() and path.read_text() == desired:
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(desired)
    for command in (['networkctl', 'reload'], ['networkctl', 'reconfigure', interface],
                    ['resolvectl', 'flush-caches']):
        execute(command, check=True, timeout=30)
    # CoreDNS inherits upstream resolvers when its pod starts.
    kubernetes(['/snap/bin/microk8s', 'kubectl', '-n', 'kube-system',
                    'rollout', 'restart', 'deployment/coredns'], check=True, timeout=45)


def configure_recursive_dns(base, server):
    """Send tenant recursive DNS through the controller's current DNS service."""
    config = json.loads(kubernetes(base + ['-n', 'nico-system', 'get', 'configmap',
        'unbound-local-config', '-o', 'json'], capture_output=True).stdout)
    desired = 'forward-zone:\n    name: .\n    forward-addr: ' + server + '\n'
    if config.get('data', {}).get('forwarders.conf') == desired:
        return
    kubernetes(base + ['-n', 'nico-system', 'patch', 'configmap', 'unbound-local-config',
        '--type=merge', '-p', json.dumps({'data': {'forwarders.conf': desired}})])
    kubernetes(base + ['-n', 'nico-system', 'rollout', 'restart', 'deployment/nico-unbound'])
    kubernetes(base + ['-n', 'nico-system', 'rollout', 'status', 'deployment/nico-unbound',
        '--timeout=180s'], timeout=200)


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
        try:
            result = execute(base + ['get', 'deployments,statefulsets', '-A', '-o', 'json'],
                                    capture_output=True, text=True, timeout=45)
        except subprocess.TimeoutExpired:
            result = None
        if result is not None and result.returncode == 0:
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
    configure_recursive_dns(base, server)
    for item in workloads['items']:
        meta = item['metadata']
        namespace, name = meta['namespace'], meta['name']
        spec = item['spec']['template']['spec']
        if namespace == 'dpf-operator-system' and name in ('kamaji', 'carbide-dpf-cluster'):
            cached = set(execute(['/snap/bin/microk8s', 'ctr', 'images', 'ls', '-q'],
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
        result = execute(['cloud-init', 'status', '--format=json'],
                                capture_output=True, text=True, timeout=30)
        status = json.loads(result.stdout)['status']
        if status != 'running':
            break
        print('Waiting for NICo first-boot setup', flush=True)
        time.sleep(20)
    else:
        raise RuntimeError('NICo first-boot setup did not finish within 20 minutes')
    if status != 'done' or result.returncode != 0:
        raise RuntimeError(f'NICo first boot did not succeed (status: {status}); '
                           'inspect /var/log/cloud-init-output.log before retrying')
    for name in ('nico-initialized', 'nico-local-control-plane-prepared', 'nico-local-provisioned'):
        if not Path('/var/lib/vm/' + name).exists():
            raise RuntimeError('NICo initialization is incomplete; missing marker: /var/lib/vm/' + name)
    if Path('/var/lib/vm/nico-configuration-pending').exists():
        print('Retrying incomplete example configuration after successful image initialization', flush=True)
        return
    deadline = time.monotonic() + 300
    while time.monotonic() < deadline:
        if Path('/run/vm-nico-control-plane-ready').exists():
            print('NICo initialization and readiness checks passed', flush=True)
            return
        print('Waiting for NICo readiness revalidation', flush=True)
        time.sleep(5)
    raise RuntimeError('NICo readiness marker was not published within 300 seconds; '
                       'inspect vm-nico-restore-ready.service')


def acquire_configuration_lock(lock):
    while True:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return
        except BlockingIOError:
            if execution_deadline is not None and time.monotonic() >= execution_deadline:
                raise RuntimeError('NICo startup configuration exceeded its one-hour deadline while waiting for a lock')
            time.sleep(1)


@contextmanager
def configuration_session():
    # Only one example configuration attempt may modify the controller at a time.
    with Path('/run/lock/vm-nico-example-configuration.lock').open('a') as lock:
        acquire_configuration_lock(lock)
        yield


def configuration_state(*, complete=False):
    # Serialize marker changes with the image readiness recovery service.
    with Path('/run/lock/vm-nico-readiness.lock').open('a') as lock:
        acquire_configuration_lock(lock)
        pending = Path('/var/lib/vm/nico-configuration-pending')
        if complete:
            pending.unlink()
        else:
            pending.touch(mode=0o600)
            Path('/run/vm-nico-control-plane-ready').unlink(missing_ok=True)


def wait_workload_rollouts():
    # Certificate/API readiness cannot substitute for the discovery services.
    for namespace, name in (
            ('nico-system', 'nico-api'), ('nico-rest', 'nico-rest-api'),
            ('nico-system', 'nico-pxe'), ('nico-system', 'nico-dhcp'),
            ('nico-system', 'nico-bmc-proxy'), ('nico-system', 'nico-local-dhcp-relay')):
        execute(['/snap/bin/microk8s', 'kubectl', '--request-timeout=30s',
                        '-n', namespace, 'rollout', 'status', 'deployment/' + name,
                        '--timeout=300s'], check=True, timeout=330)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--machine', default='nico-local-dpf-nico')
    parser.add_argument('--guest', action='store_true')
    parser.add_argument('--resume-first-boot', action='store_true',
                        help='Compatibility flag; all calls require successful initialization')
    args = parser.parse_args()
    if args.guest:
        global execution_deadline
        execution_deadline = time.monotonic() + 3600
        try:
            with configuration_session():
                resume_boot()
                configuration_state()
                guest()
                wait_workload_rollouts()
                configuration_state(complete=True)
                execute(['/usr/local/libexec/vm-nico-restore-ready'], check=True, timeout=360)
        finally:
            execution_deadline = None
    else:
        execute([os.environ.get('VM_BIN', 'vm'), 'shell', args.machine, '--', 'sudo', 'python3', '-', '--guest'] +
                       (['--resume-first-boot'] if args.resume_first_boot else []),
                       input=Path(__file__).read_text(), text=True, check=True, timeout=3660)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'NICo DNS configuration failed: {error}', file=sys.stderr)
        sys.exit(1)
