#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Persist the provisioning transit and CP return route before tenant allocation."""
import ipaddress
import os
import shlex
import subprocess
import sys


def configuration(env):
    tenant = ipaddress.IPv4Network(
        f"{env.get('NICO_LOCAL_TENANT_IP_PREFIX', '10.123.0.0')}/"
        f"{env.get('NICO_LOCAL_VPC_PREFIX_LENGTH', '29')}")
    site = ipaddress.IPv4Network(
        f"{env.get('NICO_LOCAL_SITE_IP_PREFIX', '10.123.0.0')}/"
        f"{env.get('NICO_LOCAL_SITE_IP_PREFIX_LENGTH', '24')}")
    transit = ipaddress.IPv4Network(
        env.get('NICO_LOCAL_PROVISIONING_TRANSIT_CIDR', '10.125.0.0/30'))
    if transit.prefixlen != 30:
        raise ValueError('provisioning transit must be an IPv4 /30')
    if not tenant.subnet_of(site):
        raise ValueError('tenant prefix must be contained in the configured site prefix')
    for reserved in (site, ipaddress.IPv4Network('192.168.49.0/24'),
                     ipaddress.IPv4Network('192.168.50.0/24'),
                     ipaddress.IPv4Network('192.168.51.0/24'),
                     ipaddress.IPv4Network('10.120.0.0/24')):
        if transit.overlaps(reserved):
            raise ValueError(f'provisioning transit overlaps lab network {reserved}')
    tor, control = list(transit.hosts())
    return {
        'tor': ('cp-uplink', '05-nico-cp-uplink.network',
                f'[Network]\nAddress={tor}/30\n'),
        'nico-oob': ('nico-vm-oob', '05-vm-nico-oob.network',
                     '[Network]\nAddress=192.168.50.250/24\n'),
        'nico': ('nico-vm-fabric', '05-vm-nico-fabric.network',
                 f'[Network]\nAddress={control}/30\nIPv4Forwarding=yes\n\n'
                 f'[Route]\nDestination={tenant}\nGateway={tor}\n'),
    }


def guest_script(interface, network_file, contents):
    # Drop-ins survive the control-plane runtime's regeneration of its base file.
    # Changing retained routing needs an explicit migration, not a second route.
    directory = f'/etc/systemd/network/{network_file}.d'
    target = f'{directory}/50-nico-provisioning.conf'
    return f'''set -eu
ip link show dev {shlex.quote(interface)} >/dev/null
test -f /etc/systemd/network/{shlex.quote(network_file)}
contents={shlex.quote(contents.rstrip())}
target={shlex.quote(target)}
if [ -f "$target" ] && [ "$(cat "$target")" != "$contents" ]; then
  printf '%s\\n' 'provisioning routing configuration has changed' \\
    "  existing configuration: $target" \\
    '  hint: plan migration of the retained transit and tenant routes before replacing this file' >&2
  exit 1
fi
install -d -m 0755 {shlex.quote(directory)}
printf '%s\\n' "$contents" > "$target"
chmod 0644 "$target"
networkctl reload
networkctl reconfigure {shlex.quote(interface)}
'''


def main():
    try:
        configs = configuration(os.environ)
        for role, values in configs.items():
            machine = 'nico' if role == 'nico-oob' else role
            subprocess.run([os.environ.get('VM_BIN', 'vm'), 'shell',
                            f'nico-local-dpf-{machine}', '--', 'sudo', '-n',
                            'sh', '-ec', guest_script(*values)], check=True, timeout=150)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f'cannot configure provisioning transit and return route\n'
              f'  system error: {error}', file=sys.stderr)
        return 1
    print('Provisioning transit and control-plane tenant return route configured.')
    return 0


if __name__ == '__main__':
    sys.exit(main())
