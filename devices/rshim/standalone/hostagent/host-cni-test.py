#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location('host_cni', pathlib.Path(__file__).with_name('host-cni.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class PrimaryNetworkTest(unittest.TestCase):
    def test_existing_ip_allocations_remain_in_the_same_network(self):
        # The stock Multus chart's default-cni-network caused live duplicate
        # addresses by allocating independently from Flannel's existing cbr0.
        primary = {'name': 'cbr0', 'cniVersion': '0.3.1', 'plugins': [
            {'type': 'flannel', 'delegate': {'hairpinMode': True, 'isDefaultGateway': True}},
            {'type': 'portmap', 'capabilities': {'portMappings': True}},
        ]}
        delegate = module.multus_config(primary)['delegates'][0]
        self.assertEqual(delegate, primary)
        self.assertEqual(delegate['name'], 'cbr0')

    def test_missing_primary_network_identity_is_rejected(self):
        with self.assertRaisesRegex(ValueError, 'existing network name'):
            module.multus_config({'plugins': [{'type': 'flannel'}]})


if __name__ == '__main__':
    unittest.main()
