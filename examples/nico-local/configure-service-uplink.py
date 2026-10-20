#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Persist the provisioning transit and CP return route before tenant allocation."""
import argparse
import ipaddress
import json
import os
import shlex
import subprocess
import sys
import time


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


def configure_oob(vm, machine, seconds=300):
    interface, network_file, contents = configuration({})['nico-oob']
    address = ipaddress.IPv4Interface(contents.split('Address=', 1)[1].strip())
    script = guest_script(interface, network_file, contents)
    guest = [vm, 'shell', machine, '--', 'sudo', '-n']
    deadline = time.monotonic() + seconds
    probe = ('test -f ' + shlex.quote('/etc/systemd/network/' + network_file)
             + ' && ip link show dev ' + shlex.quote(interface) + ' >/dev/null')
    while True:
        result = subprocess.run(guest + ['sh', '-ec', probe], capture_output=True, timeout=45)
        if result.returncode == 0:
            break
        if result.returncode != 1:
            result.check_returncode()
        if time.monotonic() >= deadline:
            raise RuntimeError(f'NICo runtime bridge {interface} did not appear within {seconds} seconds')
        print('Waiting for NICo runtime networking', flush=True)
        time.sleep(5)
    subprocess.run(guest + ['sh', '-ec', script], check=True, timeout=150)
    # networkctl reconfigure can return before networkd installs the address.
    deadline = time.monotonic() + 30
    while True:
        result = subprocess.run(guest + ['ip', '-j', '-4', 'address', 'show', 'dev', interface],
                                check=True, capture_output=True, text=True, timeout=30)
        links = json.loads(result.stdout)
        if any(item.get('local') == str(address.ip) and item.get('prefixlen') == address.network.prefixlen
               for link in links for item in link.get('addr_info', [])):
            print(f'NICo OOB address {address} is active on {interface}', flush=True)
            return
        if time.monotonic() >= deadline:
            raise RuntimeError(f'NICo OOB address {address} was not installed on {interface} within 30 seconds')
        time.sleep(2)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--control-machine', default='nico-local-dpf-nico')
    parser.add_argument('--tor-machine', default='nico-local-dpf-tor')
    parser.add_argument('--oob-only', action='store_true',
                        help='Configure only the shared NICo OOB address; leave fabric routing to its owner')
    args = parser.parse_args()
    vm = os.environ.get('VM_BIN', 'vm')
    try:
        if args.oob_only:
            configure_oob(vm, args.control_machine)
            return 0
        configs = configuration(os.environ)
        for role, values in configs.items():
            if role == 'nico-oob':
                configure_oob(vm, args.control_machine)
                continue
            machine = args.tor_machine if role == 'tor' else args.control_machine
            subprocess.run([vm, 'shell', machine, '--', 'sudo', '-n',
                            'sh', '-ec', guest_script(*values)], check=True, timeout=150)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'cannot configure provisioning transit and return route\n'
              f'  system error: {error}', file=sys.stderr)
        return 1
    print('Provisioning transit and control-plane tenant return route configured.')
    return 0


if __name__ == '__main__':
    sys.exit(main())
