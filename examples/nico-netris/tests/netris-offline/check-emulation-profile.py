#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check MongoDB and backend settings rendered by the pinned vendor chart.

Run in the controller guest against its public cache. Rendering uses no runtime
credential values and never applies resources to the cluster.
"""
import argparse
import configparser
from pathlib import Path
import subprocess

import yaml


ROOT = Path('/usr/local/libexec/netris')


def check(values, renderer):
    result = subprocess.run(
        [str(ROOT / 'cache/helm'), 'template', 'netris-controller-ha',
         str(ROOT / 'cache/netris-controller.tgz'), '--namespace', 'netris-controller',
         '--values', str(values), '--post-renderer', str(renderer)],
        check=True, capture_output=True, text=True, timeout=180)
    documents = list(yaml.safe_load_all(result.stdout))
    matches = [document for document in documents if document
               and document.get('kind') == 'StatefulSet'
               and document['metadata']['name'] == 'netris-controller-ha-mongodb']
    if len(matches) != 1:
        raise ValueError('Pinned chart must render exactly one MongoDB StatefulSet')
    pod = matches[0]['spec']['template']['spec']
    mongo = next(container for container in pod['containers'] if container['name'] == 'mongodb')
    resources = mongo['resources']
    if resources['limits']['cpu'] not in ('2', 2, '2000m'):
        raise ValueError(f"MongoDB CPU limit must be 2 cores; rendered {resources['limits']['cpu']}")
    if resources['limits']['memory'] != '768Mi' or resources['requests']['memory'] != '512Mi':
        raise ValueError('MongoDB memory settings must retain the measured lab allocation')
    if pod.get('terminationGracePeriodSeconds', 0) < 300:
        raise ValueError('MongoDB must have a five-minute graceful shutdown budget')
    commands = {'startupProbe': '/bitnami/scripts/startup-probe.sh',
                'readinessProbe': '/bitnami/scripts/readiness-probe.sh',
                'livenessProbe': '/bitnami/scripts/ping-mongodb.sh'}
    for name, command in commands.items():
        probe = mongo.get(name, {})
        if command not in probe.get('exec', {}).get('command', []):
            raise ValueError(f'{name} must retain the vendor MongoDB health command')
        if probe.get('timeoutSeconds', 0) < 30 or probe.get('periodSeconds', 0) < 30:
            raise ValueError(f'{name} needs at least 30-second timeout and interval under emulation')
    startup = mongo['startupProbe']
    if startup['failureThreshold'] * startup['periodSeconds'] < 1200:
        raise ValueError('MongoDB startup budget must be at least twenty minutes')
    backends = [document for document in documents if document
                and document.get('kind') == 'Deployment'
                and document['metadata']['name'] == 'netris-controller-ha-web-service-backend']
    if len(backends) != 1:
        raise ValueError('Pinned chart must render exactly one backend Deployment')
    backend = backends[0]['spec']['template']['spec']['containers'][0]
    startup = backend.get('startupProbe', {})
    if startup.get('failureThreshold', 0) * startup.get('periodSeconds', 0) < 600:
        raise ValueError('Backend needs a ten-minute startup budget under emulation')
    for name in ('startupProbe', 'livenessProbe', 'readinessProbe'):
        probe = backend.get(name, {})
        if probe.get('httpGet', {}).get('path') != '/health/' or probe.get('timeoutSeconds', 0) < 10:
            raise ValueError('Backend must retain its HTTP health check with ten-second timeout: ' + name)
    monitors = [document for document in documents if document
                and document.get('kind') == 'Deployment'
                and document['metadata']['name'] == 'netris-controller-ha-self-monitoring-ha']
    if len(monitors) != 1:
        raise ValueError('Pinned chart must retain exactly one HA monitoring Deployment')
    monitor = monitors[0]['spec']['template']['spec']['containers'][0]
    if not any(mount.get('mountPath') == '/app/plugins-ha.conf' and mount.get('readOnly')
               for mount in monitor.get('volumeMounts', [])):
        raise ValueError('Monitor must mount its lab check schedule read-only')
    config = next(document for document in documents if document
                  and document.get('kind') == 'ConfigMap'
                  and document['metadata']['name'] == 'netris-lab-monitor-checks')
    profile = configparser.ConfigParser(interpolation=None)
    profile.read_string(config['data']['plugins-ha.conf'])
    checks = [section for section in profile.sections() if section.startswith('check')]
    if len(checks) != 15 or any(int(profile[check]['timeout']) < 60 for check in checks):
        raise ValueError('Monitor must retain fifteen health checks with sixty-second deadlines')
    claims = [document for document in documents if document
              and document.get('kind') == 'PersistentVolumeClaim'
              and document.get('metadata', {}).get('labels', {}).get('netris.io/component') == 'mongodb-backup']
    if len(claims) != 1:
        raise ValueError('Single-node lab must render one MongoDB backup volume')
    name = claims[0]['metadata']['name']
    binder = next(document for document in documents if document
                  and document.get('kind') == 'Job' and document['metadata']['name'] == name + '-bind')
    pod = binder['spec']['template']['spec']
    if (pod['containers'][0]['image'] != 'alpine:3.18'
            or not pod['containers'][0]['volumeMounts'][0]['readOnly']
            or pod['volumes'][0]['persistentVolumeClaim']['claimName'] != name):
        raise ValueError('Backup volume must have a cached, read-only initialization consumer')
    print('Rendered database, backend, monitor, and backup-volume emulation settings passed')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--values', type=Path, default=ROOT / 'lab-values.yaml')
    parser.add_argument('--renderer', type=Path, default=ROOT / 'lab-post-renderer.py')
    args = parser.parse_args()
    check(args.values, args.renderer)
