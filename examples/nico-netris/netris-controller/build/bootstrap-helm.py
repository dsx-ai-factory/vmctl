#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Initialize the cached 4.18 chart in a single-node lab, with runtime secrets."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import time
import yaml

ROOT = Path('/usr/local/libexec/netris')
CACHE = ROOT / 'cache'
STATE = Path('/var/lib/netris-bootstrap')


def run(args, **kwargs):
    subprocess.run(args, check=True, timeout=2400, **kwargs)


def validate_sql_jobs(items):
    if not items:
        raise RuntimeError('Controller database initialization jobs are missing')
    failed = []
    for item in items:
        complete = next((c for c in item.get('status', {}).get('conditions', [])
                         if c.get('type') == 'Complete'), {})
        if complete.get('status') != 'True' or complete.get('reason') != 'JobComplete':
            failed.append(item['metadata']['name'] + ': ' + complete.get('reason', 'no completion condition'))
    if failed:
        raise RuntimeError('Controller database initialization did not succeed: ' + '; '.join(failed))


def main():
    os.umask(0o077)
    release = json.loads((CACHE / 'release.json').read_text())
    env = dict(os.environ, INSTALL_K3S_SKIP_DOWNLOAD='true',
               INSTALL_K3S_VERSION=release['k3s'], K3S_KUBECONFIG_MODE='600')
    if not Path('/etc/rancher/k3s/k3s.yaml').exists():
        run(['sh', str(CACHE / 'k3s-install.sh'), '--write-kubeconfig-mode', '600',
             '--kubelet-arg', 'runtime-request-timeout=10m'], env=env)
    deadline = time.monotonic() + 1200
    while time.monotonic() < deadline:
        ready = subprocess.run(['kubectl', '--request-timeout=10s', 'get', '--raw=/readyz'],
                               capture_output=True, timeout=20)
        if ready.returncode == 0:
            break
        print('Waiting for local Kubernetes API', flush=True)
        time.sleep(10)
    else:
        raise RuntimeError('Local Kubernetes API did not become ready within 20 minutes')
    run(['kubectl', 'apply', '-f', str(ROOT / 'traefik.yaml')])
    env['KUBECONFIG'] = '/etc/rancher/k3s/k3s.yaml'
    helm = str(CACHE / 'helm')
    def install(name, chart, namespace, extra=()):
        run([helm, 'upgrade', '--install', name, str(CACHE / chart),
             '--namespace', namespace, '--create-namespace', '--wait',
             '--timeout', '35m'] + list(extra), env=env)
    install('cert-manager', 'cert-manager.tgz', 'cert-manager', ['--set', 'crds.enabled=true'])
    run(['kubectl', 'apply', '-f', str(CACHE / 'mariadb-crds.yaml')])
    run(['kubectl', 'wait', '--for=condition=Established', 'crd/mariadbs.k8s.mariadb.com', '--timeout=120s'])
    install('mariadb-operator', 'mariadb-operator.tgz', 'netris-controller')
    # The chart exposes no timeout value. Strategic merge selects only this
    # webhook by name and preserves its CA, rules, and fail-closed policy.
    run(['kubectl', 'patch', 'validatingwebhookconfiguration',
         'mariadb-operator-webhook', '--type=strategic', '-p',
         json.dumps({'webhooks': [{'name': 'vmariadb-v1alpha1.kb.io',
                                   'timeoutSeconds': 30}]})])
    values_path = STATE / 'helm-values.yaml'
    if not values_path.exists():
        values = yaml.safe_load((ROOT / 'lab-values.yaml').read_text())
        host = (STATE / 'hostname').read_text().strip()
        values['netris'] = {'webLogin': 'netris', 'webPassword': (STATE / 'admin-password').read_text().strip()}
        values['ingress'] = {'hosts': [host]}
        for key in ('mariadb', 'mongodb'):
            password = secrets.token_hex(24)
            values[key]['auth'] = {'database': 'netris', 'username': 'netris',
                                  'password': password, 'rootPassword': secrets.token_hex(24)}
            if key == 'mongodb':
                values[key]['auth'].update({'usernames': ['netris'], 'passwords': [password],
                                           'databases': ['netris'], 'replicaSetKey': secrets.token_hex(32)})
        values_path.write_text(yaml.safe_dump(values))
    install('netris-controller-ha', 'netris-controller.tgz', 'netris-controller',
            ['-f', str(values_path), '--post-renderer', str(ROOT / 'lab-post-renderer.py')])
    run(['kubectl', '-n', 'netris-controller', 'wait', '--for=condition=Complete',
         'sqljobs', '--all', '--timeout=20m'])
    jobs = subprocess.run(['kubectl', '--request-timeout=30s', '-n', 'netris-controller',
                           'get', 'sqljobs', '-o', 'json'], check=True, capture_output=True,
                          text=True, timeout=45)
    validate_sql_jobs(json.loads(jobs.stdout)['items'])
    run(['kubectl', '-n', 'netris-controller', 'wait', '--for=condition=Available',
         'deployment', '--all', '--timeout=20m'])
    print('Cached Netris chart installed', flush=True)


if __name__ == '__main__':
    main()
