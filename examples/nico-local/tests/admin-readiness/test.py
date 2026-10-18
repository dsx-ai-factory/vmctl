# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch
import json
import subprocess
import tempfile
import os

path = Path(__file__).resolve().parents[2] / 'verify-admin-routes.py'
spec = importlib.util.spec_from_file_location('readiness', path)
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)


class ReadinessTest(unittest.TestCase):
    def test_rejects_missing_wrong_and_unusable_return_routes(self):
        for route in ({'dst': 'default', 'dev': 'svc-br'},
                      {'dst': '192.168.49.7', 'dev': 'oob'},
                      {'dst': '192.168.49.7', 'dev': 'svc-br', 'type': 'unreachable'},
                      {'dst': '192.168.49.7', 'dev': 'svc-br', 'flags': ['linkdown']}):
            with self.assertRaises(ValueError):
                gate.require_route([route], '192.168.49.7', dev='svc-br')
        gate.require_route([{'dst': '192.168.49.7/32', 'dev': 'svc-br'}],
                           '192.168.49.7', dev='svc-br')

    def test_transient_success_does_not_release_gate(self):
        now = [0]
        calls = []
        def sleep(seconds):
            now[0] += seconds
        def check(deadline):
            calls.append(now[0])
            if now[0] in (0, 4):
                raise ValueError('return route missing')
        gate.wait_ready(check, timeout=20, stable_seconds=4,
                        clock=lambda: now[0], sleep=sleep)
        self.assertEqual(calls, [0, 2, 4, 6, 8, 10])

    def test_timeout_preserves_last_failure(self):
        now = [0]
        def check(deadline):
            raise ValueError('missing DPU service route')
        def sleep(seconds):
            now[0] += seconds
        with self.assertRaises(TimeoutError) as caught:
            gate.wait_ready(check, timeout=4, clock=lambda: now[0], sleep=sleep)
        self.assertIn('missing DPU service route', str(caught.exception.__cause__))

    def test_architecture_query_failure_is_not_a_successful_skip(self):
        with tempfile.TemporaryDirectory() as directory:
            vm = Path(directory) / 'vm'
            for output, status, expected in [('', 1, 1), ('x86_64', 0, 0)]:
                vm.write_text(f'#!/bin/sh\nprintf "%s\\n" "{output}"\nexit {status}\n')
                vm.chmod(0o755)
                result = subprocess.run([str(path.parent / 'verify-arm-ipxe.sh')],
                    env={**os.environ, 'VM_BIN': str(vm)}, capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode, expected, result.stderr)

    def test_success_after_deadline_is_rejected(self):
        now = [0]
        def check(deadline):
            now[0] += 3
        with self.assertRaises(TimeoutError):
            gate.wait_ready(check, timeout=4, stable_seconds=1,
                            clock=lambda: now[0], sleep=lambda seconds: now.__setitem__(0, now[0] + seconds))

    def test_verify_uses_real_discovery_and_retries_pending_service(self):
        now = [0]
        attempts = [0]
        budgets = []
        hosts = ['192.168.49.5', '192.168.49.6']
        vips = ['10.1.0.1', '10.1.0.2', '10.1.0.3']
        names = ['nico-pxe-external', 'unbound-external-udp', 'nico-api-external']
        configs = {f'hbn-{index}': (
            f'vrf vpc_61325\n vni 61325\n ip route {host}/32 vlan175\nexit-vrf\n'
            'router bgp 4268060438 vrf vpc_61325\n'
            ' address-family l2vpn evpn\n'
            '  route-target import 4266030000:50100\n'
            '  route-target export 4266030000:50400\n'
            ' exit-address-family\nexit\n') for index, host in enumerate(hosts)}
        def run(args, **kwargs):
            budgets.append(kwargs['timeout'])
            if 'pods' in args:
                result = {'items': [{'metadata': {'name': name}, 'status': {
                    'containerStatuses': [{'name': 'doca-hbn', 'ready': True}]}}
                    for name in configs]}
            elif 'show running-config' in args:
                return subprocess.CompletedProcess(args, 0, configs[args[args.index('exec') + 1]])
            elif 'svc' in args:
                attempts[0] += 1
                result = {'items': [{'metadata': {'name': name}, 'status': {
                    'loadBalancer': {'ingress': [{'ip': vip}] if attempts[0] > 1 else []}}}
                    for name, vip in zip(names, vips)]}
            elif 'curl' in args:
                return subprocess.CompletedProcess(args, 0, '')
            elif 'nico-local-dpf-tor' in args:
                result = [{'dst': host, 'dev': 'nbr61325', 'protocol': 'bgp'} for host in hosts]
                result += [{'dst': vip, 'gateway': '10.125.0.2', 'dev': 'cp-uplink'} for vip in vips]
            elif 'nico-local-dpf-nico' in args:
                result = [{'dst': host, 'gateway': '10.125.0.1', 'dev': 'nico-vm-fabric'} for host in hosts]
            elif 'vrf' in args:
                result = [{'dst': vip, 'protocol': 'bgp'} for vip in vips]
            else:
                self.fail(f'unexpected command: {args}')
            return subprocess.CompletedProcess(args, 0, json.dumps(result))
        original_wait = gate.wait_ready
        def wait(check):
            original_wait(check, timeout=20, stable_seconds=4, clock=lambda: now[0],
                          sleep=lambda seconds: now.__setitem__(0, now[0] + seconds))
        with patch.object(gate.subprocess, 'run', side_effect=run), \
             patch.object(gate.time, 'monotonic', side_effect=lambda: now[0]), \
             patch.object(gate, 'wait_ready', side_effect=wait), \
             patch.dict(gate.os.environ, {}, clear=True):
            gate.verify()
        self.assertEqual(attempts[0], 4)
        self.assertTrue(all(0 < budget <= 20 for budget in budgets))
        self.assertLess(budgets[-1], budgets[0])


if __name__ == '__main__':
    unittest.main()
