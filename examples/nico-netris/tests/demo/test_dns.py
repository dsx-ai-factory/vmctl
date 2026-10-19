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

spec = importlib.util.spec_from_file_location('dns', Path(__file__).resolve().parents[2] / 'configure-nico-dns.py')
dns = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dns)


class DNSTests(unittest.TestCase):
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
        with self.assertRaisesRegex(RuntimeError, 'refusing an unexplained retry'):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    @patch.object(dns.subprocess, 'run')
    def test_only_site_agents_with_old_dns_are_replaced(self, run):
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
