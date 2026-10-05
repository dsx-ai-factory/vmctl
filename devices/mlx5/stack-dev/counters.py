# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Collect device counters and compare snapshots without conflating loss and waits."""
import json
import pathlib
import re
import subprocess


def endpoints(machine):
    runtime = machine['runtime']
    pattern = rf'mlx5 pprof pid={runtime["pid"]} port=([^ ]+) url=(http://127\.0\.0\.1:[0-9]+)'
    found = dict(re.findall(pattern, pathlib.Path(runtime['log_path']).read_text()))
    expected = {d['port'] for d in machine.get('devices', [])}
    if not expected or set(found) != expected:
        raise RuntimeError(f'{machine["name"]}: missing device statistics; recreate this fixture with VM_MLX5_PPROF=1')
    return sorted(set(found.values()))


def device_snapshot(machines, locations=None):
    result = {}
    for machine in machines:
        if not machine.get('devices'):
            continue
        entries = []
        for url in (locations[machine['name']] if locations is not None else endpoints(machine)):
            # The listener belongs to the VM process's network namespace.
            response = subprocess.run(['sudo', '-n', 'nsenter', '-t', str(machine['runtime']['pid']),
                '-n', '--', 'curl', '--fail', '--silent', '--show-error', '--max-time', '5',
                url+'/debug/mlx5/stats'], check=True, capture_output=True, text=True, timeout=8)
            observations = json.loads(response.stdout)
            if not observations or any(not e.get('groups') for e in observations):
                raise RuntimeError(f'{machine["name"]}: empty device statistics')
            for entry in observations:
                entries.append({**entry, 'endpoint': url})
        if {e['attachment'] for e in entries} != {d['port'] for d in machine['devices']}:
            raise RuntimeError(f'{machine["name"]}: incomplete attachment statistics')
        result[machine['name']] = {'generation': machine['runtime']['generation'], 'entries': entries}
    return result


def flatten(snapshot):
    result = {}
    for name, machine in snapshot.items():
        for entry in machine['entries']:
            for group, values in entry['groups'].items():
                key = (name, machine['generation'], entry['endpoint'], entry['id'], entry['attachment'], group)
                if key in result:
                    raise RuntimeError('Duplicate device counter identity')
                result[key] = values
    return result


def difference(before, after):
    before, after = flatten(before), flatten(after)
    if before.keys() != after.keys():
        raise RuntimeError('Device counter identities changed during measurement')
    rows = []
    for key, values in after.items():
        previous = before[key]
        if values.keys() != previous.keys():
            raise RuntimeError('Device counter fields changed during measurement')
        delta, gauges = {}, {}
        for metric, value in values.items():
            if metric == 'ring_generation' and value != previous[metric]:
                raise RuntimeError(f'Queue was recreated during measurement: {key}')
            if metric in ('queue_depth', 'queue_peak') or (metric.startswith('ring_') and metric != 'ring_observations'):
                gauges[metric] = {'before': previous[metric], 'after': value}
            elif value < previous[metric]:
                raise RuntimeError(f'Device counter decreased: {key} {metric}')
            else:
                delta[metric] = value-previous[metric]
        rows.append({'machine': key[0], 'attachment': key[4], 'id': key[3], 'group': key[5],
                     'delta': delta, 'gauges': gauges})
    return rows


def guest_values(snapshot, prefix='root'):
    result = {}
    for link in snapshot['links']:
        for direction, values in link.get('stats64', link.get('stats', {})).items():
            for metric, value in values.items():
                if isinstance(value, int):
                    result[f'{prefix}/link/{link["ifname"]}/{direction}/{metric}'] = value
    for name, output in snapshot['ethtool'].items():
        for metric, value in re.findall(r'^\s*([^:\n]+):\s*([0-9]+)\s*$', output, re.MULTILINE):
            result[f'{prefix}/ethtool/{name}/{metric}'] = int(value)
    for name in ('snmp', 'netstat'):
        lines = snapshot[name].splitlines()
        for header, values in zip(lines[::2], lines[1::2]):
            for metric, value in zip(header.split()[1:], values.split()[1:]):
                result[f'{prefix}/{name}/{header.split()[0]}/{metric}'] = int(value)
    # softnet is per CPU and shared between namespaces; read only once.
    if prefix == 'root':
        for cpu, line in enumerate(snapshot['softnet'].splitlines()):
            for metric, value in zip(('processed', 'dropped', 'time_squeeze'), line.split()[:3]):
                result[f'softnet/cpu{cpu}/{metric}'] = int(value, 16)
    for qdisc in snapshot['qdiscs']:
        for metric in ('bytes', 'packets', 'drops', 'overlimits', 'requeues'):
            if metric in qdisc:
                result[f'{prefix}/qdisc/{qdisc.get("dev")}/{qdisc.get("handle")}/{metric}'] = qdisc[metric]
    if 'sf_namespace' in snapshot:
        result.update(guest_values(snapshot['sf_namespace'], 'sf'))
    return result


