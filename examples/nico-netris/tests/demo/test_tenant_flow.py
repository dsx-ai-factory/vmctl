# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import base64
import shlex
import copy
import errno
import importlib.util
import json
import subprocess
import tempfile
from types import SimpleNamespace
from pathlib import Path
import unittest
from unittest.mock import patch, Mock

ROOT = Path(__file__).resolve().parents[2]
def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module
flow = load('flow', ROOT / 'tenant-flow.py')
isolation = load('isolation', ROOT / 'tests/tenant-nfs/isolation.py')


def plan():
    return {'netrisSiteName': 'lab', 'templateName': 'storage', 'netrisAdminId': 1,
        'tor2Asn': 4200000312, 'nicoRtAsn': 4266030000, 'tor2Address': '192.168.50.4',
        'storageServerName': 'storage', 'storageAddress': '198.18.250.10', 'nfsExport': '/srv/nfs/vpc',
        'tenants': [{'name': f'tenant-{n}', 'siteId': 'site', 'tenantId': f'tenant-{n}',
            'machineId': f'machine-{n}', 'operatingSystemId': 'os', 'providerIpBlockId': 'provider',
            'hostVm': f'host-{n}', 'prefixLength': 29} for n in (1, 2)]}


class Lab:
    def __init__(self):
        self.calls = []
        self.clusters = []
        self.resources = {}
        self.bad_vni = False
        self.allocated = False
        self.reject_empty = False

    def netris(self, method, path, body=None):
        self.calls.append(('netris', method, path, copy.deepcopy(body)))
        if path == '/api/v2/sites':return [{'id': 1, 'name': 'lab'}]
        if path == '/api/v2/server-cluster-template':
            return [{'id': 2, 'name': 'storage', 'vnets': [{'type': 'l2vpn', 'serverNics': ['eth1']}]}]
        if path.startswith('/api/v2/hw'):
            server = {'id': 8, 'name': 'storage', 'type': 'server', 'site': {'id': 1},
                      'tenant': {'id': 1}, 'links': [{'local': {'name': 'eth1'}, 'remote': {'id': 12}}]}
            return [server] if path == '/api/v2/hw' else server
        if path == '/api/v2/server-cluster':
            if method == 'POST':
                if self.reject_empty:raise RuntimeError('Empty cluster rejected by controller')
                self.clusters.append(dict(copy.deepcopy(body), id=len(self.clusters)+1,
                                          vpc={'id': len(self.clusters)+3}))
            return copy.deepcopy(self.clusters)
        if path.startswith('/api/v2/server-cluster/'):
            item = self.clusters[int(path.rsplit('/', 1)[1])-1]
            if method == 'PUT':item.update(copy.deepcopy(body))
            return copy.deepcopy(item)
        if path.startswith('/api/v2/vpc/'):
            identity = int(path.rsplit('/', 1)[1]);return {'id': identity, 'vni': identity+10}
        raise AssertionError((method, path, body))

    def nico(self, method, path, body=None):
        self.calls.append(('nico', method, path, copy.deepcopy(body)))
        if path == '/vpc?pageSize=100':return []
        if path.startswith('/instance?'):return [{'id': 'existing'}] if self.allocated else []
        if path.startswith('/machine/'):return {'status': 'Ready', 'siteId': 'site'}
        if path == '/operating-system/os':return {'status': 'Ready'}
        if method == 'POST':
            identity = str(len(self.resources)+1)
            result = dict(body, id=identity, status='Ready')
            if path == '/vpc' and self.bad_vni:result['vni'] = 999
            if path == '/allocation':
                result['allocationConstraints'] = [{'derivedResourceId': 'block'}]
                self.resources['/ipblock/block'] = {'status': 'Ready'}
            if path == '/vpc-prefix':result['prefix'] = '10.123.0.0/29'
            self.resources[path+'/'+identity] = result
            return copy.deepcopy(result)
        return copy.deepcopy(self.resources[path])

    def sync(self, plan, networks):self.calls.append(('ssh', copy.deepcopy(networks)))
    def qualify(self, plan, networks):self.calls.append(('qualify', copy.deepcopy(networks)))
    def run(self):
        return flow.execute(plan(), self.netris, self.nico, self.sync, self.qualify, report=lambda _: None)


