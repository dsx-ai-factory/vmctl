#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Manage and measure isolated three- or five-node native mlx5 development stacks."""
import argparse
import concurrent.futures
import contextlib
import hashlib
import json
import pathlib
import shutil
import subprocess
import sys
import time

import counters

HERE = pathlib.Path(__file__).resolve().parent
STACK = HERE/'stack-arm64.yaml'
NODES = ['mlx5-dev-host1', 'mlx5-dev-dpu1', 'mlx5-dev-host2', 'mlx5-dev-dpu2', 'mlx5-dev-tor']

PREFIX = 'mlx5-dev'
PAIRS = (1, 2)


def node(role, index=None):
    return f'{PREFIX}-{role}'+(str(index) if index is not None else '')


def select_profile(profile):
    global PREFIX, PAIRS, STACK, NODES
    PREFIX = 'mlx5-simple' if profile == 'simple' else 'mlx5-dev'
    PAIRS = (1,) if profile == 'simple' else (1, 2)
    STACK = HERE/('stack-simple-arm64.yaml' if profile == 'simple' else 'stack-arm64.yaml')
    NODES = [node(role, index) for index in PAIRS for role in ('host', 'dpu')]+[node('tor')]


def command(args, **kwargs):
    return subprocess.run(args, check=True, text=True, **kwargs)


def vm(*args, **kwargs):
    return command(['vm', *map(str, args)], **kwargs)


def guest(node, *args, **kwargs):
    return vm('shell', node, '--', *args, **kwargs)


def preflight():
    client = shutil.which('vm')
    if client is None:
        raise RuntimeError('vm is missing from PATH')
    root = int(command(['systemctl', '--user', 'show', 'vm-daemon.service', '-p', 'MainPID', '--value'], capture_output=True).stdout)
    if not root:
        raise RuntimeError('vm-daemon.service is not running')
    rows = command(['ps', '-eo', 'pid=,ppid=,args='], capture_output=True).stdout.splitlines()
    processes = [line.strip().split(None, 2) for line in rows]
    descendants = {root}
    while True:
        expanded = descendants | {int(pid) for pid, parent, args in processes if int(parent) in descendants}
        if expanded == descendants: break
        descendants = expanded
    candidates = [int(pid) for pid, parent, args in processes if int(pid) in descendants
                  and len(args.split()) == 2 and pathlib.Path(args.split()[0]).name == 'vm'
                  and args.split()[1] == 'daemon']
    if len(candidates) != 1:
        raise RuntimeError(f'Cannot identify one vm daemon beneath systemd PID {root}')
    expected = hashlib.sha256(pathlib.Path(client).read_bytes()).hexdigest()
    actual = command(['sudo', '-n', 'sha256sum', f'/proc/{candidates[0]}/exe'], capture_output=True).stdout.split()[0]
    if actual != expected:
        raise RuntimeError('Installed vm client does not match the running daemon; stop and resolve the mismatch')


def configure(node, role, index, count):
    guest(node, 'sudo', 'env', 'DEBIAN_FRONTEND=noninteractive', 'apt-get', '-o', 'DPkg::Lock::Timeout=120', 'update')
    packages = ['iperf3', 'ethtool', 'iproute2'] + (['openvswitch-switch'] if role == 'dpu' else [])
    guest(node, 'sudo', 'env', 'DEBIAN_FRONTEND=noninteractive', 'apt-get', '-o', 'DPkg::Lock::Timeout=120', 'install', '-y', *packages)
    vm('cp', HERE/'guest.py', node+':/tmp/mlx5-dev-guest.py')
    if role == 'dpu':
        vm('cp', HERE.parent/'standalone/sf-guest.py', node+':/tmp/mlx5-dev-sf.py')
    guest(node, 'sudo', 'python3', '/tmp/mlx5-dev-guest.py', 'configure', role, '--index', index, '--sf-count', count, '--pairs', len(PAIRS))


