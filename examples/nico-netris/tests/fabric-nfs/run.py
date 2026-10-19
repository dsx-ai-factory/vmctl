#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Qualify the two-ToR data path with a temporary VLAN, without claiming a VPC."""
import fcntl
import importlib.util
from pathlib import Path
import signal
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


demo = load('demo', ROOT / 'run-demo.py')
bootstrap = load('bootstrap', ROOT / 'bootstrap-switch.py')


def configure(number, restore=False):
    console = bootstrap.Console(f'nico-netris-demo-tor{number}')
    try:
        console.send('')
        console.expect(r'login:\s*$', 120)
        console.send('admin')
        console.expect(r'^\S+>\s*$', 120)
        console.command('enable')
        commands = ['configure terminal']
        access, trunk = ((1, 5) if number == 1 else (2, 1))
        if not restore:
            commands += ['vlan 4090', 'exit']
        for port, mode in ((access, 'access'), (trunk, 'trunk')):
            commands += [f'interface Ethernet{port}', 'switchport']
            if restore:
                commands += ['switchport mode access', 'switchport access vlan 1',
                             'no switchport trunk allowed vlan']
            else:
                commands += ['switchport mode ' + mode,
                             'switchport access vlan 4090' if mode == 'access' else
                             'switchport trunk allowed vlan 4090', 'no shutdown']
            commands += ['exit']
        if restore:
            commands += ['no vlan 4090']
        commands += ['end', 'disable']
        for command in commands:
            console.command(command)
        console.send('exit')
        console.expect(r'login:\s*$', 120)
    finally:
        console.close()


def wait_prepared():
    deadline = time.monotonic() + 3600
    while True:
        result = subprocess.run(['vm', 'shell', demo.NETRIS, '--', 'sudo', 'cat',
                                 '/var/lib/netris-enrollment/switches-prepared'],
                                capture_output=True, text=True, timeout=60)
        if result.returncode == 0 and result.stdout.strip() == 'tor1,tor2':
            return
        if time.monotonic() >= deadline:
            raise RuntimeError('Switch preparation did not complete within one hour')
        print('[fabric] waiting for both switches to finish bootstrap', flush=True)
        time.sleep(20)


def arm_commands(number, restore=False):
    access, trunk = (('swp1', 'swp5') if number == 1 else ('swp2', 'swp1'))
    if restore:
        return [['ip', 'link', 'set', port, 'nomaster'] for port in (access, trunk)] + [
            ['ip', 'link', 'del', 'br-qualify']]
    commands = [['ip', 'link', 'add', 'br-qualify', 'type', 'bridge', 'vlan_filtering', '1'],
                ['ip', 'link', 'set', 'br-qualify', 'mtu', '9000', 'up']]
    for port in (access, trunk):
        commands += [['ip', 'link', 'set', port, 'mtu', '9216', 'up'],
                     ['ip', 'link', 'set', port, 'master', 'br-qualify'],
                     ['bridge', 'vlan', 'del', 'dev', port, 'vid', '1'],
                     ['bridge', 'vlan', 'add', 'dev', port, 'vid', '4090'] +
                     (['pvid', 'untagged'] if port == access else [])]
    return commands


def configure_arm(number, restore=False):
    script = 'import subprocess\n'
    script += 'for command in ' + repr(arm_commands(number, restore)) + ':\n    subprocess.run(command, check=True)\n'
    demo.command(['vm', 'shell', f'nico-netris-demo-tor{number}', '--', 'sudo', 'python3', '-'],
                 input=script, text=True, timeout=120)


def main():
    demo.verify_client()
    directory = ROOT / 'output'
    directory.mkdir(exist_ok=True)
    with (directory / 'qualification.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        wait_prepared()
        print("[fabric] all switches prepared; configuring temporary data VLAN", flush=True)
        touched = []
        try:
            for number in (1, 2):
                print(f"[fabric] configuring ToR{number} data ports", flush=True)
                touched.append(number)
                configure_arm(number)
            print("[fabric] waiting for data-port convergence", flush=True)
            # Allow ordinary spanning-tree convergence before starting the probes.
            time.sleep(35)
            demo.command(['bash', str(ROOT / 'tests/images/run.sh'), str(HERE / 'vm.yaml')], timeout=1800)
            print('[fabric] PASS: MTU and NFS acceptance through both ToRs on test VLAN 4090; not a managed VPC', flush=True)
        finally:
            errors = []
            for number in reversed(touched):
                try:
                    configure_arm(number, restore=True)
                except (OSError, RuntimeError, subprocess.TimeoutExpired) as error:
                    errors.append(str(error))
            if errors:
                raise RuntimeError('Failed to restore test fabric ports: ' + '; '.join(errors))


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    main()