class FlowTests(unittest.TestCase):
    def test_vni_pool_preparation_uses_verified_netris_vnis_before_nico_creation(self):
        lab = Lab()
        prepared = []
        def prepare(vni):
            prepared.append(vni)
            lab.calls.append(('prepare-vni', vni))
        flow.execute(plan(), lab.netris, lab.nico, lab.sync, lab.qualify,
                     prepare_vni=prepare, report=lambda _: None)
        self.assertEqual(prepared, [13, 14])
        for vni in prepared:
            before = lab.calls.index(('prepare-vni', vni))
            created = next(i for i, c in enumerate(lab.calls)
                           if c[:3] == ('nico', 'POST', '/vpc') and c[3]['vni'] == vni)
            self.assertLess(before, created)

    def test_vni_pool_failure_stops_nico_creation(self):
        lab = Lab()
        with self.assertRaisesRegex(RuntimeError, 'pool unavailable'):
            flow.execute(plan(), lab.netris, lab.nico, lab.sync, lab.qualify,
                         prepare_vni=Mock(side_effect=RuntimeError('pool unavailable')))
        self.assertFalse(any(c[:3] == ('nico', 'POST', '/vpc') for c in lab.calls))

    def test_empty_first_storage_last_with_matched_vnis(self):
        lab = Lab(); networks = lab.run()
        writes = [c for c in lab.calls if len(c)==4 and c[1] in ('POST','PUT')]
        self.assertEqual([c[:3] for c in writes[:2]],
            [('netris','POST','/api/v2/server-cluster')]*2)
        self.assertTrue(all(c[3]['servers']==[] and c[3]['vpc']['id']==0 for c in writes[:2]))
        self.assertFalse(any(c[:3]==('netris','POST','/api/v2/vpc') for c in writes))
        self.assertEqual([c[3]['vni'] for c in writes if c[:3]==('nico','POST','/vpc')], [13,14])
        ssh = next(i for i,c in enumerate(lab.calls) if c[0]=='ssh')
        instances = [i for i,c in enumerate(lab.calls) if c[:3]==('nico','POST','/instance')]
        attach = next(i for i,c in enumerate(lab.calls) if c[:3]==('netris','PUT','/api/v2/server-cluster/1'))
        self.assertLess(ssh,min(instances));self.assertLess(max(instances),attach)
        self.assertEqual(lab.clusters[0]['servers'], [{'id':8,'name':'storage','shared':False}])
        self.assertEqual(lab.clusters[1]['servers'], [])
        self.assertEqual(lab.calls[-1][0], 'qualify')
        for i,c in enumerate(c for c in writes if c[:3]==('nico','POST','/instance')):
            self.assertEqual(c[3]['vpcId'], networks[i]['nicoVpc'])
            self.assertEqual(c[3]['interfaces'][0]['vpcPrefixId'], networks[i]['prefix'])

    def test_empty_cluster_rejection_stops_without_standalone_fallback(self):
        lab=Lab();lab.reject_empty=True
        with self.assertRaisesRegex(RuntimeError,'Empty cluster'):lab.run()
        self.assertFalse(any(c[0]=='nico' and c[1]=='POST' for c in lab.calls))

    def test_vni_mismatch_prevents_ssh_hosts_and_storage(self):
        lab=Lab();lab.bad_vni=True
        with self.assertRaisesRegex(RuntimeError,'VNI differs'):lab.run()
        self.assertFalse(any(c[0] in ('ssh','qualify') or c[:3]==('nico','POST','/instance') for c in lab.calls))
        self.assertTrue(all(c['servers']==[] for c in lab.clusters))

    def test_failed_ssh_prevents_provision_and_storage(self):
        lab=Lab()
        def failed(*_):raise RuntimeError('Agent policy missing')
        lab.sync=failed
        with self.assertRaisesRegex(RuntimeError,'Agent policy missing'):lab.run()
        self.assertFalse(any(c[:3]==('nico','POST','/instance') for c in lab.calls))
        self.assertTrue(all(c['servers']==[] for c in lab.clusters))

    def test_allocated_host_is_not_replaced(self):
        lab=Lab();lab.allocated=True
        with self.assertRaisesRegex(RuntimeError,'already allocated'):lab.run()
        self.assertFalse(any(len(c)==4 and c[1] in ('POST','PUT','DELETE') for c in lab.calls))

    def test_ready_failure_is_terminal(self):
        with self.assertRaisesRegex(RuntimeError,'/instance/bad entered Error'):
            flow.wait_ready(lambda *_:{'status':'Error'},'/instance/bad')

    def test_route_targets_stay_separate_and_use_vpc_id_for_vrf(self):
        first=flow.snippet(4200000312,4266030000,3,13)
        second=flow.snippet(4200000312,4266030000,4,14)
        self.assertIn('vrf Vrf_3',first)
        self.assertIn('route-target import evpn 4266030000:13',first)
        self.assertIn('route-target export evpn 4266030000:13',first)
        self.assertNotIn('4266030000:13',second)
        with self.assertRaisesRegex(ValueError,'Invalid VNI'):
            flow.snippet(4200000312,4266030000,3,'3\nend')


