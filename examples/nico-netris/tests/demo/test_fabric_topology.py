# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('fabric', Path(__file__).resolve().parents[2] / 'fabric-topology.py')
fabric = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fabric)

class FabricTopologyTests(unittest.TestCase):
    def setUp(self):
        self.ports = [{'id': p, 'ifName': interface, 'switch': {'name': name, 'type': 'switch'}}
                      for p, name, interface in [(51, 'nico-netris-tor1', 'Ethernet5'),
                                                 (71, 'nico-netris-tor2', 'Ethernet1')]]
        self.links = []
        self.writes = []

    def request(self, method, path, payload=None):
        if method == 'POST':
            self.writes.append(payload)
            self.links.append(dict(payload, id=270))
            return {'id': 270}
        return self.ports if path.endswith('ports') else self.links

    def test_resolves_live_ids_and_is_idempotent(self):
        self.assertEqual(fabric.reconcile(self.request)['id'], 270)
        self.assertEqual(self.writes, [{'local': {'id': 51}, 'remote': {'id': 71}, 'underlay': 'enabled'}])
        self.links[0]['local'], self.links[0]['remote'] = self.links[0]['remote'], self.links[0]['local']
        fabric.reconcile(self.request)
        self.assertEqual(len(self.writes), 1)

    def test_native_arm_port_names(self):
        for port in self.ports:
            port['ifName'] = port['ifName'].replace('Ethernet', 'swp')
        self.assertEqual(fabric.reconcile(self.request)['id'], 270)

    def test_refuses_conflicting_link(self):
        for remote, underlay in [(72, 'enabled'), (71, 'disabled')]:
            with self.subTest(remote=remote, underlay=underlay):
                self.links = [{'id': 1, 'local': {'id': 51}, 'remote': {'id': remote}, 'underlay': underlay}]
                with self.assertRaisesRegex(RuntimeError, 'conflicts'):
                    fabric.reconcile(self.request)
                self.assertEqual(self.writes, [])

    def test_missing_or_ambiguous_port_never_writes(self):
        original = self.ports[:]
        for ports in [original[:1], original + original[:1]]:
            self.ports = ports
            with self.assertRaisesRegex(RuntimeError, 'Expected one Netris port'):
                fabric.reconcile(self.request)
            self.assertEqual(self.writes, [])

    def test_failed_readback_does_not_claim_success(self):
        def request(method, path, payload=None):
            if method == 'POST':
                return {'id': 270}
            return self.ports if path.endswith('ports') else []
        with self.assertRaisesRegex(RuntimeError, 'could not be verified'):
            fabric.reconcile(request)

if __name__ == '__main__':
    unittest.main()
