#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Configure the filtered service BGP peer and NICo fabric address."""
import argparse
import json
from common import HERE, check_client, entry, guest, module, one, request_for


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--netris-vm', default='nico-netris-demo-netris')
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    args = parser.parse_args()
    check_client()
    request = request_for(args.netris_vm)
    uplink = module('uplink', HERE / 'service-uplink.py')
    def kubectl(*command, input=None):
        return guest(args.nico_vm, ['microk8s', 'kubectl', *command], input=input)
    pools = json.loads(kubectl('get', 'ipaddresspools', '-n', 'metallb-system', '-o', 'json'))['items']
    switch = one([s for s in request('GET', '/api/v2/hw')
                  if s['name'] == 'nico-netris-tor1'], 'ToR1')
    node = one(json.loads(kubectl('get', 'nodes', '-o', 'json'))['items'], 'NICo controller node')
    hostname = node['metadata']['labels']['kubernetes.io/hostname']
    peer = uplink.reconcile(request, pools)
    kubectl('apply', '-f', '-', input=json.dumps(uplink.controller_resources(hostname, switch['asn'])))
    print(guest(args.nico_vm, ['python3', '-'], input='''from pathlib import Path
import subprocess
p = Path('/etc/systemd/network/05-vm-nico-fabric.network.d/60-netris.conf')
content = '[Network]\\nAddress=10.125.0.2/30\\nIPv4Forwarding=yes\\n'
if p.exists() and p.read_text() != content:
    raise RuntimeError('Conflicting NICo fabric configuration: ' + str(p))
p.parent.mkdir(exist_ok=True)
p.write_text(content)
subprocess.run(['networkctl', 'reload'], check=True)
subprocess.run(['networkctl', 'reconfigure', 'nico-vm-fabric'], check=True)
subprocess.run(['ip', '-brief', 'address', 'show', 'nico-vm-fabric'], check=True)
'''), end='')
    print(f"Configured service peer {peer['id']} with ToR ASN {switch['asn']}; forwarding needs qualification.")


if __name__ == '__main__':
    entry(main)
