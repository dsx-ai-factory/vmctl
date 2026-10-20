#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run inside the isolated guest after readiness. Never emit credentials."""
import json
import configparser
from pathlib import Path
import subprocess
import socket
import runpy


def result(args):
    return subprocess.run(args, check=True, capture_output=True, text=True).stdout


def normalized(ref):
    first = ref.split('/')[0]
    if '/' not in ref:
        ref = 'docker.io/library/' + ref
    elif '.' not in first and ':' not in first and first != 'localhost':
        ref = 'docker.io/' + ref
    if ':' not in ref.rsplit('/', 1)[-1] and '@' not in ref:
        ref += ':latest'
    return ref


subprocess.run(['/usr/local/libexec/netris/ready.sh'], check=True)
nodes = json.loads(result(['kubectl', '--request-timeout=45s', 'get', 'nodes', '-o', 'json']))['items']
if len(nodes) != 1:
    raise SystemExit('Offline qualification requires exactly one Kubernetes node')
node_name = nodes[0]['metadata']['name']
configuration = json.loads(result(['kubectl', '--request-timeout=45s', 'get', '--raw', f'/api/v1/nodes/{node_name}/proxy/configz']))
if configuration['kubeletconfig']['runtimeRequestTimeout'] != '10m0s':
    raise SystemExit('Emulated container creation requires the configured 10-minute runtime timeout')
webhook_config = json.loads(result(['kubectl', '--request-timeout=45s', 'get',
                                   'validatingwebhookconfiguration', 'mariadb-operator-webhook', '-o', 'json']))
webhook = next(w for w in webhook_config['webhooks'] if w['name'] == 'vmariadb-v1alpha1.kb.io')
if webhook.get('timeoutSeconds') != 30 or webhook.get('failurePolicy') != 'Fail':
    raise SystemExit('MariaDB admission requires a 30-second timeout and fail-closed validation')
images = json.loads(result(['k3s', 'crictl', 'images', '-o', 'json']))['images']
available = {normalized(tag) for image in images for tag in image.get('repoTags', [])}
expected = {normalized(ref) for ref in Path('/usr/local/libexec/netris/cache/container-images.txt').read_text().splitlines()}
missing = sorted(expected - available)
if missing:
    raise SystemExit('Cached image names missing from the runtime: ' + ', '.join(missing))
pods = json.loads(result(['kubectl', '--request-timeout=45s', 'get', 'pods', '-A', '-o', 'json']))['items']
unready = []
for pod in pods:
    status = pod.get('status', {})
    if status.get('phase') == 'Succeeded':
        continue
    containers = status.get('containerStatuses', [])
    if status.get('phase') != 'Running' or not containers or not all(c.get('ready') for c in containers):
        unready.append(pod['metadata']['namespace'] + '/' + pod['metadata']['name'])
if unready:
    raise SystemExit('Pods are not ready: ' + ', '.join(unready))
database_names = {'mariadb', 'maxscale', 'mongodb'}
checked_databases = set()
select_databases = runpy.run_path('/var/lib/netris-enrollment/database-containers.py')['database_containers']
for pod, container in select_databases(pods):
    name = container['name']
    if name not in database_names:
        continue
    probe = container.get('startupProbe', {})
    if (probe.get('failureThreshold', 0) * probe.get('periodSeconds', 0) < 600
            or probe.get('timeoutSeconds', 0) < 10
            or not any(key in probe for key in ('exec', 'httpGet', 'tcpSocket', 'grpc'))):
        raise SystemExit('Database startup budget or health check missing: ' + name)
    if name == 'mongodb':
        if container.get('resources', {}).get('limits', {}).get('cpu') not in ('2', '2000m'):
            raise SystemExit('MongoDB requires the qualified two-CPU limit under emulation')
        if pod['spec'].get('terminationGracePeriodSeconds', 0) < 300:
            raise SystemExit('MongoDB requires a five-minute graceful shutdown budget')
        for probe_name in ('startupProbe', 'livenessProbe', 'readinessProbe'):
            mongo_probe = container.get(probe_name, {})
            if (mongo_probe.get('timeoutSeconds', 0) < 30
                    or mongo_probe.get('periodSeconds', 0) < 30
                    or not mongo_probe.get('exec', {}).get('command')):
                raise SystemExit('MongoDB requires its health command with 30-second timing: ' + probe_name)
        if probe['failureThreshold'] * probe['periodSeconds'] < 1200:
            raise SystemExit('MongoDB requires at least twenty minutes for startup under emulation')
    checked_databases.add(name)
if checked_databases != database_names:
    raise SystemExit('Expected database containers missing: ' + ', '.join(sorted(database_names - checked_databases)))
print('Verified effective database startup probes retain health checks and ten-minute budgets')
backend_containers = [container for pod in pods
                      if pod['metadata']['namespace'] == 'netris-controller'
                      for container in pod['spec']['containers']
                      if container['name'] == 'netris-controller-ha-web-service-backend']
if not backend_containers:
    raise SystemExit('Expected backend container missing')
