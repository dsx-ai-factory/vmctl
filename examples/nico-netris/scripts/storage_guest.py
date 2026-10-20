# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Guest payload for the root topology's persistent NFS volume."""
import json
from pathlib import Path
import subprocess


def run(args):
    return subprocess.run(args, check=True, capture_output=True, text=True).stdout


def prepare_volume():
    device = '/dev/vdb'
    rows = json.loads(run(['lsblk', '-J', '-b', '-o', 'NAME,TYPE,SIZE,FSTYPE,MOUNTPOINTS', device]))['blockdevices']
    if (len(rows) != 1 or rows[0]['type'] != 'disk'
            or rows[0]['size'] != 34359738368 or rows[0].get('children')):
        raise RuntimeError('Expected the demo 32 GiB unpartitioned data volume at /dev/vdb')
    disk = rows[0]
    if not disk.get('fstype'):
        if any(disk.get('mountpoints') or []) or run(['wipefs', '--no-act', '--noheadings', device]).strip():
            raise RuntimeError('Refusing to format a mounted or previously initialized volume')
        run(['mkfs.ext4', '-L', 'nico-netris-nfs', device])
    elif disk['fstype'] != 'ext4':
        raise RuntimeError('Expected ext4 data volume at /dev/vdb; found ' + disk['fstype'])
    else:
        # Reuse only our own filesystem, never an unrelated ext4 disk.
        if run(['blkid', '-s', 'LABEL', '-o', 'value', device]).strip() != 'nico-netris-nfs':
            raise RuntimeError('Existing ext4 volume lacks the nico-netris-nfs label')
        mounts = [m for m in disk.get('mountpoints', []) if m]
        if any(m != '/srv/nfs/vpc' for m in mounts):
            raise RuntimeError('Storage volume is mounted outside /srv/nfs/vpc')
    uuid = run(['blkid', '-s', 'UUID', '-o', 'value', device]).strip()
    if not uuid:
        raise RuntimeError('Storage volume has no filesystem UUID')
    return uuid


def configure_export(uuid):
    run(['/usr/local/sbin/vm-nfs-configure', '--uuid', uuid,
         '--address', '198.18.250.10', '--client', '10.123.0.0/24'])
    path = Path('/srv/nfs/vpc/qualification')
    path.mkdir(exist_ok=True)
    path.chmod(0o770)
    run(['chown', '1000:1000', str(path)])
    print('Persistent NFS export configured; allowed client pool 10.123.0.0/24.')
