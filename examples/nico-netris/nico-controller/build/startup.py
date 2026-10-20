#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
"""Example-owned hooks called synchronously by the shared image first boot."""
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

SHARED = Path('/usr/share/nico-netris/startup')


def configure_identity(root=Path('/')):
    """Pin management identity before either MicroK8s service can start."""
    address = str(ipaddress.IPv4Address(os.environ['NICO_DPF_K8S_API_VIP']))
    if address != '192.168.50.250':
        raise ValueError('NICo/Netris management API address must match OOB address 192.168.50.250')
    directory = root / 'var/snap/microk8s/current'
    template = directory / 'certs/csr.conf.template'
    contents = template.read_text()
    # Keep Kubernetes DNS names, loopback and the Kubernetes Service IP. Never
    # import addresses belonging to hosted DPU control planes or tenant VIPs.
    if '[ alt_names ]' not in contents or 'IP.2 = 10.152.183.1' not in contents:
        raise ValueError('unexpected MicroK8s certificate template: missing management SAN section')
    lines = [line for line in contents.splitlines()
             if not re.match(r'\s*(?:IP\.\d+\s*=|#MOREIPS\s*$|DNS\.6\s*=)', line)]
    index = lines.index('[ alt_names ]') + 1
    lines[index:index] = ['IP.1 = 127.0.0.1', 'IP.2 = 10.152.183.1',
                          'IP.3 = ' + address, 'DNS.6 = nico-control-plane']
    updated = '\n'.join(lines) + '\n'
    arguments = directory / 'args/kube-apiserver'
    args = [line for line in arguments.read_text().splitlines()
            if not re.match(r'\s*--advertise-address(?:=|\s|$)', line)]
    args.append('--advertise-address=' + address)
    # Preserve bind-address: MicroK8s' local clients still need 127.0.0.1.
    if contents != updated:
        template.write_text(updated)
    updated_args = '\n'.join(args) + '\n'
    if arguments.read_text() != updated_args:
        arguments.write_text(updated_args)


def load(name):
    spec = importlib.util.spec_from_file_location(name, SHARED / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def configure(phase):
    if phase == 'runtime':
        network = load('configure-service-uplink')
        script = network.guest_script(*network.configuration({})['nico-oob'])
        subprocess.run(['sh', '-ec', script], check=True, timeout=150)
        # networkctl returns before the address has necessarily been installed.
        deadline = time.monotonic() + 60
        while True:
            result = subprocess.run(['ip', '-j', '-4', 'address', 'show', 'dev', 'nico-vm-oob'],
                                    check=True, capture_output=True, text=True, timeout=5)
            if any(address.get('local') == '192.168.50.250'
                   for interface in json.loads(result.stdout)
                   for address in interface.get('addr_info', [])):
                break
            if time.monotonic() >= deadline:
                raise RuntimeError('OOB address 192.168.50.250 did not become available within 60s')
            time.sleep(1)
        configure_identity()
    elif phase == 'prepare':
        # Parent first boot has refreshed certificates and unsealed Vault.
        # DNS mutations finish BEFORE attach-nico prepares/starts applications.
        controller = load('configure-controller')
        controller.execution_deadline = time.monotonic() + 1200
        controller.guest()
    else:
        raise ValueError('expected runtime or prepare startup phase')


if __name__ == '__main__':
    try:
        if len(sys.argv) != 2:
            raise ValueError('expected one startup phase')
        configure(sys.argv[1])
    except (KeyError, OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print('NICo/Netris image startup failed: ' + str(error), file=sys.stderr)
        sys.exit(1)
