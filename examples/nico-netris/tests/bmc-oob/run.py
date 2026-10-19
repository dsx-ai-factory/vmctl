#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Test BMC DHCP/Redfish on the running demo OOB bridge, using disposable targets."""
import fcntl
import importlib.util
import ipaddress
import json
from pathlib import Path
import signal
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('demo', HERE.parents[1] / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)
NICO = 'nico-netris-demo-nico'


class LeaseConflict(Exception):
    pass


def shell(machine, script, timeout=60):
    return demo.command(['vm', 'shell', machine, '--', 'sudo', 'python3', '-'],
                        input=script, text=True, capture_output=True, timeout=timeout).stdout


def retry(label, action, seconds=1200):
    deadline = time.monotonic() + seconds
    while True:
        try:
            return action()
        except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as error:
            if time.monotonic() >= deadline:
                raise RuntimeError(label + ' did not pass within its deadline') from error
            print('[bmc] waiting for ' + label, flush=True)
            time.sleep(20)


def services_ready():
    shell(NICO, '''import subprocess
subprocess.run(['ping', '-c', '1', '-W', '5', '192.168.50.2'],
 check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
''')


def address(machine, mac):
    raw = shell(machine, '''import json, subprocess
links = json.loads(subprocess.run(['ip', '-j', 'address'],
 check=True, capture_output=True, text=True).stdout)
print(json.dumps([a['local'] for link in links if link.get('address') == ''' + repr(mac) + '''
 for a in link.get('addr_info', []) if a.get('scope') == 'global']))
''')
    addresses = json.loads(raw)
    matches = [a for a in addresses if ipaddress.ip_address(a) in ipaddress.ip_network('192.168.50.0/24')]
    if len(matches) != 1:
        raise RuntimeError('BMC has not acquired exactly one NICo BMC-subnet address')
    if matches[0] in ('192.168.50.2', '192.168.50.250'):
        raise LeaseConflict('BMC lease conflicts with a controller address')
    return matches[0]


def redfish(address, action=None, role="host"):
    # Known disposable bmc-mock test credentials; no hardware-backed secret access.
    if role not in ('host', 'dpu'):
        raise ValueError('Unknown BMC role')
    script = 'role = ' + repr(role) + '\naddress = ' + repr(address) + '\naction = ' + repr(action) + '\n' + """import base64, json, ssl, urllib.request
url = 'https://' + address + '/redfish/v1/Systems/' + ('Bluefield' if role == 'dpu' else '1')
credentials = b'root:0penBmc' if role == 'dpu' else b'root:factory_password'
headers = {'Authorization': 'Basic ' + base64.b64encode(credentials).decode()}
data = None
if action:
    url += '/Actions/ComputerSystem.Reset'
    data = json.dumps({'ResetType': action}).encode()
    headers['Content-Type'] = 'application/json'
request = urllib.request.Request(url, data=data, headers=headers)
with urllib.request.urlopen(request, context=ssl._create_unverified_context(), timeout=30) as response:
    if action:
        if response.status not in (200, 202, 204):
            raise RuntimeError('Redfish power request was not accepted')
        result = {}
    else:
        data = json.load(response)
        result = {key: data.get(key) for key in ('Id', 'SerialNumber', 'PowerState')}
print(json.dumps(result))
"""
    return json.loads(shell(NICO, script))


def verify_targets(expected):
    raw = demo.command(['vm', 'ps', '--format', 'json'], capture_output=True, text=True).stdout
    states = {m['name']: m['state'] for m in json.loads(raw)['machines']}
    if any(states.get(name) != state for name, state in expected.items()):
        raise RuntimeError('Physical target states do not match the requested isolated transition')


def test_power(instances):
    expected = {target: 'running' for _, _, target, _ in instances}
    retry('all test targets running', lambda: verify_targets(expected), seconds=180)
    for machine, ip, target, role in instances:
        redfish(ip, 'ForceOff', role)
        expected[target] = 'stopped'
        retry(machine + ' isolated ForceOff', lambda: verify_targets(expected), seconds=180)
        if redfish(ip, role=role).get('PowerState') != 'Off':
            raise RuntimeError('BMC did not report the stopped physical target')
        redfish(ip, 'On', role)
        expected[target] = 'running'
        retry(machine + ' isolated On', lambda: verify_targets(expected), seconds=180)
        print('[bmc] PASS ' + machine + ': ForceOff/On changed only its declared target', flush=True)



def main():
    demo.verify_client()
    stack = ['vm', 'stack', '-f', str(HERE / 'vm.yaml')]
    demo.command(stack + ['validate'])
    if len(demo.command(stack + ['ps'], text=True, capture_output=True).stdout.strip().splitlines()) > 1:
        raise RuntimeError('Refusing to adopt existing BMC test VMs')
    retry('NICo OOB bridge connectivity', services_ready, seconds=3600)
    try:
        demo.command(stack + ['up'], timeout=900)
        seen = set()
        instances = []
        for i in (1, 2):
            for role in ('host', 'dpu'):
                machine = f'nico-netris-test-{role}-bmc{i}'
                mac = f'52:54:00:6b:{i:02x}:{1 if role == "host" else 2:02x}'
                ip = retry(machine + ' DHCP lease', lambda: address(machine, mac))
                if ip in seen:
                    raise RuntimeError('Duplicate BMC DHCP address')
                seen.add(ip)
                identity = retry(machine + ' Redfish from NICo', lambda: redfish(ip, role=role), seconds=300)
                if not identity.get('SerialNumber') or identity.get('PowerState') not in ('On', 'Off'):
                    raise RuntimeError('Redfish identity or power state is incomplete')
                instances.append((machine, ip, f'nico-netris-test-{role}-target{i}', role))
                print(f'[bmc] PASS {machine}: DHCP {ip}, Redfish reachable through OOB, power {identity["PowerState"]}', flush=True)
        test_power(instances)
        print('[bmc] all four BMC ports passed DHCP and Redfish reachability; provisioning is not qualified', flush=True)
    finally:
        demo.command(stack + ['down', '--force'], timeout=600)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    directory = HERE.parents[1] / 'output'
    directory.mkdir(exist_ok=True)
    with (directory / 'qualification.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        main()
