# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('native', Path(__file__).parent / 'build/nvue-apply-prototype.py')
native = importlib.util.module_from_spec(spec)
spec.loader.exec_module(native)


class UnderlayTests(unittest.TestCase):
    def fixture(self):
        return {'neighbor': {'swp2': {'type': 'unnumbered', 'remote-as': 4200000382,
                                    'peer-group': 'underlay_ssp'}},
                'peer-group': {'underlay_ssp': {'bfd': {'enable': 'on'}, 'address-family': {
                    'ipv4-unicast': {'policy': {'outbound': {}}},
                    'l2vpn-evpn': {'enable': 'on'}}}}}

    def test_controller_unnumbered_neighbor_activates_both_families(self):
        lines, families = native.render_neighbors(self.fixture(), ['swp1', 'swp2'])
        self.assertIn(' neighbor swp2 interface remote-as 4200000382', lines)
        self.assertIn(' neighbor swp2 peer-group underlay_ssp', lines)
        self.assertIn(' neighbor underlay_ssp bfd', lines)
        for family in ('ipv4-unicast', 'l2vpn-evpn'):
            self.assertIn('  neighbor underlay_ssp activate', families[family])

    def test_management_neighbor_is_rejected(self):
        value = self.fixture()
        value['neighbor']['enp0s3'] = value['neighbor'].pop('swp2')
        with self.assertRaisesRegex(ValueError, 'managed switch-port'):
            native.render_neighbors(value, ['swp1', 'swp2'])

    def test_unknown_policy_is_rejected(self):
        value = self.fixture()
        value['peer-group']['underlay_ssp']['address-family']['ipv4-unicast']['policy']['outbound'] = {'unknown': 'deny'}
        with self.assertRaisesRegex(ValueError, 'Unsupported BGP policy'):
            native.render_neighbors(value, ['swp1', 'swp2'])


class OverlayMTUTests(unittest.TestCase):
    def test_ipv4_encapsulation_overhead_is_reserved(self):
        interfaces = {'swp1': {'link': {'mtu': 9216}}, 'swp2': {'link': {'mtu': 1500}}}
        self.assertEqual(native.routed_overlay_mtu(interfaces, ['swp2']), 1450)

    def test_smallest_underlay_controls_routed_overlay(self):
        interfaces = {'swp1': {'link': {'mtu': 9216}}, 'swp2': {'link': {'mtu': 9000}}}
        self.assertEqual(native.routed_overlay_mtu(interfaces, ['swp1', 'swp2']), 8950)
