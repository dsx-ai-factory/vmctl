# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import importlib.util
import json
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('gateway', ROOT / 'fabric/evpn-gateway.py')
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
        self.assertIn('no router bgp 65000 vrf nvr81111', removal)
        self.assertIn('no import vrf nvr92222', removal)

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
