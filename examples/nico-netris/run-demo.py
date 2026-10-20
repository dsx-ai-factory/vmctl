#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run NICo/Netris controller and switch qualification through one entrypoint.

Run on the VM host. Credentials stay in memory or in the controller guest.
Start the complete vm.yaml deployment and qualify its controllers and switches.
The deployment remains running unless --cleanup is explicitly requested.
Successful API probes do not prove fabric control.
"""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import time
from types import SimpleNamespace
import shutil
import signal
import re
import urllib.error
import urllib.request

HERE = Path(__file__).resolve().parent


def nico_request(api, keycloak, method, path, payload=None):
    # The existing example owns acquisition of its lab service-account token.
    env = dict(os.environ, NICO_LOCAL_KEYCLOAK_ORIGIN=keycloak)
    result = subprocess.run(
        ['bash', str(HERE.parent / 'nico-local/get-token.sh')],
        env=env, capture_output=True, timeout=100)
    if result.returncode:
        raise RuntimeError('NICo token acquisition failed; check the Keycloak endpoint')
    token = result.stdout.decode().strip()
    if not token or any(c in token for c in '\r\n'):
        raise RuntimeError('NICo token acquisition returned an invalid token')
    request = urllib.request.Request(api.rstrip('/') + path, method=method,
        data=None if payload is None else json.dumps(payload).encode(),
        headers={'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
    try:
        with urllib.request.urlopen(request, timeout=90) as response:
            return json.load(response)
    except urllib.error.HTTPError as error:
        raise RuntimeError(f'NICo {method} {path}: HTTP {error.code}') from None
    except urllib.error.URLError:
        raise RuntimeError('NICo API endpoint is unreachable') from None


def nico_probe(api, keycloak):
    account = nico_request(api, keycloak, 'GET', '/service-account/current')
    if account.get('enabled') is not True:
        raise RuntimeError('NICo service account is not enabled')
    return 'authenticated service account is enabled'


def netris_request(machine, method, path, payload=None):
    # Send the maintained helper through stdin; no manual staging or token output.
    helper = (HERE / 'tests/arista-enrollment/controller-api.py').read_text()
    if payload is not None:
        helper = 'import io, sys\nsys.stdin = io.StringIO(' + repr(json.dumps(payload)) + ')\n' + helper
    result = subprocess.run(
        ['vm', 'shell', machine, '--', 'sudo', 'python3', '-',
         method, path, *(['--body'] if payload is not None else [])], input=helper, text=True,
        capture_output=True, timeout=400)
    # Forward only our fixed retry diagnostics, never arbitrary guest stderr.
    for warning in re.findall(
            r'^Authentication temporarily unavailable: HTTP (?:502|503|504); retrying \([12]/2\)$',
            result.stderr or '', re.MULTILINE):
        print(warning, file=sys.stderr)
    if result.returncode:
        # Only propagate known diagnostic fields; stderr can contain credentials.
        auth = re.search(r'Controller API operation failed: POST /api/auth: '
                         r'(HTTP [0-9]{3}|authentication rejected or invalid response)',
                         result.stderr or '')
        if auth:
            raise RuntimeError(f'Netris POST /api/auth: {auth.group(1)}')
        terminal = re.search(r'Controller API operation failed: [A-Z]+ /api/[^\s:]+: '
                             r'(HTTP [0-9]{3})', result.stderr or '')
        status = re.search(r'HTTP [0-9]{3}', terminal.group(1) if terminal else result.stderr or '')
        detail = status.group(0) if status else 'guest API request failed'
        raise RuntimeError(f'Netris {method} {path}: {detail}')
    try:
        response = json.loads(result.stdout)
    except ValueError:
        raise RuntimeError('Netris API probe returned a non-JSON response') from None
    if response.get('isSuccess') is not True:
        raise RuntimeError('Netris rejected the request or returned an invalid response')
    return response.get('data')


def netris_probe(machine):
    sites = netris_request(machine, 'GET', '/api/v2/sites')
    if not isinstance(sites, list):
        raise RuntimeError('Netris sites response is not a list')
    return f'authenticated sites API; {len(sites)} site(s)'



def register_nico_machines(args):
    def request(method, path, payload=None):
        return nico_request(args.nico_api, args.nico_keycloak, method, path, payload)
    sites = request('GET', '/site?pageSize=100')
    if not isinstance(sites, list) or len(sites) != 1:
        raise RuntimeError('NICo machine registration requires exactly one demo site')
    site = sites[0]['id']
    expected = request('GET', '/expected-machine?pageSize=100')
    # Same two-system identity mapping as library/nico/lab-arm64/build/configure-example.sh.
    for number in (1, 2):
        mac = f'02:00:00:{number:02d}:00:04'
        serial = f'020000{number:02d}0004'
        matches = [x for x in expected if x.get('bmcMacAddress', '').lower() == mac]
        if matches:
            if len(matches) != 1 or any(matches[0].get(k) != v for k, v in
                    {'siteId': site, 'chassisSerialNumber': serial, 'isDpfEnabled': True}.items()):
                raise RuntimeError(f'NICo Expected Machine {mac} conflicts with the demo topology')
            continue
        request('POST', '/expected-machine', {
            'siteId': site, 'bmcMacAddress': mac, 'chassisSerialNumber': serial,
            'defaultBmcUsername': 'root', 'defaultBmcPassword': 'factory_password',
            'fallbackDPUSerialNumbers': [f'MT020000{number:02d}0003'],
            'name': f'nico-netris-demo-host-{number}', 'description': 'vm NICo Netris DPF lab',
            'isDpfEnabled': True, 'hostLifecycleProfile': {'disableLockdown': True}})
    return 'registered both expected hosts for NICo-managed DPF provisioning'


def create_netris_site(machine):
    site = json.loads((HERE / 'tests/arista-enrollment/site.json').read_text())
    sites = netris_request(machine, 'GET', '/api/v2/sites')
    matches = [item for item in sites if item.get('name') == site['name']]
    if not matches:
        netris_request(machine, 'POST', '/api/v2/sites', site)
        sites = netris_request(machine, 'GET', '/api/v2/sites')
        matches = [item for item in sites if item.get('name') == site['name']]
    if len(matches) != 1:
        raise RuntimeError('Netris site creation could not be verified')
    return 'demo Netris site is registered'


def create_netris_fabric_link():
    spec = importlib.util.spec_from_file_location('netris_fabric', HERE / 'fabric-topology.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    result = module.reconcile(
        lambda method, path, payload=None: netris_request(NETRIS, method, path, payload))
    return f"Inter-switch underlay link {result['id']} registered; BGP still requires verification"


def tenant_flow(args):
    spec = importlib.util.spec_from_file_location('tenant_flow', HERE / 'tenant-flow.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.run(SimpleNamespace(verify_client=verify_client, nico_request=nico_request,
        netris_request=netris_request, wait_shell=wait_shell, command=command), args)


def run(probes, continue_after=False):
    failures = []
    for name, probe in probes:
        print(f'[{name}] starting', flush=True)
        try:
            detail = probe()
        except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as error:
            # Never print subprocess output: it can contain authentication data.
            detail = 'command timed out' if isinstance(error, subprocess.TimeoutExpired) else str(error)
            print(f'[{name}] FAILED: {detail}', file=sys.stderr, flush=True)
            failures.append(name)
        else:
            print(f'[{name}] passed: {detail}', flush=True)
    if failures:
        print('Demo stopped at qualification: ' + ', '.join(failures), file=sys.stderr)
        return 1
    if continue_after:
        return 0
    print('Implemented checks passed. The end-to-end demo remains unqualified; '
          'see stage results and README for remaining fabric and NFS work.', file=sys.stderr)
    return 2


STACK = HERE / 'vm.yaml'
NETRIS = 'nico-netris-demo-netris'


def command(argv, timeout=300, **kwargs):
    result = subprocess.run(argv, timeout=timeout, check=False, **kwargs)
    if result.returncode:
        raise RuntimeError(f'{argv[0]} {argv[1]} failed (exit {result.returncode})')
    return result


def wait_shell(machine, seconds=600):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            result = subprocess.run(['vm', 'shell', machine, '--', 'true'],
                                    capture_output=True, timeout=45)
            if result.returncode == 0:
                return
        except subprocess.TimeoutExpired:
            pass
        print(f'[startup] waiting for {machine} guest shell', flush=True)
        time.sleep(15)
    raise RuntimeError(f'{machine} guest shell did not start within {seconds} seconds')


def verify_client():
    client = shutil.which('vm')
    if not client:
        raise RuntimeError('installed vm client is missing from PATH')
    pid = command(['systemctl', '--user', 'show', 'vm-daemon.service',
                   '-p', 'MainPID', '--value'], capture_output=True, text=True).stdout.strip()
    if not pid.isdigit() or pid == '0':
        raise RuntimeError('vm daemon is not running')
    if Path(client).resolve() != Path(f'/proc/{pid}/exe').resolve():
        raise RuntimeError('installed vm client does not match the running daemon')
    command(['cmp', '--silent', client, f'/proc/{pid}/exe'])


def stop_preparation(process):
    if process is None or process.poll() is not None:
        return
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        try:
            os.killpg(process.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        process.wait(timeout=10)


def verify_oob():
    # These probes must pass before enrollment can modify switch configuration.
    for address in ('192.168.50.3', '192.168.50.4', '192.168.50.250'):
        command(['vm', 'shell', NETRIS, '--', 'ping', '-c', '3', '-W', '5', address], timeout=30)
    command(['vm', 'shell', 'nico-netris-demo-nico', '--', 'ping',
             '-I', 'nico-vm-oob', '-c', '3', '-W', '5', '192.168.50.2'], timeout=30)


def managed(args):
    verify_client()
    stack = ['vm', 'stack', '-f', str(STACK)]
    command(stack + ['validate'])
    existing = command(stack + ['ps'], capture_output=True, text=True)
    if len(existing.stdout.strip().splitlines()) > 1:
        raise RuntimeError('demo controller stack already has VMs; refusing to adopt or delete them')
    status = 1
    preparation = None
    try:
        print('[startup] creating the complete NICo/Netris stack from vm.yaml', flush=True)
        command(stack + ['up'], timeout=1800)
        wait_shell('nico-netris-demo-nico')
        command(['vm', 'health', 'nico-netris-demo-nico'], timeout=60)
        wait_shell(NETRIS)
        command(['python3', str(HERE / 'tests/netris-offline/prepare.py'),
                 '--machine', NETRIS, '--oob', '--license-on-boot'], timeout=360)
        print('[startup] preparing both switches while controllers initialize', flush=True)
        preparation = subprocess.Popen(
            ['python3', str(HERE / 'enroll-switches.py'), '--phase', 'prepare'],
            start_new_session=True)
        print('[startup] waiting for cached Netris initialization (up to 110 minutes)', flush=True)
        command(['vm', 'shell', NETRIS, '--', 'sudo', 'bash',
                 '/var/lib/netris-enrollment/wait-controller.sh'], timeout=6800)
        command(['vm', 'shell', NETRIS, '--', 'sudo', 'systemctl',
                 'restart', 'netris-license.service'], timeout=320)
        if preparation.wait(timeout=2400):
            raise RuntimeError('Switch management preparation failed; see switch diagnostics above')
        print('[startup] checking NICo API readiness', flush=True)
        deadline = time.monotonic() + 900
        while True:
            try:
                nico_probe(args.nico_api, args.nico_keycloak)
                break
            except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired):
                if time.monotonic() >= deadline:
                    raise RuntimeError('NICo API did not become ready within 15 minutes') from None
                print('[startup] NICo API is not ready yet', flush=True)
                time.sleep(20)
        status = run([
            ('netris-offline-cache', lambda: command(
                ['vm', 'shell', NETRIS, '--', 'sudo', 'python3',
                 '/var/lib/netris-enrollment/acceptance.py'], timeout=300)),
            ('oob-connectivity', verify_oob),
            ('nico-api', lambda: nico_probe(args.nico_api, args.nico_keycloak)),
            ('netris-api', lambda: netris_probe(NETRIS)),
        ], continue_after=True)
        if status == 0:
            status = run([
                ('nico-machines', lambda: register_nico_machines(args)),
                ('netris-site', lambda: create_netris_site(NETRIS)),
            ], continue_after=True)
        if status == 0 and getattr(args, 'extended_checks', False):
            status = run([
                ('bmc-oob', lambda: command(
                    ['python3', str(HERE / 'tests/bmc-oob/run.py')], timeout=7200)),
                ('fabric-nfs', lambda: command(
                    ['python3', str(HERE / 'tests/fabric-nfs/run.py')], timeout=5400)),
            ], continue_after=True)
        if status == 0:
            status = run([
                ('switch-enrollment', lambda: command(
                    ['python3', str(HERE / 'enroll-switches.py'), '--phase', 'enroll'], timeout=14400)),
                ('oob-after-enrollment', verify_oob),
            ], continue_after=True)
        if status == 0:
            status = run([('netris-fabric-link', create_netris_fabric_link)])
    finally:
        try:
            stop_preparation(preparation)
        finally:
            if getattr(args, 'cleanup', False):
                print('[cleanup] removing demo VMs and their networks', flush=True)
                command(stack + ['down', '--force', '--volumes'], timeout=600)
            else:
                print('[deployment] stack retained; inspect with vm stack -f '
                      + str(STACK) + ' ps', flush=True)
                print('[deployment] remove explicitly with vm stack -f '
                      + str(STACK) + ' down', flush=True)
    return status


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cleanup', action='store_true',
                        help='Remove the stack after qualification, including on failure')
    parser.add_argument('--extended-checks', action='store_true', help='Test disposable BMCs and NFS over both ToRs before enrollment')
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--probe-only', action='store_true', help='Check existing controllers without creating or deleting VMs')
    mode.add_argument('--tenant-flow', metavar='PLAN.json',
                      help='Run empty VPCs, SSH policy, compute, storage attachment and NFS isolation on an existing lab')
    parser.add_argument('--nico-api', default='http://127.0.0.1:19388/v2/org/ncx/nico')
    parser.add_argument('--nico-keycloak', default='http://127.0.0.1:19082')
    parser.add_argument('--netris-vm', default=NETRIS, help='Existing controller for --probe-only or --tenant-flow')
    args = parser.parse_args()
    if args.tenant_flow:
        return run([('tenant-flow', lambda: tenant_flow(args))], continue_after=True)
    if args.probe_only:
        return run([
            ('nico-api', lambda: nico_probe(args.nico_api, args.nico_keycloak)),
            ('netris-api', lambda: netris_probe(args.netris_vm)),
        ])
    return managed(args)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    try:
        sys.exit(main())
    except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as error:
        print(f'Demo failed: {error}', file=sys.stderr)
        sys.exit(1)
