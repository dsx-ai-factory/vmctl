#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Stage public test helpers through vm's guest shell, then configure isolation."""
import argparse
import base64
from pathlib import Path
import subprocess

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--machine', default='nico-netris-offline-controller')
parser.add_argument('--helpers-only', action='store_true', help='Refresh helper scripts without restarting initialization')
parser.add_argument('--oob', action='store_true', help='Add the NICo BMC subnet address for the OOB demo')
parser.add_argument('--license-on-boot', action='store_true', help='Install runtime license boot service in a cached controller')
args = parser.parse_args()

here = Path(__file__).resolve().parent
files = {
    'acceptance.py': here / 'acceptance.py',
    'database-containers.py': here / 'database-containers.py',
    'stability.py': here / 'stability.py',
    'ready.sh': here.parents[1] / 'netris-controller/build/ready.sh',
    'emulation-probes.py': here.parent / 'netris-bootstrap/emulation-probes.py',
    'wait-controller.sh': here.parent / 'arista-enrollment/wait-controller.sh',
    'controller-api.py': here.parent / 'arista-enrollment/controller-api.py',
    'controller-network.sh': here / 'controller-network.sh',
    'configure-management-dns.py': here.parents[1] / 'configure-management-dns.py',
}
if args.license_on_boot:
    for name in ('apply-license.py', 'apply-license.sh', 'netris-license.service'):
        files[name] = here.parents[1] / 'netris-controller/build' / name
payload = 'set -euo pipefail\numask 077\ninstall -d -m 0700 /var/lib/netris-enrollment\n'
for name, source in files.items():
    payload += f"base64 -d > /var/lib/netris-enrollment/{name} <<'PAYLOAD'\n"
    content = source.read_bytes()
    if args.oob and name == 'controller-network.sh':
        content = content.replace(b'addresses: [10.78.0.10/24]',
                                  b'addresses: [10.78.0.10/24, 192.168.50.2/24]')
    payload += base64.b64encode(content).decode() + '\nPAYLOAD\n'
# Refresh the predicate too: cached images may contain deployment-only readiness.
payload += 'install -m 0755 /var/lib/netris-enrollment/ready.sh /usr/local/libexec/netris/ready.sh\n'
if args.license_on_boot:
    payload += 'install -m 0644 /var/lib/netris-enrollment/apply-license.py /usr/local/libexec/netris/apply-license.py\n'
    payload += 'install -m 0755 /var/lib/netris-enrollment/apply-license.sh /usr/local/libexec/netris/apply-license.sh\n'
    payload += 'install -m 0644 /var/lib/netris-enrollment/netris-license.service /etc/systemd/system/netris-license.service\n'
    payload += 'systemctl daemon-reload\nsystemctl enable netris-license.service\n'
if not args.helpers_only:
    payload += 'bash /var/lib/netris-enrollment/controller-network.sh\n'
subprocess.run(['vm', 'shell', args.machine, '--', 'sudo', 'bash', '-s'],
               input=payload.encode(), check=True, timeout=300)
