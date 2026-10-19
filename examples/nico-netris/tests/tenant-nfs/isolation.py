#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run inside a tenant host: verify DPU path, fresh NFS access or network denial."""
import argparse
import errno
import ipaddress
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import uuid


def tenant_route(server, cidr):
    routes = json.loads(subprocess.check_output(['ip', '-j', 'route', 'get', server], text=True))
    route = routes[0]
    source = route.get('prefsrc') or route.get('src')
    if not source or ipaddress.ip_address(source) not in ipaddress.ip_network(cidr):
        raise RuntimeError('NFS route does not use the assigned tenant prefix: ' + json.dumps(route))
    if not route.get('gateway'):
        raise RuntimeError('NFS route must traverse the tenant DPU gateway')
    # Failure to reach our own gateway must never count as tenant isolation.
    subprocess.run(['ping', '-I', source, '-c', '3', '-W', '3', route['gateway']],
                   check=True, timeout=15, capture_output=True)
    return source


class StorageUnavailable(RuntimeError):
    """The positive probe has not yet reached storage."""


def check_tcp(server, source, expect):
    try:
        with socket.create_connection((server, 2049), timeout=10, source_address=(source, 0)):
            pass
    except OSError as error:
        if expect == 'deny' and (isinstance(error, TimeoutError) or
                error.errno in (errno.ETIMEDOUT, errno.EHOSTUNREACH, errno.ENETUNREACH)):
            return
        if expect == 'allow' and (isinstance(error, TimeoutError) or error.errno in
                (errno.ETIMEDOUT, errno.EHOSTUNREACH, errno.ENETUNREACH, errno.ECONNREFUSED)):
            raise StorageUnavailable('NFS TCP probe failed without proving the expected access policy') from error
        raise RuntimeError('NFS TCP probe failed without proving the expected access policy') from error
    if expect == 'deny':
        raise RuntimeError('Isolation failed: VPC 2 can reach storage TCP port 2049')


def check_mount(server, export, expect):
    mount = Path(tempfile.mkdtemp(prefix='nico-netris-isolation-', dir='/mnt'))
    mounted = False
    try:
        result = subprocess.run(['mount', '-t', 'nfs4', '-o',
            'vers=4.2,proto=tcp,soft,timeo=10,retrans=1,retry=0,nosuid,nodev',
            server + ':' + export, str(mount)], capture_output=True, text=True, timeout=45)
        mounted = result.returncode == 0
        if expect == 'deny':
            if mounted:
                raise RuntimeError('Isolation failed: VPC 2 mounted the NFS export')
            print('PASS: tenant gateway reachable; storage TCP blocked; NFS mount failed', flush=True)
            return
        if not mounted:
            raise RuntimeError('VPC 1 failed to mount the NFS export: ' + result.stderr.strip())
        # The prepared export provides a UID 1000-owned qualification directory.
        # Perform an actual write/fsync/read as that tenant UID, not root.
        target = mount / 'qualification' / ('isolation-' + uuid.uuid4().hex)
        payload = (b'NICo Netris tenant isolation\n' * 4096)
        child = '''import os,sys
os.setgroups([]);os.setgid(1000);os.setuid(1000)
p=sys.argv[1];data=b'NICo Netris tenant isolation\\n'*4096
try:
 with open(p,'xb') as f:f.write(data);f.flush();os.fsync(f.fileno())
 with open(p,'rb') as f:
  if f.read()!=data:raise RuntimeError('NFS readback mismatch')
finally:
 if os.path.exists(p):os.unlink(p)
'''
        subprocess.run(['python3', '-c', child, str(target)], check=True, timeout=60)
        print(f'PASS: VPC 1 NFS mount/write/fsync/read ({len(payload)} bytes)', flush=True)
    finally:
        # Even a timed-out mount command can leave a mounted filesystem.
        probe = subprocess.run(['mountpoint', '-q', str(mount)], check=False)
        if probe.returncode == 0:
            subprocess.run(['umount', str(mount)], check=True, timeout=20)
        elif probe.returncode != 32:
            raise RuntimeError('Could not determine whether qualification mount needs cleanup')
        mount.rmdir()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--server', required=True)
    parser.add_argument('--export', required=True)
    parser.add_argument('--tenant-cidr', required=True)
    parser.add_argument('--expect', choices=('allow', 'deny'), required=True)
    parser.add_argument('--wait-seconds', type=int, default=0)
    args = parser.parse_args()
    source = tenant_route(args.server, args.tenant_cidr)
    deadline = time.monotonic() + args.wait_seconds
    while True:
        try:
            check_tcp(args.server, source, args.expect)
            break
        except StorageUnavailable:
            if time.monotonic() >= deadline:
                raise
            print('Waiting for storage forwarding after attachment', flush=True)
            time.sleep(10)
    check_mount(args.server, args.export, args.expect)


if __name__ == '__main__':
    main()
