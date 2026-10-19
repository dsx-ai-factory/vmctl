# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import importlib.util
from pathlib import Path
import unittest
spec = importlib.util.spec_from_file_location('uplink', Path(__file__).resolve().parents[2] / 'service-uplink.py')
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

class ServiceUplinkTests(unittest.TestCase):
    def setUp(self):
        self.peers, self.links, self.writes, self.vnets = [], [], [], []
        self.pools = [{'metadata': {'name': name}, 'spec': {'addresses': [value]}}
                      for name, value in [('vip-pool-internal', '192.168.51.200-192.168.51.220'),
                                          ('vip-pool-external', '192.168.51.221-192.168.51.230')]]
    def api(self, method, path, payload=None):
        if method == 'POST':
            self.writes.append(copy.deepcopy(payload))
            self.peers.append(dict(copy.deepcopy(payload), id=8))
            return {'id': 8}
        return {'/api/v2/ports': [{'id': 26, 'ifName': 'Ethernet6', 'switch': {'id': 9, 'name': 'nico-netris-tor1', 'type': 'switch'}}],
                '/api/v2/hw/9': {'id': 9, 'site': {'id': 4}},
                '/api/v2/vnet': self.vnets, '/api/v2/link': self.links, '/api/v2/ebgp': self.peers}[path]
    def test_resolves_ids_and_preserves_filtered_idempotent_peer(self):
        m.reconcile(self.api, self.pools)
        m.reconcile(self.api, self.pools)
        self.assertEqual(len(self.writes), 1)
        p = self.writes[0]
        self.assertEqual((p['port'], p['hardware'], p['site']), ({'id': 26}, {'id': 9}, {'id': 4}))
        self.assertEqual(p['prefixListOutbound'], 'deny 0.0.0.0/0 le 32')
        self.assertEqual(p['defaultOriginate'], 'disabled')
        self.assertEqual((p['vlan'], p['untagged']), (3598, True))
        for line in p['prefixListInbound'].splitlines():
            self.assertTrue(line.endswith('ge 32 le 32') or line.endswith('/32'))
    def test_native_arm_service_port(self):
        def api(method, path, payload=None):
            value = self.api(method, path, payload)
            if method == 'GET' and path == '/api/v2/ports':
                value[0]['ifName'] = 'swp6'
            return value
        m.reconcile(api, self.pools)
        self.assertEqual(self.writes[0]['port'], {'id': 26})

    def test_occupied_port_never_writes(self):
        self.links = [{'local': {'id': 26}, 'remote': {'id': 30}}]
        with self.assertRaisesRegex(RuntimeError, 'reserved'):
            m.reconcile(self.api, self.pools)
        self.assertFalse(self.writes)
    def test_unowned_peer_never_adopted(self):
        self.peers = [{'name': m.NAME, 'port': {'id': 26}}]
        with self.assertRaisesRegex(RuntimeError, 'conflicts'):
            m.reconcile(self.api, self.pools)
        self.assertFalse(self.writes)
    def test_changed_filter_is_not_silently_overwritten(self):
        m.reconcile(self.api, self.pools)
        self.peers[0]['prefixListInbound'] = 'permit 0.0.0.0/0 le 32'
        with self.assertRaisesRegex(RuntimeError, 'prefixListInbound'):
            m.reconcile(self.api, self.pools)
        self.assertEqual(len(self.writes), 1)
    def test_service_vlan_collision_never_writes(self):
        self.vnets = [{'vlanID': 3598}]
        with self.assertRaisesRegex(RuntimeError, 'VLAN 3598'):
            m.reconcile(self.api, self.pools)
        self.assertFalse(self.writes)
    def test_missing_pools_fail_before_mutation(self):
        with self.assertRaises(ValueError): m.reconcile(self.api, [])
        self.assertFalse(self.writes)
    def test_missing_readback_is_failure(self):
        def api(method, path, payload=None):
            return {'id': 8} if method == 'POST' else self.api(method, path, payload)
        with self.assertRaisesRegex(RuntimeError, 'could not be verified'):
            m.reconcile(api, self.pools)

class ControllerNetworkTests(unittest.TestCase):
    def test_service_advertisements_are_scoped_to_peer_and_pools(self):
        items=m.controller_resources('nico-controller',4200000311)['items']
        self.assertEqual(items[0]['spec']['peerASN'],4200000311)
        self.assertEqual(items[0]['spec']['sourceAddress'],'10.125.0.2')
        self.assertEqual(items[1]['spec']['peers'],[m.NAME])
        self.assertEqual(items[1]['spec']['aggregationLength'],32)
    def test_only_discovered_host_routes_override_connected_admin_network(self):
        s=m.controller_network(['192.168.49.6/32','192.168.49.5/32'])
        self.assertIn('Destination=192.168.49.5/32\nGateway=10.125.0.1',s)
        self.assertNotIn('Destination=192.168.49.0/24',s)
        for routes in [[],['192.168.49.5/32']*2,['192.168.49.0/24','192.168.49.6/32'],['10.0.0.1/32','192.168.49.6/32']]:
            with self.assertRaises(ValueError): m.controller_network(routes)
