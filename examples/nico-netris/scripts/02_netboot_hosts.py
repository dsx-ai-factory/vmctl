#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Retry network boot only for demo compute VMs stranded at the UEFI shell."""
import argparse
import json
import ipaddress
from pathlib import Path
import re
import subprocess
import time
from common import check_client, entry, guest


def netboot(nico, number):
    bmc = f'nico-netris-demo-host-bmc-{number}'
    mac = f'02:00:00:{number:02x}:00:04'
    links = json.loads(guest(bmc, ['ip', '-j', 'address']))
    addresses = [a['local'] for link in links if link.get('address') == mac
                 for a in link.get('addr_info', []) if a.get('scope') == 'global'
                 and ipaddress.ip_address(a['local']) in ipaddress.ip_network('192.168.50.0/24')]
    if len(addresses) != 1:
        raise RuntimeError(f'Expected one OOB address on {bmc} MAC {mac}')
    helper = Path(__file__).with_name('redfish_boot_guest.py').read_text()
    print(guest(nico, ['python3', '-'], input=helper + '\nmain(' + repr(addresses[0]) + ')\n'),
          end='', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    args = parser.parse_args()
    check_client()
    deadline = time.monotonic() + 900
    while True:
        pods = json.loads(guest(args.nico_vm, ['/usr/local/libexec/nico-local-dpu-kubectl',
            '-n', 'dpf-operator-system', 'get', 'pods', '-o', 'json']))['items']
        dhcp = [p for p in pods if p['metadata']['name'].startswith('carbide-dpf-cluster-carbide-dhcp-server-')
                and not p['metadata'].get('deletionTimestamp')]
        if len(dhcp) == 2 and all(any(c.get('type') == 'Ready' and c.get('status') == 'True'
                for c in p.get('status', {}).get('conditions', [])) for p in dhcp):
            break
        if time.monotonic() >= deadline:
            raise RuntimeError('Both DPU DHCP services did not become ready within 15 minutes')
        print('Waiting for DPU DHCP services before retrying host network boot', flush=True)
        time.sleep(10)
    for number in (1, 2):
        machine = f'nico-netris-demo-host-{number}'
        logs = subprocess.run(['vm', 'logs', machine], check=True, capture_output=True, text=True).stdout
        tail = re.sub(r'\x1b\[[0-9;?]*[A-Za-z]', '', logs[-4096:]).strip()
        if tail.endswith('Shell>'):
            netboot(args.nico_vm, number)
            print('Retried UEFI network boot: ' + machine, flush=True)
        else:
            print('Host is not stranded at the UEFI shell; left running: ' + machine, flush=True)


if __name__ == '__main__':
    entry(main)