for container in backend_containers:
    startup = container.get('startupProbe', {})
    if startup.get('failureThreshold', 0) * startup.get('periodSeconds', 0) < 600:
        raise SystemExit('Backend requires a ten-minute startup budget under emulation')
    for probe_name in ('startupProbe', 'livenessProbe', 'readinessProbe'):
        probe = container.get(probe_name, {})
        if probe.get('httpGet', {}).get('path') != '/health/' or probe.get('timeoutSeconds', 0) < 10:
            raise SystemExit('Backend HTTP health check or ten-second timeout missing: ' + probe_name)
print('Verified backend startup allowance and HTTP health checks')
monitor_config = json.loads(result(['kubectl', '--request-timeout=45s', '-n', 'netris-controller',
                                    'get', 'configmap', 'netris-lab-monitor-checks', '-o', 'json']))
monitor_profile = configparser.ConfigParser(interpolation=None)
monitor_profile.read_string(monitor_config['data']['plugins-ha.conf'])
checks = [section for section in monitor_profile.sections() if section.startswith('check')]
if len(checks) != 15 or any(int(monitor_profile[check]['timeout']) < 60 for check in checks):
    raise SystemExit('Lab monitor must retain all fifteen checks with sixty-second deadlines')
monitor_pods = [pod for pod in pods if pod['metadata']['namespace'] == 'netris-controller'
                and pod['metadata']['name'].startswith('netris-controller-ha-self-monitoring-ha-')]
if len(monitor_pods) != 1:
    raise SystemExit('Expected one active HA monitoring pod')
monitor = monitor_pods[0]['spec']['containers'][0]
if not any(mount.get('mountPath') == '/app/plugins-ha.conf' and mount.get('readOnly')
           and mount.get('name') == 'lab-monitor-checks' for mount in monitor.get('volumeMounts', [])):
    raise SystemExit('Lab monitor schedule is not mounted read-only')
claims = json.loads(result(['kubectl', '--request-timeout=45s', '-n', 'netris-controller',
                           'get', 'pvc', '-l', 'netris.io/component=mongodb-backup', '-o', 'json']))['items']
if not claims or any(claim.get('status', {}).get('phase') != 'Bound' for claim in claims):
    raise SystemExit('Scheduled MongoDB backup volumes must be bound during bootstrap')
for claim in claims:
    job = json.loads(result(['kubectl', '--request-timeout=45s', '-n', 'netris-controller',
                             'get', 'job', claim['metadata']['name'] + '-bind', '-o', 'json']))
    if not any(condition.get('type') == 'Complete' and condition.get('status') == 'True'
               for condition in job.get('status', {}).get('conditions', [])):
        raise SystemExit('Backup volume initialization job did not complete: ' + job['metadata']['name'])
print('Verified monitor schedule and initialized MongoDB backup volumes')
release = json.loads(Path('/usr/local/libexec/netris/cache/release.json').read_text())
if release['controller'] != '4.18.0':
    raise SystemExit('Qualification requires the 4.18.0 controller release')
backends = [c['image'] for pod in pods
            if pod['metadata']['namespace'] == 'netris-controller'
            for c in pod['spec']['containers']
            if 'web-service-backend' in c['image']]
if not backends or not all(':4.18.0-' in ref or ref.endswith(':4.18.0') for ref in backends):
    raise SystemExit('Running backend images do not match the requested 4.18.0 release')
print('Verified running backend images: ' + ', '.join(sorted(set(backends))))
service = json.loads(result(['kubectl', '--request-timeout=45s', '-n', 'kube-system', 'get', 'service', 'traefik', '-o', 'json']))
ports = {p['port'] for p in service['spec']['ports'] if p.get('protocol', 'TCP') == 'TCP'}
required_ports = {443, 50051, 3033, 3034, 2003, 4222}
if required_ports - ports:
    raise SystemExit('Controller agent ingress ports missing: ' + ', '.join(map(str, sorted(required_ports - ports))))
for port in sorted(required_ports):
    with socket.create_connection(('192.168.50.2', port), timeout=10):
        pass
print('Verified controller API and agent ingress ports are reachable')
subprocess.run(['kubectl', '-n', 'netris-controller', 'wait', '--for=condition=Complete',
                'sqljobs', '--all', '--timeout=5m'], check=True, timeout=330)
jobs = json.loads(result(['kubectl', '--request-timeout=45s', '-n', 'netris-controller', 'get', 'sqljobs', '-o', 'json']))['items']
runpy.run_path('/usr/local/libexec/netris/bootstrap-helm.py')['validate_sql_jobs'](jobs)
print(f'Verified all {len(jobs)} database initialization jobs succeeded')
password = Path('/var/lib/netris-bootstrap/admin-password')
if not password.is_file() or password.stat().st_mode & 0o077:
    raise SystemExit('Runtime administrator credential is missing or not private')
subprocess.run(['python3', '/var/lib/netris-enrollment/controller-api.py', 'GET', '/api/v2/sites'], check=True)
print(f'Offline acceptance passed: {len(expected)} cached application images present, all {len(pods)} pods ready or completed, API authenticated.')
