#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import sys
import time

root = Path(os.environ['FIXTURE'])
args = sys.argv[1:]
command = ' '.join(args)
number = 1 if any(value.endswith(('-1', 'hbn1')) for value in args) else 2
scenario = os.environ['SCENARIO']
with (root / 'calls').open('a') as log:
    log.write(json.dumps(args) + '\n')
result = None
if 'stop' in args:
    sys.exit(0)
if 'pods' in args:
    result = {'items': [{'metadata': {'name': f'hbn{n}'}, 'status': {
        'hostIP': f'192.0.2.{n}', 'phase': 'Running',
        'containerStatuses': [{'name': 'doca-hbn', 'ready': True}]}}
        for n in (1, 2)]}
elif 'oob_net0' in args:
    result = [{'addr_info': [{'scope': 'global', 'local': f'192.0.2.{number}'}]}]
elif 'sh' in args and 'systemd-run' not in args:
    if scenario == 'hung-address':
        time.sleep(30)
    count_file = root / 'address-reads'
    reads = int(count_file.read_text()) if count_file.exists() else 0
    count_file.write_text(str(reads + 1))
    if scenario == 'transient-address' and reads == 0:
        print('temporary host transport failure', file=sys.stderr)
        sys.exit(1)
    print(f'10.123.0.{number * 2 + 1}')
    sys.exit(0)
elif 'link show dev pf0hpf_if' in command:
    result = [{'master': 'vpc61325'}]
elif 'http://localhost/nvue_v1/vrf/vpc61325' in args:
    count_file = root / 'vni-reads'
    reads = int(count_file.read_text()) if count_file.exists() else 0
    count_file.write_text(str(reads + 1))
    if scenario == 'hung-vni':
        time.sleep(30)
    if scenario == 'transient-vni' and reads == 0:
        print('temporary NVUE transport failure', file=sys.stderr)
        sys.exit(1)
    result = {'evpn': {'vni': {'61325': {}}}}
elif 'vrf/default/router/bgp/neighbor' in command:
    result = {name: {'state': 'established'} for name in ('p0_if', 'p1_if')}
elif 'type vxlan' in command:
    result = [{}]
elif 'supervisorctl' in args:
    print('nl2doca RUNNING pid 123, uptime 1:00')
    sys.exit(0)
elif 'address show dev pf0hpf_if' in command:
    result = [{'addr_info': [{'scope': 'global', 'local': f'10.123.0.{number * 2}', 'prefixlen': 31}]}]
elif 'route show vrf' in command:
    result = [{'dst': f'10.123.0.{n * 2}/31', 'protocol': 'bgp'} for n in (1, 2)]
elif 'show bgp summary json' in args:
    peers = {f'dpu{n}{suffix}': {'state': 'Established'} for n in (1, 2) for suffix in ('', 'b')}
    result = {'ipv4Unicast': {'peers': peers}, 'l2VpnEvpn': {'peers': peers}}
elif 'show bgp neighbor' in command:
    peer = args[-1].split()[3]
    result = {peer: {'addressFamilyInfo': {'l2VpnEvpn': {'unchangedNextHopPropogatedToNbr': True}}}}
elif 'vpc61325/router/bgp/neighbor' in command:
    result = {f'10.123.0.{n * 2 + 1}': {'state': 'idle' if scenario == 'idle-bgp' else 'established'} for n in (1, 2)}
elif 'ss' in args:
    print('LISTEN')
    sys.exit(0)
elif 'curl' in args:
    if scenario == 'http-failure':
        print('connection timed out', file=sys.stderr)
        sys.exit(28)
    print(f'nico-local-dpf-host-{3 - number}')
    sys.exit(0)
elif 'ping' in args and scenario == 'mtu-failure':
    print('packet too large', file=sys.stderr)
    sys.exit(1)
elif any(value in args for value in ('systemctl', 'systemd-run', 'ping')):
    sys.exit(0)
else:
    raise SystemExit(f'unexpected fixture command: {args}')
print(json.dumps(result))
