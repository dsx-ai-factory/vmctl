#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
import subprocess
from unittest.mock import patch
import contextlib
import io
import json
import tempfile

spec = importlib.util.spec_from_file_location('dns', Path(__file__).resolve().parents[2] / 'configure-nico-dns.py')
dns = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dns)


class DNSTests(unittest.TestCase):
    def test_runtime_dns_persists_proxy_and_restarts_cluster_resolver_once(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runtime = root / 'run/systemd/network/10-netplan-runtime.network'
            runtime.parent.mkdir(parents=True)
            runtime.touch()
            links = [{'ifname': 'enp0s8', 'address': '52:54:00:12:34:56',
                      'addr_info': [{'local': '10.0.2.15'}]}]
            def invoke(argv, **kwargs):
                return subprocess.CompletedProcess(argv, 0, json.dumps(links) if argv[0] == 'ip' else '', '')
            with patch.object(dns, 'Path', side_effect=lambda p: root / p.lstrip('/')), \
                 patch.object(dns.subprocess, 'run', side_effect=invoke) as run:
                dns.configure_runtime_dns()
                commands = [call.args[0] for call in run.call_args_list]
                self.assertIn(['networkctl', 'reconfigure', 'enp0s8'], commands)
                self.assertTrue(any('deployment/coredns' in command for command in commands))
                content = (root / 'etc/systemd/network/10-netplan-runtime.network.d/50-nico-dns.conf').read_text()
                self.assertIn('DNS=10.0.2.3\n', content)
                self.assertIn('UseDNS=no\n', content)
                run.reset_mock()
                dns.configure_runtime_dns()
                self.assertEqual([call.args[0] for call in run.call_args_list], [['ip', '-j', 'address']])

    def test_runtime_dns_requires_both_egress_mac_and_address(self):
        link = {'ifname': 'enp0s8', 'address': '52:54:00:12:34:56',
                'addr_info': [{'local': '10.0.2.15'}]}
        self.assertEqual(dns.runtime_dns_link([link]), 'enp0s8')
        self.assertIsNone(dns.runtime_dns_link([{**link, 'address': '02:00:00:00:00:01'}]))
        self.assertIsNone(dns.runtime_dns_link([{**link, 'addr_info': [{'local': '192.168.50.250'}]}]))
        with self.assertRaisesRegex(RuntimeError, 'Multiple interfaces'):
            dns.runtime_dns_link([link, {**link, 'ifname': 'other'}])

    def test_cached_dpf_image_does_not_require_registry_refresh(self):
        spec = {'containers': [
            {'name': 'api', 'image': 'registry/api:v1', 'imagePullPolicy': 'Always'},
            {'name': 'uncached', 'image': 'registry/missing:v1', 'imagePullPolicy': 'Always'},
            {'name': 'offline', 'image': 'registry/offline:v1', 'imagePullPolicy': 'Never'}]}
        self.assertEqual(dns.cached_dpf_containers(spec, {'registry/api:v1', 'registry/offline:v1'}),
                         [{'name': 'api', 'imagePullPolicy': 'IfNotPresent'}])
        self.assertEqual(spec['containers'][0]['imagePullPolicy'], 'Always')
        spec['containers'][0]['imagePullPolicy'] = 'IfNotPresent'
        self.assertEqual(dns.cached_dpf_containers(spec, {'registry/api:v1'}), [])

    def test_temporal_readiness_client_is_included(self):
        self.assertTrue(dns.needs_dns_configuration('temporal', 'temporal-admintools'))
        self.assertFalse(dns.needs_dns_configuration('kube-system', 'coredns'))

    def test_qualified_service_names_are_tried_before_host_searches(self):
        before = {'dnsConfig': {'options': [{'name': 'ndots', 'value': '5'}, {'name': 'timeout', 'value': '2'}],
                                'searches': ['lp.local']}}
        after = dns.dns_patch(before)['spec']['template']['spec']['dnsConfig']
        options = {item['name']: item['value'] for item in after['options']}
        name = 'temporal-frontend.temporal.svc.cluster.local'
        self.assertGreaterEqual(name.count('.'), int(options['ndots']))
        self.assertLess('temporal-frontend.temporal'.count('.'), int(options['ndots']))
        self.assertEqual(options['timeout'], '2')
        self.assertNotIn('lp.local', after['searches'])
        self.assertEqual(after['nameservers'], ['10.152.183.10'])
        self.assertEqual(before['dnsConfig']['options'][0]['value'], '5')

    @patch.object(dns.Path, 'exists', return_value=True)
    @patch.object(dns.subprocess, 'run')
    def test_ready_controller_is_not_bootstrapped_again(self, run, exists):
        run.return_value = subprocess.CompletedProcess([], 0, '{"status":"done"}', '')
        with contextlib.redirect_stdout(io.StringIO()):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    @patch.object(dns.Path, 'exists', return_value=False)
    @patch.object(dns.subprocess, 'run')
    def test_missing_marker_without_failed_boot_is_not_retried(self, run, exists):
        run.return_value = subprocess.CompletedProcess([], 0, '{"status":"done"}', '')
        with patch.object(dns.time, 'monotonic', side_effect=[0, 0, 0, 301]), \
             self.assertRaisesRegex(RuntimeError, 'readiness marker.*300 seconds'):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    def test_transient_patch_failure_is_retried(self):
        argv = ['/snap/bin/microk8s', 'kubectl', 'patch', 'deployment/example']
        refused = subprocess.CompletedProcess(argv, 1, '', 'dial tcp: connection refused')
        success = subprocess.CompletedProcess(argv, 0, 'patched', '')
        with patch.object(dns.subprocess, 'run', side_effect=[refused, success]) as run, \
             patch.object(dns.time, 'sleep'), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(dns.kubernetes(argv).stdout, 'patched')
        self.assertEqual(run.call_count, 2)

    def test_permanent_patch_failure_is_not_retried(self):
        failure = subprocess.CompletedProcess(['kubectl'], 1, '', 'Error from server (Forbidden)')
        with patch.object(dns.subprocess, 'run', return_value=failure) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                dns.kubernetes(['kubectl'])
        self.assertEqual(run.call_count, 1)

    def test_transient_api_failure_has_a_deadline(self):
        failure = subprocess.CompletedProcess(['kubectl'], 1, '', 'connection refused')
        with patch.object(dns.subprocess, 'run', return_value=failure), \
             patch.object(dns.time, 'monotonic', side_effect=[0, 181]):
            with self.assertRaisesRegex(RuntimeError, 'Kubernetes API.*180 seconds'):
                dns.kubernetes(['kubectl'])

    def test_delayed_marker_does_not_restart_first_boot(self):
        with patch.object(dns.subprocess, 'run', return_value=subprocess.CompletedProcess(
                [], 0, '{"status":"done"}', '')) as run, \
             patch.object(dns.Path, 'exists', side_effect=[False, False, True]), \
             patch.object(dns.time, 'sleep'), contextlib.redirect_stdout(io.StringIO()):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    @patch.object(dns, 'configure_runtime_dns')
    @patch.object(dns.subprocess, 'run')
    def test_only_site_agents_with_old_dns_are_replaced(self, run, runtime_dns):
        owner = [{'kind': 'StatefulSet', 'name': 'nico-rest-site-agent'}]
        desired = dns.dns_patch({}, 'nico-rest')['spec']['template']['spec']
        pods = [
            {'metadata': {'name': 'old', 'ownerReferences': owner}, 'spec': {}},
            {'metadata': {'name': 'new', 'ownerReferences': owner}, 'spec': desired},
            {'metadata': {'name': 'unrelated', 'ownerReferences': []}, 'spec': {}},
        ]
        def invoke(argv, **kwargs):
            if 'deployments,statefulsets' in argv:
                data = {'items': [{'kind': 'Deployment', 'metadata': {'name': 'nico-api', 'namespace': 'nico-system'},
                                   'spec': {'template': {'spec': {}}}}]}
            elif 'service' in argv:
                data = {'spec': {'clusterIP': '10.152.183.10'}}
            elif 'pods' in argv:
                data = {'items': pods}
            else:
                data = {}
            return subprocess.CompletedProcess(argv, 0, json.dumps(data), '')
        run.side_effect = invoke
        dns.guest()
        deleted = [call.args[0] for call in run.call_args_list if 'delete' in call.args[0]]
        self.assertEqual(len(deleted), 1)
        self.assertIn('old', deleted[0])

    def test_full_repo_health_check_has_time_to_complete(self):
        spec = {'containers': [{'name': 'repo-server', 'image': 'pinned',
                'livenessProbe': {'httpGet': {'path': '/healthz?full=true', 'port': 'metrics'},
                                  'timeoutSeconds': 1, 'failureThreshold': 3}}]}
        after = dns.workload_patch(spec, 'dpf-operator-system',
                                   'argo-cd-argocd-repo-server')['spec']['template']['spec']
        probe = after['containers'][0]['livenessProbe']
        self.assertGreater(probe['timeoutSeconds'], 4)
        self.assertEqual(probe['httpGet']['path'], '/healthz?full=true')
        self.assertEqual(probe['failureThreshold'], 3)
        self.assertEqual(spec['containers'][0]['livenessProbe']['timeoutSeconds'], 1)
        self.assertEqual(dns.workload_patch(after, 'dpf-operator-system',
                         'argo-cd-argocd-repo-server')['spec']['template']['spec'], after)
        spec['containers'][0]['livenessProbe']['timeoutSeconds'] = 30
        self.assertEqual(dns.workload_patch(spec, 'dpf-operator-system',
                         'argo-cd-argocd-repo-server')['spec']['template']['spec']
                         ['containers'][0]['livenessProbe']['timeoutSeconds'], 30)
        self.assertNotIn('containers', dns.workload_patch(spec, 'nico-system',
                         'nico-api')['spec']['template']['spec'])

    def test_patch_is_idempotent(self):
        once = dns.dns_patch({})['spec']['template']['spec']
        self.assertEqual(dns.dns_patch(once)['spec']['template']['spec'], once)


if __name__ == '__main__':
    unittest.main()
