#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Enroll two disposable ARM software switches, retaining credentials in the controller."""
import argparse
import fcntl
import importlib.util
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import subprocess
import tempfile
import time

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('demo', HERE / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)
NETRIS = demo.NETRIS
STATE = '/var/lib/netris-enrollment'
SWITCHES = ((1, 'tor1'), (2, 'tor2'))
PREPARED = ','.join(name for _, name in SWITCHES)


def guest(script, timeout=300):
    wrapped = ('import os, traceback\nos.umask(0o077)\ntry:\n    exec(compile(' + repr(script) +
               ', "enrollment-helper", "exec"))\nexcept BaseException:\n'
               '    with open("/var/lib/netris-enrollment/last-helper-error.log", "w") as log:\n'
               '        traceback.print_exc(file=log)\n    raise SystemExit(1)\n')
    result = subprocess.run(['vm', 'shell', NETRIS, '--', 'sudo', 'python3', '-'],
                            input=wrapped, text=True, capture_output=True, timeout=timeout)
    if result.returncode:
        raise RuntimeError('Controller enrollment helper failed; inspect private guest diagnostics')
    return result.stdout


def request(method, path, payload=None):
    return demo.netris_request(NETRIS, method, path, payload)


def management_profile():
    # EOS agent configuration replaces bootstrap ip-host entries. Keep DNS in
    # the controller-owned profile so updates cannot cut their own connection.
    name = 'nico-netris-management'
    description = 'Managed by the NICo/Netris example'
    profiles = request('GET', '/api/inventoryProfiles')
    matches = [profile for profile in profiles if profile.get('name') == name]
    if not matches:
        defaults = [profile for profile in profiles if profile.get('name') == 'default-inventory-profile']
        if len(defaults) != 1:
            raise RuntimeError('Expected one default Netris inventory profile for management DNS')
        base = defaults[0]
        timezone = base.get('timezone')
        if isinstance(timezone, str):
            try:
                timezone = json.loads(timezone)
            except ValueError as error:
                raise RuntimeError('Default Netris inventory profile has invalid timezone JSON') from error
        if not isinstance(timezone, dict) or not timezone.get('tzCode'):
            raise RuntimeError('Default Netris inventory profile has no valid timezone')
        payload = {key: base[key] for key in
                   ('customRules', 'fabricProps', 'gpuClusterProps', 'ntp_servers') if key in base}
        payload.update(name=name, description=description, dns_servers='192.168.50.2',
                       ipv4_list=base.get('ipv4_ssh', ''), ipv6_list=base.get('ipv6_ssh', ''),
                       timezone=timezone)
        request('POST', '/api/inventoryProfiles', payload)
        profiles = request('GET', '/api/inventoryProfiles')
        matches = [profile for profile in profiles if profile.get('name') == name]
    if len(matches) != 1:
        raise RuntimeError('Expected one owned Netris management DNS profile')
    profile = matches[0]
    if (profile.get('description') != description or profile.get('dns_servers') != '192.168.50.2'
            or type(profile.get('id')) is not int or profile['id'] <= 0):
        raise RuntimeError('Existing Netris management DNS profile conflicts with the example')
    return profile['id']


def prepare_switches():
    public_key = guest('''from pathlib import Path
import subprocess
state = Path('/var/lib/netris-enrollment')
key = state / 'switch-key'
if not key.exists():
    subprocess.run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(key)], check=True)
print(key.with_suffix('.pub').read_text().strip())
''').strip()
    with tempfile.TemporaryDirectory(prefix='netris-public-') as directory:
        key = Path(directory) / 'switch.pub'
        key.write_text(public_key)
        def bootstrap(number, short):
            name = 'nico-netris-' + short
            print(f'[switch] configuring {name} management', flush=True)
            demo.command(['python3', str(HERE / 'bootstrap-arm-switch.py'),
                          '--machine', 'nico-netris-demo-' + short, '--hostname', name,
                          '--address', f'192.168.50.{2 + number}/24', '--public-key', str(key),
                          '--known-host', str(Path(directory) / f'{short}.known')] + (['--oob'] if short == 'oob' else []), timeout=2100)
        with ThreadPoolExecutor(max_workers=3) as pool:
            futures = [pool.submit(bootstrap, number, short) for number, short in SWITCHES]
            # Observe all tasks before leaving the context and cleaning up.
            errors = []
            for future in futures:
                try:
                    future.result()
                except (OSError, RuntimeError, subprocess.TimeoutExpired) as error:
                    errors.append(str(error))
            if errors:
                raise RuntimeError('Switch bootstrap failed: ' + '; '.join(errors))
        known_hosts = ''.join((Path(directory) / f'{short}.known').read_text() for _, short in SWITCHES)
        guest('from pathlib import Path\n'
              'Path(' + repr(STATE + '/known_hosts') + ').write_text(' + repr(known_hosts) + ')\n'
              'Path(' + repr(STATE + '/switches-prepared') + ').write_text("tor1,tor2\\n")\n')
    print('[switch] both management interfaces and host keys are prepared', flush=True)


