#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Initialize an unenrolled ARM switch image using instance-specific settings.

Example: netris-arm-configure --hostname arm-switch --loopback 10.78.255.81/32
  --port swp1=02:00:00:81:01:01 --port swp2=02:00:00:81:02:01
  --management 02:00:00:81:00:01=192.168.50.81/24 --agent-config /root/enrollment.conf
Agent credentials are copied privately and are never part of the image.
"""
import argparse
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess


def write_management(path, mac, address):
    path.write_text(f"[Match]\nMACAddress={mac}\n[Network]\nAddress={address}\nDHCP=no\nIPv6AcceptRA=no\n")
    path.chmod(0o644)  # systemd-networkd reads configuration as its own user.


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--hostname', required=True)
    parser.add_argument('--loopback', required=True)
    parser.add_argument('--port', action='append', required=True, help='swpN=MAC')
    parser.add_argument('--management', help='MAC=address/prefix')
    parser.add_argument('--agent-config', type=Path)
    args = parser.parse_args()
    if not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9-]{0,62}', args.hostname):
        parser.error('Invalid hostname')
    ports = {}
    for value in args.port:
        port, mac = value.split('=', 1)
        if not re.fullmatch(r'swp[0-9]+', port) or not re.fullmatch(r'(?:[0-9a-f]{2}:){5}[0-9a-f]{2}', mac):
            parser.error('Expected swpN=lowercase-MAC')
        if port in ports or mac in ports.values():
            parser.error('Duplicate managed port or MAC')
        ports[port] = mac
    loopback = str(ipaddress.IPv4Interface(args.loopback))
    if not loopback.endswith('/32'):
        parser.error('Loopback must be an IPv4 /32')
    links = json.loads(subprocess.check_output(['ip', '-j', 'link']))
    for mac in ports.values():
        if sum(link.get('address') == mac for link in links) != 1:
            parser.error('Managed port MAC does not match one guest interface: ' + mac)
    management = None
    if args.management:
        mac, address = args.management.split('=', 1)
        if not re.fullmatch(r'(?:[0-9a-f]{2}:){5}[0-9a-f]{2}', mac) or mac in ports.values():
            parser.error('Management needs a separate valid MAC')
        address = str(ipaddress.ip_interface(address))
        if sum(link.get('address') == mac for link in links) != 1:
            parser.error('Management MAC does not match one guest interface')
        management = (mac, address)
    credentials = args.agent_config.read_bytes() if args.agent_config else None
    os.umask(0o077)
    configuration = {'hostname': args.hostname, 'loopback': loopback, 'ports': ports}
    Path('/etc/vm-netris-switch.json').write_text(json.dumps(configuration, indent=2))
    subprocess.run(['hostnamectl', 'set-hostname', args.hostname], check=True)
    if management:
        mac, address = management
        write_management(Path('/etc/systemd/network/05-netris-management.network'), mac, address)
        subprocess.run(['networkctl', 'reload'], check=True)
        interface = next(x['ifname'] for x in links if x.get('address') == mac)
        subprocess.run(['networkctl', 'reconfigure', interface], check=True)
    if credentials is not None:
        target = Path('/root/netris-switch-probe.conf')
        target.write_bytes(credentials)
        target.chmod(0o600)
    subprocess.run(['systemctl', 'restart', 'netris-native-restore.service'], check=True)
    subprocess.run(['systemctl', 'start', 'netris-arm-agent.timer', 'netris-arm-monitor.service'], check=True)
    print('Configured ARM software switch; credentials remain root-only')


if __name__ == '__main__':
    main()