def guest_difference(before, after):
    before, after = guest_values(before), guest_values(after)
    # Driver snapshots are asynchronous; retain signed changes rather than
    # interpreting a decreasing/reset OS counter as an unsigned loss total.
    return {'changed': {key: {'before': before[key], 'after': value, 'change': value-before[key]}
                        for key, value in after.items() if key in before and value != before[key]},
            'appeared': sorted(after.keys()-before.keys()), 'disappeared': sorted(before.keys()-after.keys())}


def fabric_snapshot(machines):
    """Read the managed fabric namespaces containing this fixture's TAPs."""
    namespaces = {nic['namespace_pid'] for machine in machines
                  for nic in machine['runtime'].get('nics', []) if nic.get('namespace_pid')}
    result = {}
    for pid in sorted(namespaces):
        def read(*args):
            response = subprocess.run(['sudo', '-n', 'nsenter', '-t', str(pid), '-n', '--', *args],
                                      check=True, capture_output=True, text=True)
            return json.loads(response.stdout)
        result[str(pid)] = {'links': read('ip', '-j', '-s', 'link'),
                            'qdiscs': read('tc', '-j', '-s', 'qdisc', 'show'),
                            'ethtool': {}, 'snmp': '', 'netstat': '', 'softnet': ''}
    return result


class Poller:
    """Bounded device-only polling; all failures return to the caller on close."""
    def __init__(self, machines, output, interval, seconds):
        import threading
        if not 0.1 <= interval <= 5 or not 0 < seconds <= 1800:
            raise ValueError('Polling requires interval 0.1..5 seconds and duration 0..1800 seconds')
        self.machines, self.output = machines, pathlib.Path(output)
        self.interval, self.seconds = interval, seconds
        self.stop = threading.Event()
        self.locations = {m['name']: endpoints(m) for m in machines if m.get('devices')}

    def _sample(self):
        import time
        started = time.monotonic()
        timestamp = time.time_ns()
        data = device_snapshot(self.machines, self.locations)
        finished = time.monotonic()
        record = {'unix_ns': timestamp, 'elapsed_seconds': started-self.started,
                  'collection_seconds': finished-started,
                  'interval_overrun': finished-started > self.interval, 'devices': data}
        self.stream.write(json.dumps(record, separators=(',', ':'))+'\n')
        self.stream.flush()

    def _run(self):
        import time
        due = self.started+self.interval
        deadline = self.started+self.seconds
        while not self.stop.wait(max(0, min(due, deadline)-time.monotonic())):
            if time.monotonic() >= deadline:
                return
            self._sample()
            # Skip missed ticks rather than producing a burst of catch-up reads.
            due = max(due+self.interval, time.monotonic())

    def __enter__(self):
        import concurrent.futures
        import time
        self.pool = None
        self.stream = self.output.open('x')
        self.started = time.monotonic()
        try:
            self._sample()  # Instrumentation must work before the measured traffic starts.
            self.pool = concurrent.futures.ThreadPoolExecutor(max_workers=1)
            self.future = self.pool.submit(self._run)
        except BaseException:
            if self.pool is not None:
                self.pool.shutdown(wait=True)
            self.stream.close()
            raise
        return self

    def __exit__(self, kind, error, traceback):
        self.stop.set()
        try:
            try:
                self.future.result()
            except BaseException as poll_error:
                if error is not None and error is not poll_error:
                    raise BaseExceptionGroup('Measurement and telemetry collection failed', [error, poll_error])
                raise
        finally:
            self.pool.shutdown(wait=True)
            self.stream.close()
