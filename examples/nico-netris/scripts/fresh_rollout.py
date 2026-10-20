#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Rebuild the ARM ToR image, replace the demo lab, and run all ordered steps.

This explicitly deletes the existing demo stack and its NFS data volume.
Images unrelated to the changed ToR recipe remain cached. Failures retain the
new lab for inspection; reruns always start by removing the previous lab.
"""
import argparse
import os
from pathlib import Path
import subprocess
import sys
import uuid
from common import HERE, check_client, entry

STEPS = ('00_recursive_dns.py', '00_service_uplink.py', '00_dpu_image_cache.py',
         '01_register_storage.py', '02_prepare_storage.py', '02_boot_fabric.py',
         '02_admin_routes.py', '02_netboot_hosts.py')


def license_environment(machine):
    env = dict(os.environ)
    if env.get('NETRIS_LICENSE_KEY'):
        return env
    if not machine:
        raise RuntimeError('Export NETRIS_LICENSE_KEY or select --license-from-vm before removing the lab')
    source = "from pathlib import Path; import shlex; values=dict(x.split('=',1) for x in shlex.split(Path('/etc/vm/environment').read_text())); print(values['NETRIS_LICENSE_KEY'],end='')"
    result = subprocess.run(['vm', 'shell', machine, '--', 'sudo', 'python3', '-c', source],
                            capture_output=True, text=True, timeout=120)
    if result.returncode or not result.stdout or any(c in result.stdout for c in '\r\n\0'):
        raise RuntimeError('Could not reuse the existing runtime license; contents withheld')
    env['NETRIS_LICENSE_KEY'] = result.stdout
    return env


def rollout(payload, plan, env):
    def run(command, **kwargs):
        subprocess.run(command, check=True, cwd=HERE.parents[1], **kwargs)
    build_env = dict(os.environ, PKR_VAR_payload_dir=str(payload))
    print('Building the ARM ToR image through the normal image cache', flush=True)
    run(['bash', str(HERE / 'build-image.sh'), 'nico-netris/arm-switch:nfs-r3-20261016',
         str(HERE / 'tests/arm-switch/build')], env=build_env)
    print('Removing the existing demo stack and its data volumes', flush=True)
    run(['vm', 'stack', '-f', str(HERE / 'vm.yaml'), 'down', '--force', '--volumes'])
    print('Deploying a fresh demo stack', flush=True)
    try:
        run([sys.executable, '-u', str(HERE / 'run-demo.py')], env=env)
    except subprocess.CalledProcessError as error:
        # run-demo reserves 2 for passing deployment checks with full tenancy
        # qualification still outstanding. The steps below own that work.
        if error.returncode != 2:
            raise
        print('Deployment checks passed; continuing with tenancy qualification', flush=True)
    for script in STEPS:
        print('Running ' + script, flush=True)
        run([sys.executable, '-u', str(HERE / 'scripts' / script)])
    # Do not install a live ToR patch here: the freshly built image owns it.
    for number in (1, 2):
        run(['vm', 'shell', f'nico-netris-demo-tor{number}', '--', 'sudo',
             'systemctl', 'is-active', 'netris-evpn-gateway.timer'])
    run([sys.executable, '-u', str(HERE / 'scripts/02_tenant_plan.py'), str(plan)])
    run([sys.executable, '-u', str(HERE / 'scripts/03_tenant_allocations.py'), str(plan)])
    print('PASS: clean rollout and tenant NFS isolation; lab retained', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--arm-payload', required=True, type=Path)
    parser.add_argument('--license-from-vm', help='Reuse an existing VM runtime license in process memory')
    parser.add_argument('--plan-output', type=Path)
    args = parser.parse_args()
    check_client()
    payload = args.arm_payload.resolve()
    if not (payload / 'SHA256SUMS').is_file():
        raise RuntimeError('Expected a prepared ARM switch payload with SHA256SUMS')
    plan = args.plan_output or HERE / 'inputs' / ('tenant-plan-' + uuid.uuid4().hex + '.json')
    if plan.exists():
        raise RuntimeError('Fresh rollout requires a new plan output path')
    env = license_environment(args.license_from_vm)
    rollout(payload, plan.resolve(), env)


if __name__ == '__main__':
    entry(main)