class PolicyTests(unittest.TestCase):
    networks = [{'netrisVpc': 3, 'vni': 13}, {'netrisVpc': 4, 'vni': 14}]

    def config(self):
        return ('router bgp 4200000312\n' + ''.join(
            f'   vrf Vrf_{n["netrisVpc"]}\n'
            f'      route-target import evpn 4266030000:{n["vni"]}\n'
            f'      route-target export evpn 4266030000:{n["vni"]}\n'
            '   !\n' for n in self.networks) + '!\n')

    def test_correct_rules_in_both_vrfs(self):
        self.assertTrue(flow.policy_applied(self.config(), plan(), self.networks))

    def test_wrong_asn_vrf_and_vni_prefix_do_not_count(self):
        for config in (self.config().replace('4200000312', '4200000999'),
                       self.config().replace('Vrf_4', 'Vrf_9'),
                       self.config().replace(':13', ':130')):
            with self.subTest(config=config):
                self.assertFalse(flow.policy_applied(config, plan(), self.networks))

    def test_importing_other_tenant_is_terminal(self):
        config = self.config().replace('   vrf Vrf_3\n',
            '   vrf Vrf_3\n      route-target import evpn 4266030000:14\n')
        with self.assertRaisesRegex(RuntimeError,'imports the other tenant'):
            flow.policy_applied(config, plan(), self.networks)

    @patch.object(flow.subprocess, 'run')
    def test_ssh_delivery_then_agent_readback(self, run):
        run.side_effect = [subprocess.CompletedProcess([], 0, '', '')]*2 + [
            subprocess.CompletedProcess([], 0, self.config(), '')]
        flow.sync_policy('controller', plan(), self.networks)
        calls = run.call_args_list
        self.assertEqual(len(calls), 3)
        first = calls[0].args[0]
        self.assertIn('StrictHostKeyChecking=yes', first)
        self.assertIn('60-nico-vpc-3.pending', first[-1])
        self.assertIn('60-nico-vpc-3.conf', first[-1])
        self.assertNotIn('\n', first[-1], 'EOS parses SSH newlines as separate CLI commands')
        self.assertIn('base64 -d', first[-1])
        shell = shlex.split(first[-1])[-1]
        encoded = shlex.split(shell.split('printf %s ', 1)[1])[0]
        self.assertEqual(base64.b64decode(encoded).decode(), flow.snippet(4200000312, 4266030000, 3, 13))
        self.assertEqual(calls[-1].args[0][-1], 'show running-config section router bgp')

    @patch.object(flow.subprocess, 'run', return_value=subprocess.CompletedProcess([], 1, '', 'private output'))
    def test_failed_ssh_does_not_claim_application(self, run):
        with self.assertRaisesRegex(RuntimeError,'ToR2 SSH failed') as caught:
            flow.sync_policy('controller', plan(), self.networks)
        self.assertNotIn('private output', str(caught.exception))
        self.assertEqual(run.call_count, 1)


