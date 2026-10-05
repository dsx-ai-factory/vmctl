#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Bake lab topology once, then reject runtime drift instead of changing VIPs."""
import argparse
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile


def read_topology(path):
    topology = json.loads(Path(path).read_text())
    if not isinstance(topology, dict) or not topology:
        raise ValueError('image topology must be a nonempty object')
    for name, value in topology.items():
        if not re.fullmatch(r'NICO_(SITE|DPF|LOCAL)_[A-Z0-9_]+|NICO_OOB_MAC', name):
            raise ValueError(f'invalid topology setting: {name}')
        if not isinstance(value, str) or not value or '\n' in value:
            raise ValueError(f'invalid topology value for {name}')
    return topology


def validate(topology, environment):
    current = {name: value for name, value in environment.items()
               if name in topology or name.startswith(('NICO_SITE_', 'NICO_DPF_'))}
    changed = sorted(name for name in topology.keys() | current.keys()
                     if topology.get(name) != current.get(name))
    if changed:
        raise ValueError('runtime topology differs from the image\n'
                         f'  settings: {", ".join(changed)}\n'
                         '  hint: rebuild the lab image with the rendered stack topology')


def bake(source, destination, environment):
    # Other users of the shared lab recipe can retain their runtime topology.
    if not Path(source).read_text().strip():
        return
    topology = read_topology(source)
    with tempfile.TemporaryDirectory(prefix='nico-image-topology-') as directory:
        settings = Path(directory) / 'environment'
        settings.write_text('NICO_CONFIGURE_TOPOLOGY=true\n' + ''.join(
            f'{name}={shlex.quote(value)}\n' for name, value in sorted(topology.items())))
        child = dict(environment, VM_NICO_ENVIRONMENT_FILE=str(settings),
                     VM_NICO_DEFER_APPLICATION_START='false')
        subprocess.run([environment.get('VM_NICO_CONFIGURE_TOPOLOGY_COMMAND',
                                       '/usr/local/libexec/vm-nico-configure-topology')],
                       env=child, check=True)
    # ConfigMap updates alone do not reload Unbound's in-memory local records.
    microk8s = environment.get('VM_NICO_MICROK8S_COMMAND', '/snap/bin/microk8s')
    for action in ('restart', 'status'):
        command = [microk8s, 'kubectl', '-n', 'nico-system', 'rollout', action,
                   'deployment/nico-unbound']
        if action == 'status':
            command.append('--timeout=5m')
        subprocess.run(command, check=True)
    target = Path(destination)
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(json.dumps(topology, sort_keys=True, indent=2) + '\n')


def stage(source, environment):
    if not Path(source).exists():
        return  # Shared recipe without a fixed lab topology.
    topology = read_topology(source)
    with tempfile.TemporaryDirectory(prefix='nico-image-attachments-') as directory:
        settings = Path(directory) / 'environment'
        settings.write_text(''.join(f'{name}={shlex.quote(value)}\n'
                                   for name, value in sorted(topology.items())))
        child = dict(environment, **topology, VM_NICO_ENVIRONMENT_FILE=str(settings))
        if Path(environment.get('NICO_LOCAL_PROVISIONING_MODE_FILE',
                                '/usr/share/nico/provisioning-mode')).read_text().strip() == 'dpf':
            subprocess.run(['bash', environment.get('NICO_LOCAL_CONFIGURE_DPF_ENDPOINTS_COMMAND',
                            '/usr/local/libexec/nico-local-configure-dpf-endpoints')],
                           env=child, check=True)
        subprocess.run(['sh', environment.get('NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND',
                        '/usr/share/nico-local/attach-nico.sh'), '--image-build'],
                       env=child, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['bake', 'stage', 'validate'])
    parser.add_argument('source')
    parser.add_argument('--destination', default='/usr/share/nico-local/image-topology.json')
    args = parser.parse_args()
    try:
        if args.action == 'bake':
            bake(args.source, args.destination, os.environ)
        elif args.action == 'stage':
            stage(args.source, os.environ)
        else:
            validate(read_topology(args.source), os.environ)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(f'cannot configure image topology\n  system error: {error}', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
