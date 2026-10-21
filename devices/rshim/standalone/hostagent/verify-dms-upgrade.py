#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Require real, ready DMS pods on both hosts before and after an upgrade."""
import argparse
import json
import pathlib

NODES = {'worker1', 'worker2'}


def snapshot(document, version):
    result = {}
    bundled_rshim = version == 'v25.10.1'
    for pod in document['items']:
        node = pod['spec']['nodeName']
        if node not in NODES or node in result:
            raise ValueError(f'unexpected or duplicate DMS node: {node}')
        if pod['metadata'].get('deletionTimestamp') or pod['status']['phase'] != 'Running':
            raise ValueError(f'{node}: DMS pod is terminating or not Running')
        # Released RShim runs as a restartable init container; Kubernetes
        # reports its running image separately from the two main containers.
        sidecars = [c for c in pod['spec'].get('initContainers', []) if c.get('restartPolicy') == 'Always']
        containers = {c['name']: c for c in pod['spec']['containers'] + sidecars}
        statuses = {c['name']: c for c in pod['status'].get('containerStatuses', [])
                    + pod['status'].get('initContainerStatuses', []) if c['name'] in containers}
        expected = {'dms', 'hostagent'} if bundled_rshim else {'dms', 'hostagent', 'rshim'}
        if containers.keys() != expected or containers.keys() != statuses.keys():
            raise ValueError(f'{node}: expected containers and statuses for {sorted(expected)}')
        identities = {}
        for name, container in containers.items():
            status = statuses[name]
            if not container['image'].endswith(':' + version):
                raise ValueError(f'{node}/{name}: expected image version {version}')
            if not status.get('ready') or not status.get('imageID'):
                raise ValueError(f'{node}/{name}: running image identity or readiness is missing')
            identities[name] = status['imageID']
        if bundled_rshim:
            # v25.10 launches RShim inside DMS; v26.4 moves it into its own
            # restartable init container. Compare their actual image content.
            if containers['dms'].get('args') != ['rshim --force && /hostagent rundms']:
                raise ValueError(f'{node}: expected the released bundled RShim launch command')
            identities['rshim'] = identities['dms']
        result[node] = {'uid': pod['metadata']['uid'], 'images': identities,
                        'rshim_container': 'dms' if bundled_rshim else 'rshim'}
    if result.keys() != NODES:
        raise ValueError(f'expected DMS pods on both {sorted(NODES)}, found {sorted(result)}')
    return result


def verify(before, after, old_version, new_version):
    if old_version == new_version:
        raise ValueError('upgrade versions must differ')
    old, new = snapshot(before, old_version), snapshot(after, new_version)
    for node in sorted(NODES):
        if old[node]['uid'] == new[node]['uid']:
            raise ValueError(f'{node}: DMS pod UID did not change')
        if old[node]['images'].keys() != new[node]['images'].keys():
            raise ValueError(f'{node}: DMS container names changed unexpectedly')
        for name in old[node]['images']:
            if old[node]['images'][name] == new[node]['images'][name]:
                raise ValueError(f'{node}/{name}: running image ID did not change')
    return {'before': old, 'after': new}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('before', type=pathlib.Path)
    parser.add_argument('after', type=pathlib.Path)
    parser.add_argument('--from-version', default='v25.10.1')
    parser.add_argument('--to-version', default='v26.4.0')
    args = parser.parse_args()
    evidence = verify(json.loads(args.before.read_text()), json.loads(args.after.read_text()),
                      args.from_version, args.to_version)
    print(json.dumps(evidence, indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
