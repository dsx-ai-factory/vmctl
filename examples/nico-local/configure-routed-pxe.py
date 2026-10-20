#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Route PXE and API replies through the control-plane node, retaining PXE OOB."""
import json
from pathlib import Path
import subprocess
import sys


def attachment_patch(deployment, name='nico-pxe'):
    annotations = deployment['spec']['template']['metadata']['annotations']
    raw = annotations['k8s.v1.cni.cncf.io/networks']
    networks = json.loads(raw)
    if name == 'nico-api':
        # Match the library: connected admin/OOB subnets bypass service reverse NAT.
        desired = [n for n in networks if n['name'] == 'vm-fabric']
        if len(desired) != 1:
            raise ValueError('routed NICo API requires exactly one vm-fabric attachment')
    else:
        if not any(n['name'] == 'vm-oob' for n in networks):
            raise ValueError('routed DPF PXE requires the separate vm-oob attachment')
        desired = [n for n in networks if n['name'] != 'vm-admin']
    return {'spec': {'template': {'metadata': {'annotations': {
        'k8s.v1.cni.cncf.io/networks': raw if desired == networks else json.dumps(desired)}}}}}


def main():
    kube = [str(Path(__file__).with_name('guest-kubectl.sh')),
            '--request-timeout=30s', '-n', 'nico-system']
    def run(*args):
        return subprocess.run(kube + list(args), check=True, text=True,
                              capture_output=True, timeout=490 if args[0] == 'rollout' else 40).stdout
    try:
        patches = {name: attachment_patch(json.loads(run('get', 'deployment/' + name, '-o', 'json')), name)
                   for name in ('nico-pxe', 'nico-api')}
        for name in ('nico-pxe-external', 'nico-pxe-external-80'):
            run('patch', 'service/' + name, '--type=merge', '-p', json.dumps({
                'spec': {'type': 'LoadBalancer', 'externalTrafficPolicy': 'Local'}}))
        for name, patch in patches.items():
            run('patch', 'deployment/' + name, '--type=merge', '-p', json.dumps(patch))
            run('rollout', 'status', 'deployment/' + name, '--timeout=8m')
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
        print(f'cannot configure routed provisioning services\n  system error: {detail}', file=sys.stderr)
        return 1
    print('PXE and API use routed services; PXE OOB and API fabric attachments retained.')
    return 0


if __name__ == '__main__':
    sys.exit(main())
