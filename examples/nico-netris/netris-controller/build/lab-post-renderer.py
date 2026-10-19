#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Adapt controller health-check scheduling for the single-node emulated lab."""
import copy
from pathlib import Path
import sys
import yaml


def backup_volume_jobs(documents):
    """Bind scheduled-backup PVCs before Helm waits for their first consumer."""
    jobs = []
    for document in documents:
        if (document.get('kind') != 'PersistentVolumeClaim'
                or document.get('metadata', {}).get('labels', {}).get('netris.io/component') != 'mongodb-backup'):
            continue
        name = document['metadata']['name']
        schedules = [item for item in documents if item.get('kind') == 'CronJob'
                     and item.get('metadata', {}).get('name') == name]
        if len(schedules) != 1:
            raise ValueError('Expected one scheduled MongoDB backup for volume: ' + name)
        template = schedules[0]['spec']['jobTemplate']['spec']['template']['spec']
        if not template.get('nodeSelector') or not any(
                volume.get('persistentVolumeClaim', {}).get('claimName') == name
                for volume in template.get('volumes', [])):
            raise ValueError('Scheduled MongoDB backup has unexpected volume or node placement: ' + name)
        jobs.append({'apiVersion': 'batch/v1', 'kind': 'Job',
                     'metadata': {'name': name + '-bind', 'namespace': 'netris-controller'},
                     'spec': {'backoffLimit': 3, 'template': {'spec': {
                         'automountServiceAccountToken': False, 'restartPolicy': 'Never',
                         'nodeSelector': copy.deepcopy(template['nodeSelector']),
                         'containers': [{'name': 'bind-backup-volume', 'image': 'alpine:3.18',
                             'imagePullPolicy': 'IfNotPresent', 'command': ['sh', '-ec', 'test -d /backup'],
                             'volumeMounts': [{'name': 'backup', 'mountPath': '/backup', 'readOnly': True}]}],
                         'volumes': [{'name': 'backup', 'persistentVolumeClaim': {'claimName': name}}]
                     }}}})
    return jobs


def render(documents):
    result = copy.deepcopy([document for document in documents if document is not None])
    expected = {('MariaDB', 'netris-controller-ha-mariadb-ha'),
                ('MaxScale', 'netris-controller-ha-mariadb')}
    seen = set()
    backend_seen = False
    monitor_seen = False
    monitor_config = None
    for document in result:
        if not document:
            continue
        key = (document.get('kind'), document.get('metadata', {}).get('name'))
        if key == ('Deployment', 'netris-controller-ha-self-monitoring-ha'):
            if monitor_seen or document.get('apiVersion') != 'apps/v1':
                raise ValueError('Unexpected or duplicate monitor resource in the pinned controller chart')
            monitor_seen = True
            pod = document['spec']['template']['spec']
            containers = pod['containers']
            if (len(containers) != 1 or containers[0].get('name') != key[1]
                    or containers[0].get('image', '').removeprefix('docker.io/') != 'netrisai/controller-telescope-client:4.11.0-003'):
                raise ValueError('Pinned monitor image does not match the expected plugin configuration')
            volume = {'name': 'lab-monitor-checks', 'configMap': {'name': 'netris-lab-monitor-checks'}}
            mount = {'name': 'lab-monitor-checks', 'mountPath': '/app/plugins-ha.conf',
                     'subPath': 'plugins-ha.conf', 'readOnly': True}
            for entries, entry, identity in [(pod.setdefault('volumes', []), volume, 'name'),
                    (containers[0].setdefault('volumeMounts', []), mount, 'mountPath')]:
                existing = [item for item in entries if item.get(identity) == entry[identity]]
                if existing and existing != [entry]:
                    raise ValueError('Conflicting lab monitor configuration mount in pinned chart')
                if not existing:
                    entries.append(entry)
            monitor_config = {'apiVersion': 'v1', 'kind': 'ConfigMap',
                              'metadata': {'name': 'netris-lab-monitor-checks', 'namespace': 'netris-controller'},
                              'data': {'plugins-ha.conf': Path(__file__).with_name('lab-monitor-plugins.conf').read_text()}}
            continue
        if key == ('Deployment', 'netris-controller-ha-web-service-backend'):
            if backend_seen or document.get('apiVersion') != 'apps/v1':
                raise ValueError('Unexpected or duplicate backend resource in the pinned controller chart')
            backend_seen = True
            containers = document['spec']['template']['spec']['containers']
            if len(containers) != 1 or containers[0].get('name') != key[1]:
                raise ValueError('Pinned controller backend container does not match the expected identity')
            container = containers[0]
            for name in ('livenessProbe', 'readinessProbe'):
                probe = container.get(name, {})
                if 'httpGet' not in probe:
                    raise ValueError('Pinned controller backend is missing its HTTP health check: ' + name)
                probe['timeoutSeconds'] = max(probe.get('timeoutSeconds', 0), 10)
            startup = container.setdefault('startupProbe', {})
            startup.setdefault('httpGet', copy.deepcopy(container['livenessProbe']['httpGet']))
            for field, minimum in [('failureThreshold', 60), ('periodSeconds', 10), ('timeoutSeconds', 10)]:
                startup[field] = max(startup.get(field, 0), minimum)
            continue
        if key not in expected:
            continue
        if key in seen or document.get('apiVersion') != 'k8s.mariadb.com/v1alpha1':
            raise ValueError('Unexpected or duplicate database resource in the pinned controller chart')
        seen.add(key)
        spec = document['spec']
        startup = spec.setdefault('startupProbe', {})
        for field, minimum in [('failureThreshold', 60), ('periodSeconds', 10), ('timeoutSeconds', 10)]:
            startup[field] = max(startup.get(field, 0), minimum)
        for name in ('livenessProbe', 'readinessProbe'):
            probe = spec.setdefault(name, {})
            probe['timeoutSeconds'] = max(probe.get('timeoutSeconds', 0), 10)
    if seen != expected:
        raise ValueError('Pinned controller chart is missing an expected MariaDB or MaxScale resource')
    if monitor_config is not None:
        existing = [document for document in result if document.get('kind') == 'ConfigMap'
                    and document.get('metadata', {}).get('name') == 'netris-lab-monitor-checks']
        if existing and existing != [monitor_config]:
            raise ValueError('Conflicting lab monitor ConfigMap in pinned chart')
        if not existing:
            result.append(monitor_config)
    for job in backup_volume_jobs(result):
        existing = [document for document in result if document.get('kind') == 'Job'
                    and document.get('metadata', {}).get('name') == job['metadata']['name']]
        if existing and existing != [job]:
            raise ValueError('Conflicting backup volume binding job: ' + job['metadata']['name'])
        if not existing:
            result.append(job)
    return result


def main():
    yaml.safe_dump_all(render(list(yaml.safe_load_all(sys.stdin))), sys.stdout, sort_keys=False)


if __name__ == '__main__':
    main()