def up(count):
    inventory = vm('ps', '--format', 'json', capture_output=True).stdout
    # Refuse collisions before the cleanup scope is acquired, including stopped VMs.
    for existing_node in NODES:
        if existing_node in inventory:
            raise RuntimeError(f'{existing_node} already exists; inspect it or run this tool down first')
    try:
        vm('stack', 'up', '-f', STACK)
        for index in PAIRS:
            configure(node('dpu', index), 'dpu', index, count)
            configure(node('host', index), 'host', index, count)
        configure(node('tor'), 'tor', 0, count)
        connectivity()
    except BaseException:
        try:
            vm('stack', 'down', '--force', '-f', STACK)
        except subprocess.CalledProcessError as cleanup_error:
            print(f'warning: stack cleanup failed: {cleanup_error}', file=sys.stderr)
        raise
    print('MLX5_STACK_DEV_READY', flush=True)


def route(mode):
    vm('cp', HERE/'guest.py', node('tor')+':/tmp/mlx5-dev-guest.py')
    guest(node('tor'), 'sudo', 'python3', '/tmp/mlx5-dev-guest.py', 'route', 'tor', '--mode', mode, '--pairs', len(PAIRS))


def path(mode):
    if len(PAIRS) != 1:
        raise RuntimeError('Path comparison requires --profile simple')
    for role in ('dpu', 'tor', 'host'):
        machine = node(role, 1) if role != 'tor' else node(role)
        vm('cp', HERE/'guest.py', machine+':/tmp/mlx5-dev-guest.py')
        guest(machine, 'sudo', 'python3', '/tmp/mlx5-dev-guest.py', 'path', role,
              '--index', 1, '--pairs', 1, '--path', mode)


def connectivity():
    for index in PAIRS:
        targets = ['10.83.0.1'] + ([f'10.80.{3-index}.2'] if len(PAIRS) == 2 else [])
        for target in targets:
            guest(node('host', index), 'ping', '-I', f'10.80.{index}.2', '-c', '2', '-W', '2', '-M', 'do', '-s', '8972', target)


def snapshot(out, label):
    pressure = {name: pathlib.Path('/proc/pressure', name).read_text() for name in ('cpu', 'memory', 'io')}
    (out/f'{label}-host-pressure.json').write_text(json.dumps(pressure, indent=2))
    for node in NODES:
        script = 'set -eu; uname -a; ip -s link; ip route show table all; cat /proc/net/softnet_stat; cat /proc/pressure/cpu; cat /proc/pressure/memory'
        if 'dpu' in node:
            script += '; ovs-vsctl show; ovs-ofctl dump-ports dev-host; ovs-ofctl dump-ports dev-uplink-a; ovs-ofctl dump-ports dev-uplink-b; ip netns exec mlx5-dev ip -s link; ip netns exec mlx5-dev ip route'
        r = guest(node, 'sudo', 'sh', '-c', script, capture_output=True)
        (out/f'{label}-{node}.txt').write_text(r.stdout+r.stderr)
        vm('cp', HERE/'counter-guest.py', node+':/tmp/mlx5-counter-guest.py')
        r = guest(node, 'sudo', 'python3', '/tmp/mlx5-counter-guest.py', capture_output=True)
        (out/f'{label}-{node}-counters.json').write_text(r.stdout)
        if 'dpu' in node:
            settings = """import json, subprocess
ports=json.loads(subprocess.check_output(['devlink','-j','port','show'],text=True))['port']
for p in ports.values():
 if p.get('flavour')=='physical' and p.get('netdev'):
  for option in ['-l','-k']:
   subprocess.run(['ethtool',option,p['netdev']],check=True)
for name in ['host','uplink-a','uplink-b']:
 for option in ['-l','-k']:
  subprocess.run(['ip','netns','exec','mlx5-dev','ethtool',option,name],check=True)
"""
            r = guest(node, 'sudo', 'python3', '-c', settings, capture_output=True)
            (out/f'{label}-{node}-settings.txt').write_text(r.stdout+r.stderr)


def parse_result(data):
    if 'error' in data:
        raise RuntimeError(data['error'])
    result = data['end']
    if result['sum_received']['seconds'] <= 0 or result['sum_received']['bytes'] <= 0:
        raise RuntimeError('iperf completed without measured payload')
    return {'receiver_mbps': round(result['sum_received']['bits_per_second']/1e6, 2),
            'retransmits': result['sum_sent'].get('retransmits'),
            'receiver_bytes': result['sum_received']['bytes']}


