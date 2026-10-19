#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Configure NFS on an existing ext4 data volume; never formats a disk."""
import argparse
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def run(*args):
    return subprocess.run(args, check=True, text=True, capture_output=True).stdout


def export_clients(values):
    clients = ['*' if value == '*' else str(ipaddress.IPv4Network(value)) for value in values]
    return ' '.join(f'{client}(rw,sync,root_squash,no_subtree_check)' for client in clients)


def configure():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--uuid', required=True, help='UUID of an existing ext4 data filesystem')
    parser.add_argument('--address', required=True, help='assigned IPv4 tenant address')
    parser.add_argument('--client', required=True, action='append', help='client CIDR or * for VPC-enforced isolation; repeatable')
    args = parser.parse_args()
    if os.geteuid() != 0:
        raise ValueError('run as root inside the storage VM')
    if not re.fullmatch(r'[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}', args.uuid):
        raise ValueError('expected an ext4 filesystem UUID')
    address = ipaddress.IPv4Address(args.address)
    exports = export_clients(args.client)
    interfaces = json.loads(run('ip', '-j', '-4', 'address', 'show'))
    if not any(item.get('local') == str(address) for interface in interfaces
               for item in interface.get('addr_info', [])):
        raise ValueError(f'tenant address is not assigned: {address}')
    device = Path('/dev/disk/by-uuid') / args.uuid
    if not device.exists():
        raise ValueError(f'data filesystem is absent: {device}')
    if run('blkid', '-s', 'TYPE', '-o', 'value', str(device)).strip() != 'ext4':
        raise ValueError('data filesystem must be ext4')
    root_uuid = run('findmnt', '-n', '-o', 'UUID', '/').strip()
    if root_uuid.lower() == args.uuid.lower():
        raise ValueError('the root filesystem cannot be the data volume')
    unit = Path('/etc/systemd/system/srv-nfs-vpc.mount')
    content = f'''[Unit]
Description=NICo Netris persistent NFS data
Before=nfs-server.service
[Mount]
What={device}
Where=/srv/nfs/vpc
Type=ext4
Options=rw,nosuid,nodev
[Install]
WantedBy=multi-user.target
'''
    if unit.exists() and unit.read_text() != content:
        raise ValueError('data mount configuration differs; migrate explicitly')
    existing = subprocess.run(['findmnt', '-n', '-M', '/srv/nfs/vpc', '-o', 'UUID'],
                              check=False, text=True, capture_output=True)
    if existing.returncode not in (0, 1):
        raise ValueError(f'cannot inspect data mount: {existing.stderr.strip()}')
    if existing.returncode == 0 and existing.stdout.strip().lower() != args.uuid.lower():
        raise ValueError('another filesystem is already mounted at the export path')
    run('systemctl', 'stop', 'nfs-server.service')
    unit.write_text(content)
    override = Path('/etc/systemd/system/nfs-server.service.d')
    override.mkdir(exist_ok=True)
    (override / 'data.conf').write_text('[Unit]\nRequiresMountsFor=/srv/nfs/vpc\nBindsTo=srv-nfs-vpc.mount\nAfter=srv-nfs-vpc.mount\n')
    Path('/etc/nfs.conf.d/nico-netris.conf').write_text(
        f'[nfsd]\nvers2=n\nvers3=n\nvers4=y\nudp=n\ntcp=y\nhost={address}\n')
    Path('/etc/exports.d/nico-netris.exports').write_text(f'/srv/nfs/vpc {exports}\n')
    run('systemctl', 'daemon-reload')
    run('systemctl', 'enable', '--now', 'srv-nfs-vpc.mount')
    run('systemctl', 'unmask', 'nfs-server.service')
    run('systemctl', 'enable', '--now', 'nfs-server.service')
    run('exportfs', '-ra')
    run('systemctl', 'is-active', 'nfs-server.service')
    print('NFS configured on the persistent data volume; client file ownership must be provisioned separately.')


if __name__ == '__main__':
    try:
        configure()
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        print(f'NFS configuration failed: {error}', file=sys.stderr)
        if isinstance(error, subprocess.CalledProcessError) and error.stderr:
            print(error.stderr.strip(), file=sys.stderr)
        sys.exit(1)
