#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Cache public DPU images locally; DPUs have no Internet default route."""
import argparse
import json
import re
import shutil
import subprocess
from common import check_client, entry, guest

REGISTRIES = ('registry.k8s.io', 'ghcr.io', 'nvcr.io', 'quay.io')


def references(pods):
    images = {'registry.k8s.io/pause:3.10.1'}
    for pod in pods:
        for container in pod['spec'].get('containers', []) + pod['spec'].get('initContainers', []):
            image = container['image']
            if image.split('/')[0] in REGISTRIES:
                images.add(image)
    return sorted(images)


def mirror_payload():
    return '''from pathlib import Path
registries = ''' + repr(REGISTRIES) + '''
for registry in registries:
    path = Path('/etc/containerd/certs.d') / registry / 'hosts.toml'
    endpoint = 'http://192.168.50.250:32000/v2/mirror/' + registry
    content = ('# NICo/Netris local DPU image cache\\nserver = "' + endpoint +
        '"\\n[host."' + endpoint + '"]\\n  capabilities = ["pull", "resolve"]\\n  override_path = true\\n')
    if path.exists() and path.read_text() != content:
        raise RuntimeError('Conflicting registry configuration: ' + registry)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content)
    path.chmod(0o644)
print('Configured local DPU registry mirrors')
'''


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    parser.add_argument('--dpu-vm', action='append', help='Repeat for each DPU; defaults to both demo DPUs')
    parser.add_argument('--port', type=int, default=23200, help='Unused temporary host-loopback registry port')
    args = parser.parse_args()
    check_client()
    if not shutil.which('skopeo'):
        raise RuntimeError('Install skopeo on the VM host to copy DPU images')
    pods = json.loads(guest(args.nico_vm, ['/usr/local/libexec/nico-local-dpu-kubectl',
                                        'get', 'pods', '-A', '-o', 'json']))['items']
    if not pods:
        raise RuntimeError('DPU cluster has no workloads yet; wait for DPF provisioning before caching')
    publications = subprocess.run(['vm', 'publish', 'list'], check=True, capture_output=True, text=True).stdout
    if re.search(r'(?m)^127\.0\.0\.1:' + str(args.port) + r'\s', publications):
        raise RuntimeError('Temporary registry port is already published: ' + str(args.port))
    subprocess.run(['vm', 'publish', f'{args.port}:{args.nico_vm}:32000'], check=True)
    try:
        for image in references(pods):
            source = image
            if '@' in image:
                base, digest = image.split('@', 1)
                if ':' in base.rsplit('/', 1)[-1]:
                    base = base.rsplit(':', 1)[0]
                source = base + '@' + digest
            destination = f'127.0.0.1:{args.port}/mirror/' + image.split('@')[0]
            command = ['skopeo', '--override-os', 'linux', '--override-arch', 'arm64',
                       'copy', '--retry-times', '3', '--dest-tls-verify=false']
            if '@sha256:' in image:
                command += ['--all', '--preserve-digests']
            print('Caching ' + image, flush=True)
            subprocess.run(command + ['docker://' + source, 'docker://' + destination],
                           check=True, timeout=1800)
        for machine in args.dpu_vm or ['nico-netris-demo-dpu-1', 'nico-netris-demo-dpu-2']:
            print(guest(machine, ['python3', '-'], input=mirror_payload()), end='', flush=True)
    finally:
        subprocess.run(['vm', 'unpublish', str(args.port)], check=True)
    print('DPU image cache and mirrors configured; wait for workload readiness.', flush=True)


if __name__ == '__main__':
    entry(main)
