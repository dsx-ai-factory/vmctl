#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 2 ]] || { echo 'Usage: configure-admin.sh ADDRESS/PREFIX MAC' >&2; exit 2; }
umask 077
python3 - "$1" "$2" <<'PY'
import ipaddress, json, re, subprocess, sys
import yaml
address = str(ipaddress.IPv4Interface(sys.argv[1]))
mac = sys.argv[2].lower()
if not re.fullmatch(r'(?:[0-9a-f]{2}:){5}[0-9a-f]{2}', mac):
    raise SystemExit('Invalid admin-interface MAC address')
links = json.loads(subprocess.check_output(['ip', '-j', 'link']))
if sum(link.get('address', '').lower() == mac for link in links) != 1:
    raise SystemExit(f'Expected one admin interface with MAC {mac}')
config = {'network': {'version': 2, 'ethernets': {'dpf-admin': {
    'match': {'macaddress': mac}, 'dhcp4': False, 'addresses': [address]}}}}
with open('/etc/netplan/60-dpf-admin.yaml', 'w') as stream:
    yaml.safe_dump(config, stream)
PY
# Netplan's generated networkd files must remain readable by systemd-networkd.
umask 022
netplan apply
python3 - "$1" "$2" <<'PYTHON'
import json, subprocess, sys, time
address = sys.argv[1].split('/')[0]
for attempt in range(30):
    interfaces = json.loads(subprocess.check_output(['ip', '-j', 'address']))
    if any(a.get('local') == address for i in interfaces for a in i['addr_info']):
        break
    time.sleep(1)
else:
    raise SystemExit(f'Admin address did not become ready\n  expected address: {address}\n  interface MAC: {sys.argv[2]}')
PYTHON
