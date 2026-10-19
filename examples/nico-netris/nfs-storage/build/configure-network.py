#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Persist the example's storage data address and jumbo MTU using networkd."""
import argparse
import ipaddress
import json
from pathlib import Path
import re
import subprocess


def network(mac, address, gateway):
    if not re.fullmatch(r'(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}', mac):
        raise ValueError('Invalid storage MAC')
    interface = ipaddress.IPv4Interface(address)
    router = ipaddress.IPv4Address(gateway)
    if router not in interface.network or router == interface.ip:
        raise ValueError('Storage gateway must be a different address in its subnet')
    return (f'[Match]\nMACAddress={mac}\n\n[Link]\nMTUBytes=9000\n\n'
            f'[Network]\nAddress={interface}\nGateway={router}\nDHCP=no\nIPv6AcceptRA=no\n')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--mac', default='52:54:00:6e:01:01')
    parser.add_argument('--address', default='198.18.250.10/24')
    parser.add_argument('--gateway', default='198.18.250.1')
    args = parser.parse_args()
    content = network(args.mac, args.address, args.gateway)
    links = json.loads(subprocess.check_output(['ip', '-j', 'link'], text=True))
    matches = [link['ifname'] for link in links if link.get('address', '').lower() == args.mac.lower()]
    if len(matches) != 1:
        raise RuntimeError('Expected one storage interface with the supplied MAC')
    path = Path('/etc/systemd/network/05-nico-nfs.network')
    path.write_text(content)
    path.chmod(0o644)
    subprocess.run(['networkctl', 'reload'], check=True)
    subprocess.run(['networkctl', 'reconfigure', matches[0]], check=True)


if __name__ == '__main__':
    main()
