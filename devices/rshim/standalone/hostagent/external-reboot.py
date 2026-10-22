#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Fulfill DPF's external reboot contract using real, fixture-owned VM boots."""
import argparse
import datetime
import json
import os
import pathlib
import shlex
import subprocess
import sys
import time

NAMESPACE = 'dpf-operator-system'
ANNOTATION = 'provisioning.dpu.nvidia.com/dpunode-external-reboot-required'
PAIRS = {'worker1': ('rshim-dpf-host-1', 'rshim-dpf-dpu-1'),
         'worker2': ('rshim-dpf-host-2', 'rshim-dpf-dpu-2')}


def requested(node):
    return (node['metadata'].get('annotations', {}).get(ANNOTATION) == 'true'
            and 'external' in node.get('spec', {}).get('nodeRebootMethod', {})
            and any(c.get('type') == 'DPUNodeRebootInProgress' and c.get('status') == 'True'
                    and c.get('reason') == 'WaitForExternalReboot'
                    for c in node.get('status', {}).get('conditions', [])))


def timestamp(value):
    if not value:
        raise ValueError('DPU agent startup time is missing; reboot cannot be verified')
    return datetime.datetime.fromisoformat(value.replace('Z', '+00:00'))


class VMControl:
    def run(self, *args, timeout=120):
        result = subprocess.run(['vm', *args], check=True, capture_output=True,
                                text=True, timeout=timeout)
        return result.stdout.strip()

    def kube(self, *args):
        return self.run('shell', 'rshim-dpf-management', '--', 'sudo', 'kubectl',
                        '--kubeconfig=/etc/kubernetes/admin.conf', '--request-timeout=30s',
                        '-n', NAMESPACE, *args)

    def objects(self, kind):
        return json.loads(self.kube('get', kind, '-o', 'json'))['items']

    def inspect(self, machine):
        return json.loads(self.run('inspect', machine))

    def boot_id(self, machine):
        return self.run('shell', machine, '--', 'cat', '/proc/sys/kernel/random/boot_id', timeout=20)

    def serial_boot_id(self, host, wait_cloud_init=False, check_bootstrap=False):
        helper = pathlib.Path(__file__).with_name('serial-boot-id.py')
        self.run('cp', str(helper), host + ':/tmp/rshim-serial-boot-id.py')
        flags = ['--wait-cloud-init'] if wait_cloud_init else []
        if check_bootstrap:
            flags.append('--check-bootstrap')
        return self.run('shell', host, '--', 'sudo', 'python3',
                        '/tmp/rshim-serial-boot-id.py', *flags, timeout=190)

    def acknowledge(self, node):
        # Metadata only: the released controller owns all readiness/status.
        pointer = ANNOTATION.replace('~', '~0').replace('/', '~1')
        patch = [
            {'op': 'test', 'path': '/metadata/uid', 'value': node['metadata']['uid']},
            {'op': 'test', 'path': '/metadata/annotations/' + pointer, 'value': 'true'},
            {'op': 'remove', 'path': '/metadata/annotations/' + pointer},
        ]
        self.kube('patch', 'dpunode', node['metadata']['name'], '--type=json',
                  '-p', json.dumps(patch, separators=(',', ':')))


