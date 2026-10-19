#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Require five minutes of uninterrupted controller pod readiness."""
import json
import subprocess
import time


def snapshot(pods):
    active = {}
    for pod in pods:
        metadata, status = pod['metadata'], pod.get('status', {})
        if status.get('phase') == 'Succeeded':
            continue
        name = metadata['namespace'] + '/' + metadata['name']
        containers = status.get('containerStatuses', [])
        if (metadata.get('deletionTimestamp') or status.get('phase') != 'Running'
                or not containers or not all(container.get('ready') for container in containers)):
            raise ValueError('Controller pod lost readiness: ' + name)
        active[name] = (metadata['uid'], tuple(sorted(
            (container['name'], container['restartCount']) for container in containers)))
    if not active:
        raise ValueError('Controller stability check found no running pods')
    return active


def main():
    baseline = None
    for sample in range(6):
        output = subprocess.run(['kubectl', '--request-timeout=45s', 'get', 'pods', '-A', '-o', 'json'],
                                capture_output=True, text=True, check=True, timeout=60)
        current = snapshot(json.loads(output.stdout)['items'])
        if baseline is not None and current != baseline:
            changed = sorted(name for name in set(current) | set(baseline)
                             if current.get(name) != baseline.get(name))
            raise RuntimeError('Controller pods restarted or changed during observation: ' + ', '.join(changed))
        baseline = current
        print(f'Stability sample {sample + 1}/6: {len(current)} running pods ready, no restarts', flush=True)
        if sample < 5:
            time.sleep(60)
    print('Controller remained ready for five minutes without pod replacement or restart', flush=True)


if __name__ == '__main__':
    main()
