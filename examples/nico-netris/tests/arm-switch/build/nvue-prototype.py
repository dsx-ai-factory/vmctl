#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Lab-only NVUE CLI subset for the two-port ARM probe.

Use nv-launcher.c for native handoff from FEX. Identity is synthetic; port
state comes from Linux. This is not a complete Cumulus implementation.
Unknown operations fail; only the observed test configuration is qualified.
"""
import json, os, sys, subprocess, yaml
from pathlib import Path
args = sys.argv[1:]
identity_path = Path('/etc/vm-netris-switch.json')
identity = json.loads(identity_path.read_text()) if identity_path.exists() else {}
serial_path = Path('/etc/machine-id')
serial = 'VMARM-' + (serial_path.read_text().strip()[:16] if serial_path.exists() else os.uname().nodename)
with Path('/var/log/netris-nv-probe.jsonl').open('a') as log:
    log.write(json.dumps({'argv': args, 'arch': os.uname().machine}) + '\n')
if args == ['show', 'system', '-o', 'json']:
    print(json.dumps({'build': 'Cumulus Linux 5.12.0 (Ubuntu ARM64 compatibility)', 'product-name': 'Ubuntu ARM64 software switch', 'product-release': '5.12.0', 'model': 'VM-ARM-SWITCH'}))
elif args == ['show', 'platform', '-o', 'json']:
    print(json.dumps({'hardware': {'model': 'VM-ARM-SWITCH', 'manufacturer': 'NVIDIA', 'serial-number': serial}}))
elif args == ['show', 'platform', 'hardware', '-o', 'json']:
    print(json.dumps({'model': 'VM-ARM-SWITCH', 'manufacturer': 'NVIDIA', 'serial-number': serial, 'cpu': 'aarch64'}))
elif args == ['config', 'show', '-o', 'json']:
    applied = Path('/var/lib/vm-netris-switch/applied.json')
    print(applied.read_text() if applied.exists() else json.dumps([{'set': {'interface': {'lo': {'type': 'loopback', 'ip': {'address': {identity['loopback']: {}}}}}}}]))
elif args == ['show', 'service', 'ntp', '-o', 'json']:
    print(json.dumps({}))
elif args == ['show', 'interface', '-o', 'json']:
    links = json.loads(subprocess.check_output(['ip', '-j', 'link']))
    print(json.dumps({x['ifname']: {'type': 'swp' if x['ifname'].startswith('swp') else 'loopback' if x['ifname'] == 'lo' else 'eth', 'link': {'state': {'admin': 'up' if 'UP' in x['flags'] else 'down', 'oper': 'up' if 'LOWER_UP' in x['flags'] else 'down'}, 'mtu': x['mtu'], 'mac-address': x.get('address', '')}} for x in links if x['ifname'].startswith('swp') or x['ifname'] in ('lo', 'enp0s3')}))
elif args == ['config', 'diff', '-o', 'json']:
    directory = Path('/var/lib/vm-netris-switch')
    candidate = json.loads((directory / 'candidate.json').read_text())
    applied = json.loads((directory / 'applied.json').read_text()) if (directory / 'applied.json').exists() else None
    if candidate != applied:
        print(json.dumps(candidate))
elif len(args) == 3 and args[:2] == ['config', 'replace']:
    data = yaml.safe_load(Path(args[2]).read_text())
    directory = Path('/var/lib/vm-netris-switch')
    directory.mkdir(mode=448, exist_ok=True)
    (directory / 'candidate.json').write_text(json.dumps(data, indent=2))
    (directory / 'generated.json').write_text(json.dumps(data, indent=2))
    print('Configuration staged; not applied')
elif len(args) == 3 and args[:2] == ['config', 'patch']:
    directory = Path('/var/lib/vm-netris-switch')
    candidate = json.loads((directory / 'candidate.json').read_text())
    patch = yaml.safe_load(Path(args[2]).read_text())
    if len(candidate) != 1 or set(candidate[0]) != {'set'} or not isinstance(patch, list):
        raise ValueError('Unsupported NVUE patch document')
    def merge(target, changes):
        for key, value in changes.items():
            if isinstance(value, dict) and isinstance(target.get(key), dict):
                merge(target[key], value)
            else:
                target[key] = value
    for operation in patch:
        if set(operation) != {'set'}:
            raise ValueError('Only set snippets are currently supported')
        merge(candidate[0]['set'], operation['set'])
    for filename in ('candidate.json', 'generated.json'):
        (directory / filename).write_text(json.dumps(candidate, indent=2))
    print('Snippet merged; not applied')
elif args == ['config', 'detach']:
    Path('/var/lib/vm-netris-switch/candidate.json').unlink(missing_ok=True)
elif args in (['config', 'apply'], ['config', 'apply', '-y'], ['config', 'apply', '--assume-yes']):
    subprocess.run(['/usr/bin/python3', '/usr/local/libexec/netris-apply-native.py'], check=True)
else:
    print('Unimplemented NVUE operation: ' + repr(args), file=sys.stderr)
    sys.exit(1)