def measure(out, label, index, target, port, mss, reverse, seconds, warmup):
    args = ['iperf3', '-c', target, '-B', f'10.80.{index}.2', '-p', str(port),
            '-M', str(mss), '-t', str(seconds), '-O', str(warmup), '--connect-timeout', '5000', '-J']
    if reverse: args.append('-R')
    print('START '+label, flush=True)
    r = subprocess.run(['vm', 'shell', node('host', index), '--', *args], text=True,
                       capture_output=True, timeout=seconds+warmup+30)
    (out/(label+'.json')).write_text(r.stdout)
    (out/(label+'.stderr')).write_text(r.stderr)
    r.check_returncode()
    row = {'test': label, **parse_result(json.loads(r.stdout))}
    print(json.dumps(row), flush=True)
    return row


def test(args):
    out = args.output.resolve()
    out.mkdir(parents=True, exist_ok=False)
    shutil.copyfile(STACK, out/'stack.yaml')
    (out/'runtime.txt').write_text(vm('version', capture_output=True).stdout)
    inventory = json.loads(vm('ps', '--format', 'json', capture_output=True).stdout)
    owned = [m for m in inventory['machines'] if m['name'] in NODES]
    if len(owned) != len(NODES):
        raise RuntimeError(f'Expected all {len(NODES)} fixture VMs before testing')
    (out/'machines.json').write_text(json.dumps(owned, indent=2))
    (out/'parameters.json').write_text(json.dumps({'seconds': args.seconds, 'warmup': args.warmup,
        'mss': args.mss, 'modes': args.modes, 'pairs': len(PAIRS), 'path': args.path, 'counters': getattr(args, 'counters', False), 'poll_ms': getattr(args, 'poll_ms', None), 'start_unix': time.time()}, indent=2))
    collect = getattr(args, 'counters', False)
    if collect:
        counters.device_snapshot(owned)  # Fail before changing routes if instrumentation is unavailable.
    rows = []
    try:
        for mode in args.modes:
            if args.path == 'bypass':
                path('bypass')
            else:
                if len(PAIRS) == 1: path('router')
                route(mode)
            connectivity()
            snapshot(out, mode+'-before')
            for mss in args.mss:
                for reverse in (False, True):
                    prefix = f'{mode}-mss{mss}-'+('reverse' if reverse else 'forward')
                    if collect:
                        fabric_before = counters.fabric_snapshot(owned)
                        (out/f'{prefix}-fabric-before.json').write_text(json.dumps(fabric_before, indent=2))
                        before = counters.device_snapshot(owned)
                        (out/f'{prefix}-device-before.json').write_text(json.dumps(before, indent=2))
                        snapshot(out, prefix+'-before')
                    polling = (counters.Poller(owned, out/f'{prefix}-device-series.jsonl', args.poll_ms/1000,
                               (args.seconds+args.warmup+30)*(4 if len(PAIRS) == 2 else 1)+10)
                               if getattr(args, 'poll_ms', None) else contextlib.nullcontext())
                    with polling:
                        for index in PAIRS:
                            rows.append(measure(out, prefix+f'-alone{index}', index, '10.83.0.1', 5200+index, mss, reverse, args.seconds, args.warmup))
                        if len(PAIRS) == 2:
                            # Distinct ToR listeners allow both flows to be measured simultaneously.
                            with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                                futures = [pool.submit(measure, out, prefix+f'-concurrent{index}', index, '10.83.0.1', 5200+index,
                                                       mss, reverse, args.seconds, args.warmup) for index in PAIRS]
                                failures = []
                                for future in futures:
                                    try: rows.append(future.result())
                                    except Exception as error: failures.append(error)
                                if failures: raise ExceptionGroup('Concurrent throughput tests failed', failures)
                            rows.append(measure(out, prefix+'-host-to-host', 1, '10.80.2.2', 5201, mss, reverse, args.seconds, args.warmup))
                    if collect:
                        after = counters.device_snapshot(owned)
                        fabric_after = counters.fabric_snapshot(owned)
                        (out/f'{prefix}-fabric-after.json').write_text(json.dumps(fabric_after, indent=2))
                        if fabric_before.keys() != fabric_after.keys():
                            raise RuntimeError('Fabric namespaces changed during measurement')
                        (out/f'{prefix}-fabric-delta.json').write_text(json.dumps({
                            pid: counters.guest_difference(fabric_before[pid], fabric_after[pid])
                            for pid in fabric_before}, indent=2))
                        (out/f'{prefix}-device-after.json').write_text(json.dumps(after, indent=2))
                        (out/f'{prefix}-device-delta.json').write_text(json.dumps(counters.difference(before, after), indent=2))
                        snapshot(out, prefix+'-after')
                        for machine in NODES:
                            before_guest = json.loads((out/f'{prefix}-before-{machine}-counters.json').read_text())
                            after_guest = json.loads((out/f'{prefix}-after-{machine}-counters.json').read_text())
                            (out/f'{prefix}-{machine}-counter-delta.json').write_text(
                                json.dumps(counters.guest_difference(before_guest, after_guest), indent=2))
                    (out/'summary.json').write_text(json.dumps(rows, indent=2)+'\n')
            snapshot(out, mode+'-after')
    finally:
        if len(PAIRS) == 1: path('router')
        route('symmetric')
    print(f'MLX5_STACK_DEV_TEST_PASSED: {out}', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--profile', choices=['full', 'simple'], default='full')
    sub = parser.add_subparsers(dest='action', required=True)
    create = sub.add_parser('up', help='Create and retain the selected ARM64 stack')
    create.add_argument('--sf-count', type=int, choices=range(3,64), default=3, metavar='3..63')
    sub.add_parser('down', help='Remove this stack and its device state')
    sub.add_parser('status', help='Show this stack')
    routes = sub.add_parser('route', help='Select ToR return path; DPU forward path stays on A')
    routes.add_argument('mode', choices=['symmetric', 'asymmetric'])
    tests = sub.add_parser('test', help='Verify connectivity and measure isolated/concurrent/cross-host traffic')
    tests.add_argument('--poll-ms', type=int, choices=range(100,5001), metavar='100..5000',
                       help='Poll device queues during each test window; implies --counters')
    tests.add_argument('--counters', action='store_true', help='Require device statistics and collect per-direction/MSS counters')
    tests.add_argument('--path', choices=['router', 'bypass'], default='router')
    tests.add_argument('--output', type=pathlib.Path, required=True)
    tests.add_argument('--seconds', type=int, choices=range(1,301), default=10, metavar='1..300')
    tests.add_argument('--warmup', type=int, choices=range(0,31), default=2, metavar='0..30')
    tests.add_argument('--mss', nargs='+', type=int, choices=[1460,8960], default=[1460,8960])
    tests.add_argument('--modes', nargs='+', choices=['symmetric','asymmetric'], default=['symmetric','asymmetric'])
    watch = sub.add_parser('watch', help='Poll device telemetry for a bounded duration')
    watch.add_argument('--output', type=pathlib.Path, required=True)
    watch.add_argument('--seconds', type=int, choices=range(1,301), default=30, metavar='1..300')
    watch.add_argument('--poll-ms', type=int, choices=range(100,5001), default=250, metavar='100..5000')
    args = parser.parse_args()
    if args.action == 'test' and args.poll_ms is not None:
        args.counters = True
    select_profile(args.profile)
    if args.action == 'test' and args.path == 'bypass':
        if args.profile != 'simple' or args.modes != ['symmetric']:
            parser.error('bypass requires --profile simple and --modes symmetric')
    preflight()
    if args.action == 'up': up(args.sf_count)
    elif args.action == 'down': vm('stack', 'down', '--force', '-f', STACK)
    elif args.action == 'status': vm('stack', 'ps', '-f', STACK)
    elif args.action == 'route': route(args.mode)
    elif args.action == 'watch':
        inventory = json.loads(vm('ps', '--format', 'json', capture_output=True).stdout)
        owned = [m for m in inventory['machines'] if m['name'] in NODES]
        if len(owned) != len(NODES):
            raise RuntimeError('Expected all fixture VMs before polling')
        with counters.Poller(owned, args.output, args.poll_ms/1000, args.seconds) as poller:
            poller.future.result()
        print(f'MLX5_STACK_DEV_POLL_PASSED: {args.output}')
    else: test(args)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError, ExceptionGroup) as error:
        print(f'mlx5 stack development command failed\n  system error: {error}', file=sys.stderr)
        sys.exit(1)
