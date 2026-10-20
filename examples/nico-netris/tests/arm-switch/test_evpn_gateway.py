# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('gateway', Path(__file__).parent / 'build/evpn-gateway.py')
G = importlib.util.module_from_spec(spec)
spec.loader.exec_module(G)


def rib(vni=61325, role=50400, prefix='192.168.49.6'):
    return {'rd': {'route': {'routeType': 5, 'ip': prefix, 'ipLen': 32, 'paths': [{
        'valid': True, 'peer': {'interface': 'swp1'}, 'vni': str(vni),
        'extendedCommunity': {'string': f'RT:4266030000:{role} RT:4266030000:{vni}'}}]}}}


class GatewayTest(unittest.TestCase):
    def test_return_path_uses_advertised_vni(self):
        with patch.object(G, 'ASN', 4200000111):
            running = 'router bgp 4200000111 vrf Vrf_1\n route-target import 4266030000:50400\n!\n'
            config = G.config(G.discover(rib()), running=running)
        self.assertIn('vrf nvr61325\n vni 61325', config)
        self.assertIn('router bgp 4200000111 vrf Vrf_1\n address-family ipv4 unicast', config)
        self.assertIn('import vrf nvr61325', config)
        self.assertIn('no route-target import 4266030000:50400', config)
        self.assertIn('import vrf Vrf_1', config)
        self.assertNotIn('import vrf default', config)

    def test_tenant_specific_import(self):
        config = G.config(G.discover(rib(62071, 50200, '10.123.0.2')))
        self.assertIn('route-target import 4266030000:62071', config)
        self.assertNotIn('route-target import 4266030000:50200', config)

    def test_creates_remote_encapsulation_context(self):
        with patch.object(G, 'run', return_value='') as run:
            G.ensure_links('61325', {})
        self.assertTrue(any(c.args[:8] == ('ip', 'link', 'add', 'nvx61325', 'type', 'vxlan', 'id', '61325') for c in run.call_args_list))

    def test_ambiguous_tenants_rejected(self):
        value = rib()
        value['second'] = rib(62071, 50200)['rd']
        with self.assertRaisesRegex(ValueError, 'overlapping'):
            G.discover(value)

    def test_identity_from_switch(self):
        running = 'vrf Vrf_1\n vni 4\nexit-vrf\nrouter bgp 4200000112\n bgp router-id 10.78.255.12\n'
        self.assertEqual(G.switch_settings(running, {'brv10001': {'address': '02:00:00:00:00:12'}}),
                         (4200000112, '10.78.255.12', '02:00:00:00:00:12'))

    def test_switch_without_service_vrf_waits_without_mutation(self):
        with patch.object(G, 'run', return_value='router bgp 4200000112\n') as run:
            G.reconcile()
        run.assert_called_once_with('vtysh', '-c', 'show running-config')

    def test_cross_vrf_reverse_path_filter_is_disabled(self):
        with patch.object(G, 'run', return_value='2\n') as run:
            G.ensure_service_forwarding()
        for interface in ('all', 'Vrf_1', 'brv10001', 'vxv10001'):
            self.assertIn(unittest.mock.call('sysctl', '-qw',
                f'net.ipv4.conf.{interface}.rp_filter=0'), run.call_args_list)
        with patch.object(G, 'run', return_value='0\n') as run:
            G.ensure_service_forwarding()
        self.assertTrue(all(c.args[1] == '-n' for c in run.call_args_list))

    def test_service_vrf_does_not_readvertise_host_routes(self):
        with patch.object(G, 'ASN', 4200000111):
            config = G.config(G.discover(rib()))
        service = config.split('router bgp 4200000111 vrf Vrf_1\n')[1].split('\nexit')[0]
        self.assertIn('advertise ipv4 unicast route-map NICO-EVPN-SERVICES', service)
        self.assertIn('match ip address prefix-list NICO-METALLB', config)

    def test_withdrawal_grace(self):
        state = G.discover(rib())
        retained = G.retain_missing({}, state, 100)
        self.assertEqual(G.retain_missing({}, retained, 159), retained)
        self.assertEqual(G.retain_missing({}, retained, 160), {})

if __name__ == '__main__':
    unittest.main()