def enroll_switches():
    prepared = guest('from pathlib import Path\nprint(Path(' + repr(STATE + '/switches-prepared') + ').read_text().strip())\n').strip()
    if prepared != PREPARED:
        raise RuntimeError('Both switches must finish management preparation before enrollment')
    sites = request('GET', '/api/v2/sites')
    matches = [site for site in sites if site.get('name') == 'nico-netris-lab']
    if len(matches) != 1:
        raise RuntimeError('Expected exactly one demo Netris site')
    site = matches[0]['id']
    profile = management_profile()
    for name, prefix in [('fabric', '10.78.0.0/16'), ('management', '192.168.50.0/24')]:
        request('POST', '/api/v2/ipam/allocation', {
            'name': 'nico-netris-lab-' + name, 'prefix': prefix,
            'description': 'Disposable demo', 'tenant': {'id': 1}})
    for purpose, prefix in [('loopback', '10.78.255.0/24'), ('management', '192.168.50.0/24')]:
        request('POST', '/api/v2/ipam/subnet', {
            'name': 'demo-' + purpose, 'prefix': prefix, 'purpose': purpose,
            'sites': [{'id': site}], 'tenant': {'id': 1}})
    identities = []
    payloads = {}
    for number, short in SWITCHES:
        name = 'nico-netris-' + short
        address = f'192.168.50.{2 + number}'
        loopback = f'10.78.255.{10 + number}'
        payload = {'name': name, 'description': 'Disposable demo switch', 'type': 'switch',
                   'nos': {'id': 2, 'tag': 'cumulus_nvue'}, 'site': {'id': site},
                   'tenant': {'id': 1}, 'profile': {'id': profile}, 'asn': 4200000010 + number,
                   'mainAddress': loopback, 'mgmtAddress': address,
                   'portCount': 16, 'links': [], 'tags': []}
        request('POST', '/api/v2/hw/switch', payload)
        switches = request('GET', '/api/v2/hw')
        matches = [switch for switch in switches if switch.get('name') == name]
        if len(matches) != 1:
            raise RuntimeError('Could not resolve registered switch ' + name)
        identity = matches[0]['id']
        identities.append((name, identity))
        payloads[identity] = payload
        helper = (HERE / 'tests/arista-enrollment/controller-api.py').read_text()
        save = STATE + f'/{short}-install.json'
        guest('import sys\nsys.argv = ' + repr(['controller-api.py', 'GET',
              f'/api/v2/hw/{identity}/curl', '--save', save]) + '\n' + helper)
        installer = (HERE / 'install-arm-agent.py').read_text()
        print(f'[switch] installing cached agent on {name}', flush=True)
        guest('import sys\nsys.argv = ' + repr(['install-agent.py', '--switch', short,
              '--management', address, '--loopback', loopback]) + '\n' + installer, timeout=4200)
    verify_switches(identities, payloads)


def verify_switches(identities, payloads):
    deadline = time.monotonic() + 300
    while True:
        pending = []
        for name, identity in identities:
            switch = request('GET', f'/api/v2/hw/{identity}')
            if not switch.get('platform') or not switch.get('conductorVersion'):
                pending.append(name)
        if not pending:
            break
        if time.monotonic() >= deadline:
            evidence = guest('''import json, subprocess
pods = subprocess.run(['kubectl', 'get', 'pods', '-A', '-o', 'json'], check=True, capture_output=True, text=True, timeout=60)
found = False
for pod in json.loads(pods.stdout)['items']:
    if 'grpc' not in pod['metadata']['name']:
        continue
    result = subprocess.run(['kubectl', '-n', pod['metadata']['namespace'], 'logs',
        pod['metadata']['name'], '--all-containers', '--tail=500'], capture_output=True, text=True, timeout=60)
    if result.returncode:
        raise RuntimeError('Cannot inspect controller agent-service logs')
    found = found or 'license key not found' in result.stdout.lower()
print('license key not found' if found else 'no license diagnostic observed')
''').strip()
            raise RuntimeError('Switch agents did not report live platform/version: ' + ', '.join(pending) +
                               '; controller diagnostic: ' + evidence)
        print('[switch] waiting for live agent metadata: ' + ', '.join(pending), flush=True)
        time.sleep(20)
    for name, identity in identities:
        payload = dict(payloads[identity])
        payload['asn'] += 100
        request('PUT', f'/api/v2/hw/switch/{identity}', payload)
        deadline = time.monotonic() + 300
        while True:
            # Verify the applied FRR configuration rather than API desired state.
            arm = payload.get('nos', {}).get('tag') == 'cumulus_nvue'
            user = 'vm' if arm else 'admin'
            show = "sudo vtysh -c 'show running-config'" if arm else 'show running-config section router bgp'
            result = guest('''import subprocess
ssh = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes',
       '-o', 'UserKnownHostsFile=/var/lib/netris-enrollment/known_hosts',
       '-o', 'ConnectTimeout=30', '-i', '/var/lib/netris-enrollment/switch-key',
       ''' + repr(user + '@' + payload['mgmtAddress']) + ', ' + repr(show) + ''']
result = subprocess.run(ssh, capture_output=True, text=True, timeout=60, check=True)
print('applied' if ''' + repr('router bgp ' + str(payload['asn'])) + ''' in result.stdout else 'pending')
''').strip()
            if result == 'applied':
                print(f'[switch] verified controller-driven BGP ASN change on {name}', flush=True)
                break
            if time.monotonic() >= deadline:
                raise RuntimeError('Controller-driven ASN change was not observed on ' + name)
            time.sleep(20)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--phase', choices=('all', 'prepare', 'enroll'), default='all')
    args = parser.parse_args()
    if args.phase in ('all', 'prepare'):
        prepare_switches()
    if args.phase in ('all', 'enroll'):
        directory = HERE / 'output'
        directory.mkdir(exist_ok=True)
        with (directory / 'qualification.lock').open('a') as lock:
            print('[switch] waiting for exclusive qualification access', flush=True)
            fcntl.flock(lock, fcntl.LOCK_EX)
            enroll_switches()


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as error:
        import sys
        print(f'Switch qualification failed: {error}', file=sys.stderr)
        sys.exit(1)
