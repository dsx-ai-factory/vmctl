# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import ipaddress
import os
from pathlib import Path
import subprocess
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, EXAMPLE / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


FRR = load('frr', 'fabric/service-bgp.py')
BGP = load('bgp', 'configure-service-bgp.py')
POOLS = {'items': [{'metadata': {'name': name}, 'spec': {'addresses': [address]}}
                   for name, address in zip(FRR.POOL_NAMES,
                       ('192.168.49.200-192.168.49.220', '192.168.49.221-192.168.49.230'))]}


class ServiceBGPTest(unittest.TestCase):
    def test_pool_filter_exactly_covers_service_addresses(self):
        addresses = {ip for prefix in FRR.prefixes(POOLS) for ip in prefix}
        self.assertEqual(addresses, {ipaddress.IPv4Address(f'192.168.49.{n}') for n in range(200, 231)})
        config = FRR.block('10.125.0.2', POOLS)
        self.assertIn('neighbor 10.125.0.2 remote-as 64512', config)
        self.assertIn('route-map NICO-METALLB-OUT deny 10', config)
        for line in config.splitlines():
            if line.startswith('ip prefix-list'):
                self.assertTrue(line.endswith('ge 32 le 32') or line.endswith('/32'), line)

    def test_invalid_transit_diagnostic(self):
        result = subprocess.run(['python3', str(EXAMPLE / 'verify-service-bgp.py')],
                                env={**os.environ, 'NICO_LOCAL_PROVISIONING_TRANSIT_CIDR': '10.125.0.0/24'},
                                text=True, capture_output=True)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stderr, 'cannot verify service BGP\n'
                         '  system error: provisioning transit must be an IPv4 /30\n')

    def test_missing_pool_is_rejected(self):
        with self.assertRaisesRegex(ValueError, 'expected one nonempty MetalLB pool: vip-pool-internal'):
            FRR.prefixes({'items': []})

    def test_custom_transit_and_node_selection(self):
        peer, advertisement = BGP.resources('10.126.0.0/30', 'actual-node')['items']
        self.assertEqual(peer['spec']['peerAddress'], '10.126.0.1')
        self.assertEqual(peer['spec']['sourceAddress'], '10.126.0.2')
        self.assertEqual(peer['spec']['nodeSelectors'][0]['matchLabels'], {'kubernetes.io/hostname': 'actual-node'})
        self.assertEqual(advertisement['spec']['peers'], [peer['metadata']['name']])
        self.assertEqual(advertisement['spec']['aggregationLength'], 32)
        self.assertEqual(advertisement['spec']['ipAddressPools'], list(FRR.POOL_NAMES))
        with self.assertRaises(ValueError):
            BGP.resources('10.126.0.0/24', 'node')

    def test_persistence_and_peer_regeneration(self):
        original = (EXAMPLE / 'fabric/frr.conf').read_text()
        block = FRR.block('10.125.0.2', POOLS)
        merged = FRR.merge(original, block)
        self.assertEqual(FRR.merge(merged, block), merged)
        with self.assertRaisesRegex(ValueError, 'plan migration'):
            FRR.merge(merged, FRR.block('10.126.0.2', POOLS))
        # Boot peer regeneration must not inject DPU peers into the extra AF block.
        result = subprocess.run(['awk', '-v', 'count=3', '-f', str(EXAMPLE / 'fabric/peers.awk')],
                                input=merged, text=True, capture_output=True, check=True).stdout
        self.assertEqual(result.count('neighbor dpu3 interface peer-group DPUS'), 1)
        self.assertTrue(result.endswith(block))


if __name__ == '__main__':
    unittest.main()
