#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise forwarding, VLAN withdrawal and reboot on disposable image-test VMs.

Use installed vm matching the host daemon. Requires the isolated image-test
stack and a full NVUE fixture; the caller owns stack cleanup after this test.
"""
import argparse
import copy
import json
import subprocess
import time
import yaml


def guest(machine, *args, check=True):
    return subprocess.run(['vm', 'shell', machine, '--', *args], text=True,
                          capture_output=True, check=check, timeout=60)


def wait_shell(machine, timeout=180):
    deadline = time.monotonic() + timeout
    while True:
        try:
            result = guest(machine, 'true', check=False)
            if result.returncode == 0:
                return
            if result.returncode != 255:
                raise RuntimeError(f'{machine}: guest readiness command failed ({result.returncode})')
        except subprocess.TimeoutExpired:
            pass
        if time.monotonic() >= deadline:
            raise RuntimeError(f'{machine}: authenticated guest shell did not become ready')
        time.sleep(2)


def apply(machine, document):
    script = ('from pathlib import Path\n'
              'Path("/opt/netris/etc/nvue/00-netris.yaml").write_text(' + repr(yaml.safe_dump(document)) + ')\n')
    guest(machine, 'sudo', 'python3', '-c', script)
    guest(machine, 'sudo', 'nv', 'config', 'replace', '/opt/netris/etc/nvue/00-netris.yaml')
    guest(machine, 'sudo', 'nv', 'config', 'apply', '-y')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--switch', default='netris-arm-image-smoke')
    parser.add_argument('--client', default='netris-arm-image-client-a')
    parser.add_argument('--client-b', default='netris-arm-image-client-b')
    parser.add_argument('--destination', default='198.18.83.2')
    parser.add_argument('--fixture', required=True)
    args = parser.parse_args()
    with open(args.fixture) as source:
        document = yaml.safe_load(source)
    for machine in (args.switch, args.client, args.client_b):
        wait_shell(machine)
    guest(args.switch, 'sudo', 'test', '!', '-e', '/root/netris-switch-probe.conf')
    guest(args.switch, 'sudo', 'netris-arm-configure', '--hostname', args.switch,
          '--loopback', '10.78.255.83/32', '--port', 'swp1=02:00:00:83:01:01',
          '--port', 'swp2=02:00:00:83:02:01')
    for machine, number in ((args.client, 1), (args.client_b, 2)):
        script = ('import json,subprocess\n'
                  'links=json.loads(subprocess.check_output(["ip","-j","link"]))\n'
                  'dev=next(x["ifname"] for x in links if x.get("address")=="02:00:00:83:0' + str(number) + ':02")\n'
                  'subprocess.run(["ip","link","set",dev,"up"],check=True)\n'
                  'subprocess.run(["ip","address","replace","198.18.83.' + str(number) + '/24","dev",dev],check=True)\n')
        guest(machine, 'sudo', 'python3', '-c', script)
    apply(args.switch, document)
    guest(args.client, 'ping', '-c', '3', '-W', '2', args.destination)
    print('PASS: fresh-image forwarding', flush=True)
    withdrawn = copy.deepcopy(document)
    withdrawn[0]['set']['interface']['swp2'].pop('bridge')
    try:
        apply(args.switch, withdrawn)
        result = guest(args.client, 'ping', '-c', '3', '-W', '1', args.destination, check=False)
        if result.returncode != 1:
            raise RuntimeError('Withdrawal must produce packet loss, not success or a probe error')
        print('PASS: withdrawing swp2 stops forwarding', flush=True)
    finally:
        apply(args.switch, document)
    guest(args.client, 'ping', '-c', '3', '-W', '2', args.destination)
    print('PASS: restoring swp2 restores forwarding', flush=True)
    before = guest(args.switch, 'cat', '/proc/sys/kernel/random/boot_id').stdout.strip()
    subprocess.run(['vm', 'restart', args.switch], check=True, timeout=120, capture_output=True)
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline:
        result = guest(args.switch, 'cat', '/proc/sys/kernel/random/boot_id', check=False)
        if result.returncode == 0 and result.stdout.strip() != before:
            break
        time.sleep(3)
    else:
        raise RuntimeError('Fresh image did not acquire a new boot ID')
    guest(args.switch, 'sudo', 'systemctl', 'is-active', '--quiet', 'netris-native-restore.service')
    guest(args.client, 'ping', '-c', '3', '-W', '2', args.destination)
    print('PASS: new boot ID and forwarding restored after reboot', flush=True)
    guest(args.switch, 'sudo', 'python3', '/usr/local/libexec/netris-check-native.py')
    print(json.dumps({'forwarding': True, 'withdrawal': True, 'restore': True, 'reboot': True, 'native_health': True}))


if __name__ == '__main__':
    main()
