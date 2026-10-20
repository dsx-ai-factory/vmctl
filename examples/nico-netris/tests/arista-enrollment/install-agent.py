#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run inside the controller; send enrollment credentials only over SSH stdin."""
import argparse
import ipaddress
import base64
import hashlib
import json
import re
from pathlib import Path
import shlex
import subprocess

def copy_rpm(ssh, rpm, expected, directory='/mnt/flash/netris-cache/arista'):
    destination = directory + '/' + rpm.name
    partial = destination + '.partial'
    def remote(words, **kwargs):
        return subprocess.run(ssh[:-1] + ['bash sudo ' + shlex.join(words)],
                              check=True, **kwargs)
    remote(['mkdir', '-p', directory], capture_output=True, timeout=90)
    try:
        with rpm.open('rb') as source:
            # tee echoes the entire RPM back over SSH even if local stdout is
            # discarded. dd writes silently on the remote end instead.
            remote(['dd', 'of=' + partial, 'bs=65536'], stdin=source,
                   stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=1800)
        actual = remote(['sha256sum', partial], capture_output=True, text=True,
                        timeout=120).stdout.split()
        if not actual or actual[0] != expected:
            raise RuntimeError('Switch-side cached agent checksum mismatch')
        remote(['mv', '-f', partial, destination], capture_output=True, timeout=90)
    finally:
        remote(['rm', '-f', partial], capture_output=True, timeout=90)


def validate_release(version, release):
    expected = release['controller']
    if not re.fullmatch(re.escape(expected) + r'(?:[.-][A-Za-z0-9.-]+)?', version):
        raise ValueError('Enrollment controller version does not match the cached release')
    if not re.fullmatch(r'[0-9]+(?:\.[0-9]+)+', release['arista']):
        raise ValueError('Invalid cached Arista release')


def enrollment_controller(value):
    # Netris 4.18 can emit the controller's OOB IP in its enrollment command.
    hostname = 'netris.nico-netris.test'
    if value not in (hostname, '::hostName::', '192.168.50.2'):
        raise ValueError('Unexpected enrollment controller')
    return hostname


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--switch', choices=('tor1', 'tor2', 'oob'), default='tor1')
    parser.add_argument('--management', default='10.77.0.11')
    parser.add_argument('--loopback', default='10.77.255.11')
    options = parser.parse_args()
    ipaddress.IPv4Address(options.management)
    ipaddress.IPv4Address(options.loopback)
    cache = Path('/usr/local/libexec/netris/cache')
    release = json.loads((cache / 'release.json').read_text())
    state = Path('/var/lib/netris-enrollment')
    response = json.loads((state / (options.switch + '-install.json')).read_text())
    words = shlex.split(response['data'])
    args = words[words.index('--') + 1:]
    expected = {'--lo', '--controller', '--ctl-version', '--hostname', '--auth', '--node-type', '--hw-nos'}
    if len(args) != 2 * len(expected) or set(args[::2]) != expected:
        raise ValueError('Unexpected enrollment options; review the controller response privately')
    values = dict(zip(args[::2], args[1::2]))
    validate_release(values['--ctl-version'], release)
    if (values['--hostname'] != 'nico-netris-' + options.switch or values['--lo'] != options.loopback
            or values['--node-type'] != 'switch' or values['--hw-nos'] != 'arista_eos'
            or not values['--auth']):
        raise ValueError('Enrollment settings do not match this disposable lab')
    values['--controller'] = enrollment_controller(values['--controller'])
    installer = Path('/usr/local/libexec/netris/installer.sh').read_bytes()
    if hashlib.sha256(installer).hexdigest() != release['installer_sha256']:
        raise ValueError('Pinned installer checksum mismatch')
    rpm = cache / ('vxpd-arista-' + release['arista'] + '.rpm')
    digest = hashlib.sha256()
    with rpm.open('rb') as source:
        for block in iter(lambda: source.read(1024 * 1024), b''):
            digest.update(block)
    if digest.hexdigest() != release['arista_sha256']:
        raise ValueError('Cached Arista agent checksum mismatch')
    url = b'${MINIO_URL}/arista/vxpd-arista-${ARISTA_RPM_TAG}.rpm'
    if installer.count(url) != 1:
        raise ValueError('Pinned installer download step changed')
    installer = installer.replace(url, b'file:///mnt/flash/netris-cache/arista/vxpd-arista-${ARISTA_RPM_TAG}.rpm')
    command = shlex.join(['bash', '/mnt/flash/netris-installer.sh'] +
                         [word for pair in values.items() for word in pair])
    payload = ('set -euo pipefail\numask 077\n'
               "base64 -d > /mnt/flash/netris-installer.sh <<'NETRIS_PAYLOAD'\n" +
               base64.b64encode(installer).decode() + '\nNETRIS_PAYLOAD\n' +
               command + ' > /mnt/flash/netris-install.log 2>&1\n' +
               'echo "Netris agent installer completed; detailed log remains private on the switch"\n')
    ssh = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes',
           '-o', f'UserKnownHostsFile={state}/known_hosts', '-o', 'ConnectTimeout=30',
           '-i', str(state / 'switch-key'), 'admin@' + options.management, 'bash sudo bash -s']
    copy_rpm(ssh, rpm, digest.hexdigest())
    result = subprocess.run(ssh, input=payload.encode(), timeout=1800, capture_output=True)
    if result.returncode or b'Netris agent installer completed;' not in result.stdout:
        raise SystemExit(f'Agent installation failed with exit {result.returncode}; inspect the private switch log')

    print('Netris agent installer completed; verify extension and controller connectivity separately')


if __name__ == '__main__':
    main()