class EntryPointTests(unittest.TestCase):
    def test_adapter_checks_positive_negative_positive(self):
        demo = Mock()
        networks = [{'cidr':'10.123.0.0/29'},{'cidr':'10.123.0.8/29'}]
        def execute(p, netris, nico, sync, qualify):
            qualify(p, networks)
        with tempfile.TemporaryDirectory() as directory:
            path=Path(directory)/'plan.json';path.write_text(json.dumps(plan()))
            args=SimpleNamespace(tenant_flow=str(path),netris_vm='controller',nico_api='api',nico_keycloak='auth')
            with patch.object(flow,'execute',side_effect=execute):
                flow.run(demo,args)
        demo.verify_client.assert_called_once()
        calls=demo.command.call_args_list
        self.assertEqual([c.args[0][2] for c in calls],['host-1','host-2','host-1'])
        self.assertEqual([c.args[0][c.args[0].index('--expect')+1] for c in calls],['allow','deny','allow'])
        self.assertEqual([c.args[0][-1] for c in calls],['600','0','0'])

    def test_failed_provisioning_does_not_attach_storage(self):
        lab=Lab()
        def ready(request,path):
            if path.startswith('/instance/'):
                raise RuntimeError('Host installation failed')
            return flow.wait_ready(request,path)
        with self.assertRaisesRegex(RuntimeError,'Host installation failed'):
            flow.execute(plan(),lab.netris,lab.nico,lab.sync,lab.qualify,ready=ready,report=lambda _:None)
        self.assertTrue(all(c['servers']==[] for c in lab.clusters))
        self.assertFalse(any(c[0]=='qualify' for c in lab.calls))

    def test_invalid_plan_is_rejected_before_api_calls(self):
        for p in ([],dict(plan(),tenants=[None,None]),dict(plan(),tor2Address='bad')):
            with self.subTest(plan=p):
                lab=Lab()
                with self.assertRaises(ValueError):
                    flow.execute(p,lab.netris,lab.nico,lab.sync,lab.qualify)
                self.assertEqual(lab.calls,[])


class IsolationTests(unittest.TestCase):
    @patch.object(isolation.socket,'create_connection')
    def test_open_tcp_fails_isolation_even_if_mount_would_be_denied(self, connect):
        with self.assertRaisesRegex(RuntimeError,'can reach storage TCP'):
            isolation.check_tcp('198.18.250.10','10.123.0.9','deny')

    @patch.object(isolation.socket,'create_connection',side_effect=TimeoutError())
    def test_timeout_is_negative_only_for_isolated_tenant(self, connect):
        isolation.check_tcp('198.18.250.10','10.123.0.9','deny')
        with self.assertRaisesRegex(RuntimeError,'without proving'):
            isolation.check_tcp('198.18.250.10','10.123.0.1','allow')

    @patch.object(isolation.socket,'create_connection',side_effect=ConnectionRefusedError(errno.ECONNREFUSED,'refused'))
    def test_stopped_nfs_service_does_not_prove_isolation(self, connect):
        with self.assertRaisesRegex(RuntimeError,'without proving'):
            isolation.check_tcp('198.18.250.10','10.123.0.9','deny')

    @patch.object(isolation.subprocess,'check_output',return_value='[{"prefsrc":"192.168.49.5","gateway":"192.168.49.1"}]')
    def test_admin_route_is_rejected(self, output):
        with self.assertRaisesRegex(RuntimeError,'assigned tenant prefix'):
            isolation.tenant_route('198.18.250.10','10.123.0.8/29')


if __name__=='__main__':unittest.main()

class ArmPolicyFlowTests(unittest.TestCase):
    networks = [{'netrisVpc': 3, 'vni': 13}, {'netrisVpc': 4, 'vni': 14}]
    def config(self):
        return ''.join(f"router bgp 4200000312 vrf Vrf_{n['netrisVpc']}\n address-family l2vpn evpn\n  route-target import 4266030000:{n['vni']}\n  route-target export 4266030000:{n['vni']}\n exit-address-family\nexit\n" for n in self.networks)
    def arm_plan(self):
        p=plan();p['tor2Platform']='nvue';return p
    def test_native_vrf_route_target_readback(self):
        self.assertTrue(flow.policy_applied(self.config(),self.arm_plan(),self.networks))
        self.assertFalse(flow.policy_applied(self.config().replace('Vrf_4','Vrf_9'),self.arm_plan(),self.networks))
    def test_cross_tenant_import_is_rejected(self):
        config=self.config().replace('  route-target import 4266030000:13','  route-target import 4266030000:13\n  route-target import 4266030000:14')
        with self.assertRaisesRegex(RuntimeError,'another tenant'):
            flow.policy_applied(config,self.arm_plan(),self.networks)
    @patch.object(flow.subprocess,'run')
    def test_native_snippets_are_delivered_as_yaml_then_verified(self,run):
        run.side_effect=[subprocess.CompletedProcess([],0,'','')]*2+[subprocess.CompletedProcess([],0,self.config(),'')]
        flow.sync_policy('controller',self.arm_plan(),self.networks)
        first=run.call_args_list[0].args[0]
        self.assertIn('vm@192.168.50.4',first)
        self.assertIn('/opt/netris/etc/nvue/60-nico-vpc-3.yaml',first[-1])
        self.assertEqual(run.call_args_list[-1].args[0][-1],"sudo vtysh -c 'show running-config'")
