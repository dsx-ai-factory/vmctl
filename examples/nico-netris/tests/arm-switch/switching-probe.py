#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise real Linux VLAN switching in the disposable ARM test stack.

Run on the VM host after stack up. This does not establish Netris acceptance.
"""
import json
import subprocess


def guest(machine, *args, check=True):
    return subprocess.run(['vm', 'shell', machine, '--', *args],
                          check=check, capture_output=True, text=True, timeout=40)


def port(machine, mac):
    links = json.loads(guest(machine, 'ip', '-j', 'link').stdout)
    matches = [link['ifname'] for link in links if link.get('address') == mac]
    if len(matches) != 1:
        raise RuntimeError(f'{machine}: expected exactly one NIC with MAC {mac}')
    return matches[0]


def root(machine, *args):
    return guest(machine, 'sudo', *args)


def ping(expected):
    result = guest('netris-arm-client-a', 'ping', '-n', '-c', '3', '-W', '1',
                   '192.0.2.2', check=False)
    if result.returncode not in (0, 1):
        raise RuntimeError(f'Ping could not run: {result.stderr}')
    if (result.returncode == 0) != expected:
        raise RuntimeError(f'Expected reachable={expected}: {result.stdout}')
    print(f'PASS: client-to-client reachable={expected}', flush=True)


def main():
    switch = 'netris-arm-probe'
    for machine in (switch, 'netris-arm-client-a', 'netris-arm-client-b'):
        arch = guest(machine, 'uname', '-m').stdout.strip()
        if arch != 'aarch64':
            raise RuntimeError(f'{machine}: unexpected architecture {arch}')
    for suffix, address, mac in [('a', '192.0.2.1/24', '02:00:00:81:01:02'),
                                 ('b', '192.0.2.2/24', '02:00:00:81:02:02')]:
        machine = 'netris-arm-client-' + suffix
        nic = port(machine, mac)
        root(machine, 'ip', 'address', 'replace', address, 'dev', nic)
        root(machine, 'ip', 'link', 'set', nic, 'up')
    mgmt = port(switch, '02:00:00:81:00:01')
    root(switch, 'ip', 'address', 'replace', '192.168.50.81/24', 'dev', mgmt)
    root(switch, 'ip', 'link', 'set', mgmt, 'up')
    result = guest(switch, 'python3', '-c',
        'import socket; s=socket.create_connection(("192.168.50.2",50051),5); '
        's.close(); print("PASS: controller TCP 50051 reachable")')
    print(result.stdout.strip(), flush=True)
    ports = [port(switch, mac) for mac in
             ('02:00:00:81:01:01', '02:00:00:81:02:01')]
    ping(False)
    root(switch, 'ip', 'link', 'add', 'br-probe', 'type', 'bridge',
         'vlan_filtering', '1', 'vlan_default_pvid', '0')
    root(switch, 'ip', 'link', 'set', 'br-probe', 'up')
    for nic in ports:
        root(switch, 'ip', 'link', 'set', nic, 'master', 'br-probe')
        root(switch, 'ip', 'link', 'set', nic, 'up')
        root(switch, 'bridge', 'vlan', 'add', 'dev', nic, 'vid', '100', 'pvid', 'untagged')
    ping(True)
    root(switch, 'bridge', 'vlan', 'del', 'dev', ports[1], 'vid', '100')
    root(switch, 'bridge', 'vlan', 'add', 'dev', ports[1], 'vid', '200', 'pvid', 'untagged')
    ping(False)
    root(switch, 'bridge', 'vlan', 'del', 'dev', ports[1], 'vid', '200')
    root(switch, 'bridge', 'vlan', 'add', 'dev', ports[1], 'vid', '100', 'pvid', 'untagged')
    ping(True)
    print(root(switch, 'bridge', 'vlan', 'show').stdout, flush=True)
    print('PASS: native ARM VLAN forwarding, isolation, and restoration; '
          'configuration is temporary and not Netris-managed.', flush=True)


if __name__ == '__main__':
    main()
