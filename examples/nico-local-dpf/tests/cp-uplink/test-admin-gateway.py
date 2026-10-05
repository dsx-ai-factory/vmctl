# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


def load(name):
    spec = importlib.util.spec_from_file_location(name, EXAMPLE / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


GATEWAY = load('configure-admin-gateway')
PXE = load('configure-routed-pxe')


def hbn(host, vni=61325):
    return f'''vrf vpc_{vni}
 vni {vni}
 ip route 192.168.49.{host}/32 vlan175
exit-vrf
router bgp 4268060438 vrf vpc_{vni}
 address-family l2vpn evpn
  route-target import 4266030000:50100
  route-target export 4266030000:50400
 exit-address-family
exit
'''


class AdminGatewayTest(unittest.TestCase):
    def test_discovery_is_independent_of_allocated_vni_and_host_order(self):
        s = GATEWAY.combine([hbn(7, 65001), hbn(5, 65001), hbn(6, 65001)], 3)
        self.assertEqual(s['vni'], 65001)
        self.assertEqual(s['prefixes'], [f'192.168.49.{i}/32' for i in (5, 6, 7)])
        config = GATEWAY.frr_block(s)
        self.assertIn('vni 65001', config)
        self.assertIn('route-target export 4266030000:50100', config)
        self.assertIn('route-target import 4266030000:50400', config)
        self.assertIn('import vrf default', config)
        self.assertIn('import vrf svc-vrf', config)
        self.assertNotIn('permit 192.168.49.0/24', config)
        self.assertIn('VNI=65001', GATEWAY.network_files(s)['04-nico-svc-vx.netdev'])
        routes = GATEWAY.return_routes(s, '10.126.0.0/30')
        self.assertEqual(routes.count('Gateway=10.126.0.1'), 3)
        self.assertNotIn('192.168.49.0/24', routes)

    def test_incomplete_or_conflicting_inventory_fails_before_mutations(self):
        for configs in ([hbn(5)], [hbn(5), hbn(5)], [hbn(5), hbn(6, 65001)]):
            with self.assertRaises(ValueError):
                GATEWAY.combine(configs, 2)
        with self.assertRaises(ValueError):
            GATEWAY.discover(hbn(5).replace(':50400', ':50200'))

    def test_pxe_keeps_oob_and_removes_only_admin(self):
        oob = {'name': 'vm-oob', 'interface': 'oob', 'ips': ['192.168.50.201/32']}
        deployment = {'spec': {'template': {'metadata': {'annotations': {
            'k8s.v1.cni.cncf.io/networks': json.dumps([
                {'name': 'vm-admin', 'interface': 'admin'}, oob])}}}}}
        patch = PXE.attachment_patch(deployment)
        networks = patch['spec']['template']['metadata']['annotations']['k8s.v1.cni.cncf.io/networks']
        self.assertEqual(json.loads(networks), [oob])
        self.assertEqual(PXE.attachment_patch(patch), patch)

    def test_retained_config_is_idempotent_and_changes_fail_without_overwrite(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'config'
            script = GATEWAY.write_script({str(path): 'original\n'})
            for _ in range(2):
                subprocess.run(['sh', '-ec', script], check=True)
            result = subprocess.run(['sh', '-ec', GATEWAY.write_script({str(path): 'changed\n'})],
                                    text=True, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('migrate it explicitly', result.stderr)
            self.assertEqual(path.read_text(), 'original\n')

    def test_workflow_and_recreated_hbn_keep_gateway_configuration(self):
        verify = (EXAMPLE / 'run.sh').read_text()
        self.assertIn('configure-admin-gateway.py', verify)
        chart = (EXAMPLE / 'src/hbn-chart/templates/daemonset.yaml').read_text()
        self.assertIn('net.ipv4.conf.default.proxy_arp=1', chart)
        self.assertIn('configure-routed-pxe.py', (EXAMPLE / 'prepare.sh').read_text())


if __name__ == '__main__':
    unittest.main()
