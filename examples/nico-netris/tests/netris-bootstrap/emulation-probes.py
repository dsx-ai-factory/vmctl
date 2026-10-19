#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Give the disposable TCG guest time to pass the vendor's HTTP checks."""
import copy
import json
import subprocess

base = ['kubectl', '--request-timeout=45s', '-n', 'netris-controller']
for kind, name in (
    ('statefulset', 'netris-controller-graphite'),
    ('deployment', 'netris-controller-web-service-backend'),
):
    result = subprocess.run(base + ['get', kind, name, '-o', 'json'],
                            check=True, capture_output=True, text=True)
    containers = json.loads(result.stdout)['spec']['template']['spec']['containers']
    changes = []
    for container in containers:
        liveness = container.get('livenessProbe', {})
        if 'httpGet' not in liveness:
            raise ValueError(f'{name}/{container["name"]} has no expected HTTP liveness check')
        startup = {'httpGet': copy.deepcopy(liveness['httpGet']),
                   'periodSeconds': 10, 'timeoutSeconds': 10, 'failureThreshold': 60}
        if (all(container.get('startupProbe', {}).get(key) == value for key, value in startup.items())
                and liveness.get('timeoutSeconds') == 10
                and container.get('readinessProbe', {}).get('timeoutSeconds') == 10):
            continue
        changes.append({'name': container['name'], 'startupProbe': startup,
                        'livenessProbe': {'timeoutSeconds': 10},
                        'readinessProbe': {'timeoutSeconds': 10}})
    if not changes:
        continue
    patch = {'spec': {'template': {'spec': {'containers': changes}}}}
    subprocess.run(base + ['patch', kind, name, '--type=strategic', '-p', json.dumps(patch)],
                   check=True)
