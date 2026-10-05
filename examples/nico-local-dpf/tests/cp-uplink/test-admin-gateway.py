# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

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

    def test_gateway_rebuilds_frr_after_networkd_reconfiguration(self):
        calls = []
        def run(command, **kwargs):
            calls.append(command)
            output = ''
            if 'pods' in command:
                output = json.dumps({'items': [{'metadata': {'name': name},
                    'spec': {'containers': [{'name': 'doca-hbn'}]}}
                    for name in ('hbn1', 'hbn2')]})
            elif 'show running-config' in command:
                output = hbn(5 if 'hbn1' in command else 6)
            return subprocess.CompletedProcess(command, 0, output, '')
        with patch.dict(GATEWAY.os.environ, {'NICO_LOCAL_HOST_COUNT': '2'}), \
                patch.object(GATEWAY.subprocess, 'run', side_effect=run):
            self.assertEqual(GATEWAY.main(), 0)
        tor = next(c[-1] for c in calls if 'nico-local-dpf-tor' in c)
        self.assertGreater(tor.index('systemctl restart frr'),
                           tor.index('networkctl reconfigure "$interface"'))
        self.assertLess(tor.index('vtysh -C'), tor.index('systemctl restart frr'))

    def test_pxe_keeps_oob_and_removes_only_admin(self):
        oob = {'name': 'vm-oob', 'interface': 'oob', 'ips': ['192.168.50.201/32']}
        deployment = {'spec': {'template': {'metadata': {'annotations': {
            'k8s.v1.cni.cncf.io/networks': json.dumps([
                {'name': 'vm-admin', 'interface': 'admin'}, oob])}}}}}
        patch = PXE.attachment_patch(deployment)
        networks = patch['spec']['template']['metadata']['annotations']['k8s.v1.cni.cncf.io/networks']
        self.assertEqual(json.loads(networks), [oob])
        self.assertEqual(PXE.attachment_patch(patch), patch)

    def test_existing_routed_attachment_does_not_restart_pod_for_formatting(self):
        raw = '[{"name":"vm-oob"},{"name":"vm-fabric"}]'
        deployment = {'spec': {'template': {'metadata': {'annotations': {
            'k8s.v1.cni.cncf.io/networks': raw}}}}}
        self.assertEqual(PXE.attachment_patch(deployment), deployment)

    def test_routed_services_update_both_pxe_and_api(self):
        networks = [{'name': 'vm-admin'}, {'name': 'vm-oob'}, {'name': 'vm-fabric'}]
        deployment = {'spec': {'template': {'metadata': {'annotations': {
            'k8s.v1.cni.cncf.io/networks': json.dumps(networks)}}}}}
        calls = []
        def run(command, **kwargs):
            calls.append(command)
            return subprocess.CompletedProcess(command, 0, json.dumps(deployment), '')
        with patch.object(PXE.subprocess, 'run', side_effect=run):
            self.assertEqual(PXE.main(), 0)
        for name in ('nico-pxe', 'nico-api'):
            mutations = [c for c in calls if 'patch' in c and 'deployment/' + name in c]
            self.assertEqual(len(mutations), 1)
            result = json.loads(mutations[0][-1])
            attachments = json.loads(result['spec']['template']['metadata']['annotations'][
                'k8s.v1.cni.cncf.io/networks'])
            self.assertEqual(attachments, networks[1:])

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

    def test_service_pool_is_separate_from_admin_and_oob(self):
        import yaml
        stack = yaml.safe_load((EXAMPLE / 'vm.yaml').read_text())
        import ipaddress
        env = {k: v['value'] for k, v in stack['vms']['nico-local-dpf-nico']['env'].items() if 'value' in v}
        admin = ipaddress.ip_network(env['NICO_SITE_ADMIN_PREFIX'])
        oob = ipaddress.ip_network(env['NICO_SITE_BMC_PREFIX'])
        for name, value in env.items():
            if name.startswith('NICO_SITE_') and ('VIP' in name or 'METALLB_' in name):
                for address in value.replace('-', ',').split(','):
                    ip = ipaddress.ip_address(address)
                    self.assertNotIn(ip, admin)
                    self.assertNotIn(ip, oob)
        self.assertEqual(env['NICO_SITE_PXE_VIP'], '192.168.51.201')
        image = (EXAMPLE / 'dpu/Image.pkr.hcl').read_text()
        self.assertIn('Destination=192.168.51.0/24\n      Gateway=192.168.50.250', image)

    def test_workflow_and_recreated_hbn_keep_gateway_configuration(self):
        verify = (EXAMPLE / 'run.sh').read_text()
        self.assertIn('configure-admin-gateway.py', verify)
        chart = (EXAMPLE / 'src/hbn-chart/templates/daemonset.yaml').read_text()
        self.assertNotIn('proxy_arp=1', chart)
        self.assertIn('configure-routed-pxe.py', (EXAMPLE / 'prepare.sh').read_text())


if __name__ == '__main__':
    unittest.main()
