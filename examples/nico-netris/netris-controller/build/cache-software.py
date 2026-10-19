#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Build-time downloads only. Never initialize a cluster or generate credentials."""
import base64
import hashlib
import json
import re
from pathlib import Path
import subprocess
import tarfile
import time
import yaml

CACHE = Path('/usr/local/libexec/netris/cache')
IMAGES = Path('/var/lib/rancher/k3s/agent/images')
K3S = 'v1.31.14+k3s1'
CONTROLLER_VERSION = '4.18.0'
CHART_VERSION = '0.15.0-alpha.5'
CHART_SHA = '2cf368a601a81ad4aa1a20d9ca420ae508024ef30f6399fcc0401e799fbe76d3'
ARISTA_VERSION = '4.18.0.003'
INSTALLER_SHA = '41f81254355c1542fb2f89f5e9198514a17bbe2b509c5b7187e4527fbf7d633a'
RPM_SHA = '0f934dc277a8bc66df93a6cf39b3cb0c2f111cc4463ffb6bbd8d910333ea1c8c'


def file_sha(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def replace_exact(text, old, new, count=1):
    if text.count(old) != count:
        raise ValueError(f'Pinned installer changed at {old!r}')
    return text.replace(old, new)


def validate_chart(path, expected):
    with tarfile.open(path) as archive:
        roots = [m for m in archive.getmembers()
                 if m.name.count('/') == 1 and m.name.endswith('/Chart.yaml')]
        if len(roots) != 1:
            raise ValueError(f'Expected one root Chart.yaml in {path.name}')
        metadata = yaml.safe_load(archive.extractfile(roots[0]))
    actual = str(metadata.get('appVersion', ''))
    if not re.match(r'^' + re.escape(expected) + r'(?:[.\-]|$)', actual):
        raise ValueError(f'Controller chart version mismatch: expected {expected}, got {actual}')


def image_refs(value):
    refs = set()
    if isinstance(value, dict):
        for key, child in value.items():
            if isinstance(child, str) and (key == 'image' or (key.startswith('RELATED_IMAGE_') and not key.endswith('_NAME'))):
                refs.add(child)
            else:
                refs.update(image_refs(child))
    elif isinstance(value, list):
        for child in value:
            refs.update(image_refs(child))
    return refs


def container_names(ref):
    first = ref.split('/')[0]
    if '/' not in ref:
        ref = 'docker.io/library/' + ref
    elif '.' not in first and ':' not in first and first != 'localhost':
        ref = 'docker.io/' + ref
    if ':' not in ref.rsplit('/', 1)[-1] and '@' not in ref:
        ref += ':latest'
    # This vendor mirror hits its own anonymous Docker Hub pull limit. Fetch
    # the official MariaDB image directly, retaining the chart's runtime alias.
    prefix = 'docker-registry1.mariadb.com/library/mariadb:'
    source = 'docker.io/library/mariadb:' + ref[len(prefix):] if ref.startswith(prefix) else ref
    return source, ref


def copy_container(immutable, reference, target):
    # Preserve OCI manifests, including vendor images with mixed layer media types.
    # Docker-archive conversion rejects those images with Ubuntu 22.04's Skopeo.
    for attempt in range(3):
        target.unlink(missing_ok=True)
        try:
            subprocess.run(['skopeo', 'copy', '--retry-times', '5', '--override-arch', 'amd64', '--override-os', 'linux',
                            'docker://' + immutable, f'oci-archive:{target}:{reference}'], check=True, timeout=1800)
            break
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            target.unlink(missing_ok=True)
            if attempt == 2:
                raise
            # Older Skopeo does not retry a truncated blob stream itself.
            print(f'Container transfer failed for {reference}; retrying from a clean archive ({attempt + 2}/3)', flush=True)
            time.sleep(5 * (attempt + 1))
    with tarfile.open(target) as archive:
        index = json.load(archive.extractfile('index.json'))
    names = {m.get('annotations', {}).get('org.opencontainers.image.ref.name')
             for m in index['manifests']}
    if reference not in names:
        raise ValueError(f'OCI archive lost runtime image reference {reference}')


def main():
    CACHE.mkdir(parents=True, exist_ok=True)
    IMAGES.mkdir(parents=True, exist_ok=True)
    inventory = []

    def fetch(url, path, expected=None):
        print(f'Caching {path.name}', flush=True)
        subprocess.run(['curl', '--fail', '--location', '--silent', '--show-error',
                        '--retry', '5', '--output', str(path), url], check=True)
        digest = file_sha(path)
        if expected and digest != expected:
            raise ValueError(f'Checksum mismatch for {path.name}: expected {expected}, got {digest}')
        inventory.append({'url': url, 'file': str(path), 'sha256': digest})
        return path

    release = f'https://github.com/k3s-io/k3s/releases/download/{K3S}'
    sums = fetch(release + '/sha256sum-amd64.txt', CACHE / 'k3s-sha256sum-amd64.txt')
    checksums = {line.split()[1].lstrip('*'): line.split()[0] for line in sums.read_text().splitlines()}
    fetch(release + '/k3s', Path('/usr/local/bin/k3s'), checksums['k3s']).chmod(0o755)
    fetch(release + '/k3s-airgap-images-amd64.tar.zst', IMAGES / 'k3s-airgap-images-amd64.tar.zst',
          checksums['k3s-airgap-images-amd64.tar.zst'])
    fetch(f'https://raw.githubusercontent.com/k3s-io/k3s/{K3S}/install.sh', CACHE / 'k3s-install.sh')
    cert = fetch('https://charts.jetstack.io/charts/cert-manager-v1.19.4.tgz', CACHE / 'cert-manager.tgz')
    netris = fetch(f'https://minio-api.netris.dev/helm/netris-controller-ha-{CHART_VERSION}.tgz', CACHE / 'netris-controller.tgz', CHART_SHA)
    validate_chart(netris, CONTROLLER_VERSION)
    operator = fetch('https://github.com/mariadb-operator/mariadb-operator/releases/download/mariadb-operator-25.10.4/mariadb-operator-25.10.4.tgz', CACHE / 'mariadb-operator.tgz')
    fetch('https://github.com/mariadb-operator/mariadb-operator/releases/download/mariadb-operator-crds-25.10.4/crds.yaml', CACHE / 'mariadb-crds.yaml')
    fetch(f'https://minio-api.netris.dev/arista/vxpd-arista-{ARISTA_VERSION}.rpm', CACHE / f'vxpd-arista-{ARISTA_VERSION}.rpm', RPM_SHA)
    helm_version = 'v3.17.3'
    helm_url = f'https://get.helm.sh/helm-{helm_version}-linux-amd64.tar.gz'
    helm_sum = fetch(helm_url + '.sha256sum', CACHE / 'helm.sha256sum').read_text().split()[0]
    archive = fetch(helm_url, CACHE / 'helm.tar.gz', helm_sum)
    with tarfile.open(archive) as tar:
        binary = tar.extractfile('linux-amd64/helm').read()
    helm = CACHE / 'helm'
    helm.write_bytes(binary)
    helm.chmod(0o755)
    refs = set()
    for name, chart, options in [
            ('cert-manager', cert, ['--set', 'crds.enabled=true']),
            ('mariadb-operator', operator, []),
            ('netris-controller-ha', netris, ['-f', '/usr/local/libexec/netris/lab-values.yaml'])]:
        result = subprocess.run([str(helm), 'template', name, str(chart), '--namespace',
                                 'cert-manager' if name == 'cert-manager' else 'netris-controller',
                                 '--include-crds', '--kube-version', '1.31.14'] + options,
                                capture_output=True, text=True, check=True)
        for doc in yaml.safe_load_all(result.stdout):
            refs.update(image_refs(doc))
    for index, ref in enumerate(sorted(refs)):
        print(f'Caching container {ref}', flush=True)
        source, reference = container_names(ref)
        inspect = subprocess.run(['skopeo', 'inspect', '--override-arch', 'amd64', '--override-os', 'linux',
                                  'docker://' + source], check=True, capture_output=True, text=True)
        metadata = json.loads(inspect.stdout)
        immutable = metadata['Name'] + '@' + metadata['Digest']
        target = IMAGES / f'netris-{index:02d}.tar'
        copy_container(immutable, reference, target)
        inventory.append({'image': ref, 'source': source, 'digest': metadata['Digest'], 'file': str(target),
                          'sha256': file_sha(target)})
    original = Path('/usr/local/libexec/netris/installer.sh').read_bytes()
    if hashlib.sha256(original).hexdigest() != INSTALLER_SHA:
        raise ValueError('Pinned Netris installer checksum mismatch')
    (CACHE / 'release.json').write_text(json.dumps({
        'controller': CONTROLLER_VERSION, 'chart': CHART_VERSION,
        'arista': ARISTA_VERSION, 'arista_sha256': RPM_SHA,
        'installer_sha256': INSTALLER_SHA, 'k3s': K3S}, indent=2) + '\n')
    (CACHE / 'software-manifest.json').write_text(json.dumps(inventory, indent=2) + '\n')
    (CACHE / 'container-images.txt').write_text('\n'.join(sorted(refs)) + '\n')
    print('Software cached; no cluster, administrator password, or switch enrollment was created.', flush=True)


if __name__ == '__main__':
    main()