def reboot_pair(control, node, dpus, record, timeout=600, legacy_serial=False):
    name = node['metadata']['name']
    if name not in PAIRS or node['metadata'].get('namespace') != NAMESPACE:
        raise ValueError(f'external reboot target is outside this fixture: {name}')
    if not requested(node):
        raise ValueError(f'{name} has no ready external reboot request')
    owned = [dpu for dpu in dpus if dpu['spec'].get('dpuNodeName') == name]
    if len(owned) != 1 or owned[0].get('status', {}).get('phase') != 'Rebooting':
        raise ValueError(f'{name} must have exactly one DPU in Rebooting phase')
    dpu = owned[0]
    old_startup = dpu['status'].get('agentStatus', {}).get('lastStartupTime')
    host_vm, dpu_vm = PAIRS[name]
    if legacy_serial:
        # v25.10 configures VF networking only after reboot acknowledgement.
        # Its bootstrap service waits for that network, blocking cloud-final.
        # Check installed configuration now; run-upgrade requires cloud-init
        # success after the old baseline is ready and before any Helm upgrade.
        old_dpu_boot = control.serial_boot_id(host_vm, check_bootstrap=True)
        if not old_dpu_boot:
            raise ValueError('installed DPU serial boot ID is missing')
    else:
        timestamp(old_startup)
    old_boot = control.boot_id(host_vm)
    before = control.inspect(dpu_vm)
    old_generation = (before.get('runtime') or {}).get('generation')
    event = {'node': name, 'dpu_uid': dpu['metadata']['uid'], 'host_boot_before': old_boot,
             'dpu_generation_before': old_generation, 'agent_startup_before': old_startup}
    if legacy_serial:
        event['dpu_boot_before'] = old_dpu_boot
    record({**event, 'step': 'requested'})
    if legacy_serial:
        if before['state'] != 'stopped':
            control.run('stop', dpu_vm, timeout=360)
    else:
        # The agent publishes SystemLevelReset before its delayed shutdown.
        # The controller's annotation is permission to reboot, not evidence
        # that the guest has already flushed its filesystems and powered off.
        method = dpu['status'].get('agentStatus', {}).get('rebootMethod')
        if method != 'SystemLevelReset':
            raise ValueError(f'{name}: expected SystemLevelReset, got {method!r}')
        shutdown_deadline = time.monotonic() + timeout
        while before['state'] != 'stopped':
            if time.monotonic() >= shutdown_deadline:
                raise TimeoutError(f'{name}: DPU agent shutdown was not observed; '
                                   f'{dpu_vm} remains {before["state"]}')
            time.sleep(2)
            before = control.inspect(dpu_vm)
        record({**event, 'step': 'shutdown_observed'})
    control.run('restart', '--force', host_vm, timeout=360)
    control.run('start', dpu_vm, timeout=360)
    after = control.inspect(dpu_vm)
    generation = (after.get('runtime') or {}).get('generation')
    if not generation or generation == old_generation or after['state'] != 'running':
        raise RuntimeError(f'{dpu_vm} has no new running VM generation after reboot')
    deadline = time.monotonic() + timeout
    last_error = None
    last_observation = None
    while time.monotonic() < deadline:
        try:
            new_boot = control.boot_id(host_vm)
            evidence = {}
            if legacy_serial:
                new_dpu_boot = control.serial_boot_id(host_vm)
                dpu_rebooted = bool(new_dpu_boot) and new_dpu_boot != old_dpu_boot
                evidence['dpu_boot_after'] = new_dpu_boot
            else:
                current = next(d for d in control.objects('dpu') if d['metadata']['uid'] == dpu['metadata']['uid'])
                new_startup = current.get('status', {}).get('agentStatus', {}).get('lastStartupTime')
                dpu_rebooted = bool(new_startup) and timestamp(new_startup) > timestamp(old_startup)
                evidence['agent_startup_after'] = new_startup
            if new_boot and new_boot != old_boot and dpu_rebooted:
                record({**event, 'step': 'verified', 'host_boot_after': new_boot,
                        'dpu_generation_after': generation, **evidence})
                control.acknowledge(node)
                record({**event, 'step': 'acknowledged'})
                return
            observation = {'host_boot_after': new_boot,
                           'dpu_generation_after': generation, **evidence}
            if last_error is not None or observation != last_observation:
                record({**event, 'step': 'waiting', 'transport_error': None, **observation})
            last_error = None
            last_observation = observation
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            # The actual reboot temporarily removes SSH and API connectivity.
            detail = error.stderr or ''
            if isinstance(detail, bytes):
                detail = detail.decode(errors='replace')
            diagnostic = f'{error}: {detail.strip()[:2000]}'
            if diagnostic != last_error:
                record({**event, 'step': 'waiting', 'transport_error': diagnostic})
            last_error = diagnostic
        time.sleep(2)
    raise TimeoutError(f'{name}: host and DPU restarts were not both verified; '
                       f'last observation: {last_observation}; last transport error: {last_error}')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('artifacts', type=pathlib.Path)
    parser.add_argument('--legacy-serial', action='store_true',
                        help='verify DPU boot IDs through serial for the pre-DPUAgent v25.10 baseline')
    args = parser.parse_args()
    os.umask(0o077)
    args.artifacts.mkdir(parents=True, exist_ok=True)
    control = VMControl()
    with (args.artifacts / 'external-reboots.jsonl').open('a') as output:
        def record(event):
            output.write(json.dumps(event, sort_keys=True) + '\n')
            output.flush()
            os.fsync(output.fileno())
            print(f"{event['node']}: external reboot {event['step']}", flush=True)
        while True:
            for node in control.objects('dpunode'):
                if requested(node):
                    reboot_pair(control, node, control.objects('dpu'), record, legacy_serial=args.legacy_serial)
            time.sleep(2)


if __name__ == '__main__':
    try:
        main()
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
        detail = error.stderr or '(no diagnostic output)'
        if isinstance(detail, bytes):
            detail = detail.decode(errors='replace')
        print('External reboot command failed.', file=sys.stderr)
        print('  command: ' + shlex.join(error.cmd), file=sys.stderr)
        if isinstance(error, subprocess.TimeoutExpired):
            print(f'  timeout: {error.timeout} seconds', file=sys.stderr)
        else:
            print(f'  exit code: {error.returncode}', file=sys.stderr)
        print('  system error: ' + detail.strip()[-2000:], file=sys.stderr)
        sys.exit(1)
