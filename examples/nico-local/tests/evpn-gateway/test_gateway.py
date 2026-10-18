# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
import subprocess
from pathlib import Path
import unittest
import tempfile
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('gateway', ROOT / 'fabric/build/evpn-gateway.py')
G = importlib.util.module_from_spec(spec)
spec.loader.exec_module(G)


def fixture(vni=62004, prefix='10.123.0.0', role=50200):
    rib = json.loads((Path(__file__).parent / 'testdata/tenant-route.json').read_text())
    route = next(v for v in next(iter(rib.values())).values() if isinstance(v, dict))
    route['ip'] = prefix
    for p in G.paths(route['paths']):
        p['vni'] = str(vni)
        p['extendedCommunity']['string'] = f'RT:11414:{vni} RT:4266030000:{role} ET:8'
    return rib


class GatewayTest(unittest.TestCase):
    def test_all_switch_ports_accept_tenant_routes(self):
        for interface in ('dpu1', 'dpu8b', 'dpu9', 'dpu16', 'dpu16b', 'dpu17', 'dpu0'):
            with self.subTest(interface=interface):
                rib = fixture()
                for rd in rib.values():
                    for route in rd.values():
                        if isinstance(route, dict):
                            for path in G.paths(route['paths']):
                                path['peer']['interface'] = interface
                self.assertEqual(bool(G.discover(rib)), interface not in ('dpu17', 'dpu0'))

    def test_captured_tenant_uses_its_own_vni_and_rt(self):
        state = G.discover(fixture())
        self.assertEqual(list(state), ['62004'])
        self.assertEqual(state['62004']['import_rt'], '11414:62004')
        config = G.config(state)
        self.assertIn('vni 62004', config)
        self.assertIn('route-target import 11414:62004', config)
        self.assertNotIn('61325', config)
        self.assertNotIn('route-target import 4266030000:50200', config)
        self.assertIn('advertise ipv4 unicast route-map NICO-EVPN-SERVICES', config)

    def test_multiple_dynamic_allocations_and_withdrawal(self):
        a = fixture(81111, '10.124.0.0')
        a['another-rd'] = next(iter(fixture(92222, '10.125.0.0').values()))
        desired = G.discover(a)
        self.assertEqual(set(desired), {'81111', '92222'})
        retained = G.retain_missing({}, desired, 100)
        self.assertEqual(set(retained), set(desired))
        self.assertEqual(G.retain_missing({}, retained, 159), retained)
        self.assertEqual(G.retain_missing({}, retained, 160), {})
        self.assertNotIn('missing_since', G.retain_missing(desired, retained, 150)['81111'])
        removal = G.config({}, desired)
        self.assertNotIn('no router bgp', removal)
        self.assertIn('no import vrf nvr92222', removal)

    def test_withdrawal_removes_linux_links_before_frr_and_retries_each_stage(self):
        for failure in ('router', 'vrf'):
            with self.subTest(failure=failure):
                previous = G.discover(fixture())
                previous['62004']['missing_since'] = 0
                links = set(G.names('62004'))
                objects = {'router', 'vrf'}
                detached = False
                fail_once = True
                successful_removals = []

                def run(*args):
                    nonlocal detached, fail_once
                    if args[:3] == ('vtysh', '-c', 'show bgp l2vpn evpn route detail json'):
                        return '{}'
                    if args[:4] == ('ip', '-d', '-j', 'link'):
                        return json.dumps([{'ifname': name} for name in links])
                    if args == ('vtysh', '-c', 'show running-config'):
                        return ('vrf nvr62004\n exit-vrf\n!\n' if 'vrf' in objects else '') + (
                            'router bgp 65000 vrf nvr62004\n!\n' if 'router' in objects else '')
                    if args[:2] in (('vtysh', '-C'), ('vtysh', '-f')):
                        candidate = Path(args[-1]).read_text()
                        self.assertNotIn('no router bgp', candidate)
                        self.assertNotIn('no vrf ', candidate)
                        if args[1] == '-f':
                            self.assertIn('no import vrf nvr62004', candidate)
                            detached = True
                        return ''
                    if args[:3] == ('ip', 'link', 'delete'):
                        self.assertTrue(detached)
                        links.remove(args[3])
                        return ''
                    commands = {'no router bgp 65000 vrf nvr62004': 'router', 'no vrf nvr62004': 'vrf'}
                    if args[:4] == ('vtysh', '-c', 'configure terminal', '-c') and args[4] in commands:
                        kind = commands[args[4]]
                        self.assertFalse(links)
                        self.assertIn(kind, objects, 'must not delete an already absent FRR object')
                        if kind == 'vrf':
                            self.assertNotIn('router', objects)
                        if fail_once and failure == kind:
                            fail_once = False
                            raise ValueError('temporary FRR failure')
                        objects.remove(kind)
                        successful_removals.append(kind)
                        return ''
                    self.fail(f'unexpected command: {args}')

                with tempfile.TemporaryDirectory() as directory:
                    state = Path(directory) / 'state.json'
                    state.write_text(json.dumps(previous))
                    with patch.object(G, 'STATE', state), patch.object(G, 'run', side_effect=run):
                        with self.assertRaisesRegex(ValueError, 'temporary FRR failure'):
                            G.reconcile()
                        self.assertEqual(json.loads(state.read_text()), previous)
                        G.reconcile()
                        self.assertEqual(json.loads(state.read_text()), {})
                        G.reconcile()
                        self.assertEqual(successful_removals, ['router', 'vrf'])

    def test_failed_command_diagnostic_preserves_both_streams(self):
        error = subprocess.CalledProcessError(13, ['vtysh', '-f', '/tmp/candidate.conf'],
                                              output='% router deletion rejected\n', stderr='line 42: command failed\n')
        self.assertEqual(G.failure_detail(error),
                         'command failed\n  command: vtysh -f /tmp/candidate.conf\n  exit status: 13'
                         '\n  stdout: % router deletion rejected\n  stderr: line 42: command failed')

    def test_timeout_diagnostic_preserves_partial_output(self):
        error = subprocess.TimeoutExpired(['vtysh', '-c', 'show running-config'], 30,
                                          output=b'partial output\n', stderr=b'partial error\n')
        self.assertEqual(G.failure_detail(error),
                         "command timed out after 30s\n  command: vtysh -c 'show running-config'"
                         '\n  stdout: partial output\n  stderr: partial error')

    def test_zero_exit_frr_rejections_on_either_stream_are_failures(self):
        command = ('vtysh', '-c', 'configure terminal')
        for stdout, stderr in (('% rejected\n', ''), ('', '% rejected\n')):
            with self.subTest(stdout=stdout, stderr=stderr):
                completed = subprocess.CompletedProcess(command, 0, stdout=stdout, stderr=stderr)
                with patch.object(G.subprocess, 'run', return_value=completed):
                    with self.assertRaisesRegex(ValueError, 'FRR rejected configuration') as caught:
                        G.run(*command)
                    self.assertIn("command: vtysh -c 'configure terminal'", str(caught.exception))
                    self.assertIn('% rejected', str(caught.exception))

    def test_local_service_routes_do_not_create_contexts(self):
        rib = fixture()
        for rd in rib.values():
            for route in rd.values():
                if isinstance(route, dict):
                    for p in G.paths(route['paths']):
                        p['peer']['interface'] = 'cp-uplink'
        self.assertEqual(G.discover(rib), {})

    def test_invalid_or_ambiguous_discovery_is_rejected(self):
        for vni in (0, 16777216):
            with self.assertRaises(ValueError): G.discover(fixture(vni))
        rib = fixture()
        rib['another-rd'] = next(iter(fixture(92222).values()))
        with self.assertRaisesRegex(ValueError, 'overlapping'): G.discover(rib)
        with self.assertRaises(ValueError): G.discover([])
        rib = fixture()
        for route in next(iter(rib.values())).values():
            if isinstance(route, dict):
                for p in G.paths(route['paths']):
                    p['extendedCommunity']['string'] = 'RT:4266030000:50200'
        with self.assertRaisesRegex(ValueError, 'VNI-specific'): G.discover(rib)

    def test_route_target_order_and_extra_auto_targets_do_not_conflict(self):
        for role in (50400, 50200):
            with self.subTest(role=role):
                rib = fixture(61325, '192.168.49.0', role)
                other = fixture(61325, '192.168.49.0', role)
                for route in next(iter(other.values())).values():
                    if isinstance(route, dict):
                        for path in G.paths(route['paths']):
                            path['extendedCommunity']['string'] = (
                                f'RT:0:61325 RT:11414:61325 RT:4266030000:{role} ET:8')
                rib['another-rd'] = next(iter(other.values()))
                self.assertEqual(G.discover(rib)['61325']['import_rt'], '11414:61325')
                self.assertEqual(G.discover(dict(reversed(list(rib.items())))), G.discover(rib))

    def test_disjoint_specific_route_targets_are_rejected(self):
        rib = fixture()
        other = fixture()
        for route in next(iter(other.values())).values():
            if isinstance(route, dict):
                for path in G.paths(route['paths']):
                    path['extendedCommunity']['string'] = 'RT:999:62004 RT:4266030000:50200'
        rib['another-rd'] = next(iter(other.values()))
        with self.assertRaisesRegex(ValueError, 'inconsistent route targets'):
            G.discover(rib)

    def test_retry_does_not_readd_existing_route_targets(self):
        contexts = G.discover(fixture())
        running = ('router bgp 65000 vrf nvr62004\n'
                   ' address-family l2vpn evpn\n'
                   '  route-target import 11414:62004\n'
                   '  route-target export 4266030000:50100\n'
                   ' exit-address-family\n!\n')
        self.assertNotIn('route-target ', G.config(contexts, running=running))
        changed = running.replace('11414:62004', '0:62004')
        candidate = G.config(contexts, running=changed)
        self.assertIn('no route-target import 0:62004', candidate)
        self.assertIn('  route-target import 11414:62004', candidate)
        self.assertNotIn('route-target export', candidate)

    def test_shared_vtep_has_one_router_mac_across_admin_and_tenant_vnis(self):
        calls = []
        with patch.object(G, 'run', side_effect=lambda *args: calls.append(args)):
            for vni in ('61325', '62071'):
                G.ensure_links(vni, {})
        bridge_updates = [c for c in calls if c[:3] == ('ip', 'link', 'set')
                          and c[3].startswith('nbr') and 'address' in c]
        self.assertEqual(len(bridge_updates), 2)
        self.assertEqual(len({c[c.index('address') + 1] for c in bridge_updates}), 1)

    def test_forwarding_context_carries_discovered_vni(self):
        calls = []
        original = G.run
        try:
            G.run = lambda *args: calls.append(args)
            G.ensure_links('81111', {})
        finally:
            G.run = original
        vx = next(c for c in calls if c[:4] == ('ip', 'link', 'add', 'nvx81111'))
        self.assertEqual(vx[vx.index('id') + 1], '81111')
        self.assertIn(('ip', 'link', 'set', 'nvx81111', 'master', 'nbr81111', 'addrgenmode', 'none'), calls)
        self.assertIn(('ip', 'link', 'add', 'nvr81111', 'type', 'vrf', 'table', '181111'), calls)


if __name__ == '__main__': unittest.main()
