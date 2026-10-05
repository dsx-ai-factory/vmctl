#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Use the chart's routed PXE services while retaining OOB provisioning."""
import json
import os
from pathlib import Path
import subprocess
import sys


def attachment_patch(deployment):
    annotations = deployment['spec']['template']['metadata']['annotations']
    networks = json.loads(annotations['k8s.v1.cni.cncf.io/networks'])
    if not any(n['name'] == 'vm-oob' for n in networks):
        raise ValueError('routed DPF PXE requires the separate vm-oob attachment')
    networks = [n for n in networks if n['name'] != 'vm-admin']
    return {'spec': {'template': {'metadata': {'annotations': {
        'k8s.v1.cni.cncf.io/networks': json.dumps(networks)}}}}}


def main():
    kube = [str(Path(__file__).with_name('guest-kubectl.sh')),
            '--request-timeout=30s', '-n', 'nico-system']
    def run(*args):
        return subprocess.run(kube + list(args), check=True, text=True,
                              capture_output=True).stdout
    try:
        deployment = json.loads(run('get', 'deployment/nico-pxe', '-o', 'json'))
        patch = attachment_patch(deployment)
        for name in ('nico-pxe-external', 'nico-pxe-external-80'):
            run('patch', 'service/' + name, '--type=merge', '-p', json.dumps({
                'spec': {'type': 'LoadBalancer', 'externalTrafficPolicy': 'Local'}}))
        run('patch', 'deployment/nico-pxe', '--type=merge', '-p', json.dumps(patch))
        run('rollout', 'status', 'deployment/nico-pxe', '--timeout=8m')
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        detail = error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
        print(f'cannot configure routed PXE\n  system error: {detail}', file=sys.stderr)
        return 1
    print('PXE uses source-preserving LoadBalancer services; OOB attachment retained.')
    return 0


if __name__ == '__main__':
    sys.exit(main())
