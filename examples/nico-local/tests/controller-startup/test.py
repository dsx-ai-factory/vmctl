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

spec = importlib.util.spec_from_file_location('dns', Path(__file__).resolve().parents[3] / 'nico-local/configure-controller.py')
dns = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dns)


class DNSTests(unittest.TestCase):
    def setUp(self):
        session = patch.object(dns, 'configuration_session', side_effect=contextlib.nullcontext)
        session.start()
        self.addCleanup(session.stop)

    def test_runtime_dns_uses_dhcp_and_restarts_cluster_resolver_once(self):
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
                self.assertNotIn('10.0.2.3', content)
                self.assertIn('UseDNS=yes\n', content)
                self.assertIn('UseDomains=no\n', content)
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

    @patch.object(dns.Path, 'exists', autospec=True, side_effect=lambda path: path.name != 'nico-configuration-pending')
    @patch.object(dns.subprocess, 'run')
    def test_ready_controller_is_not_bootstrapped_again(self, run, exists):
        run.return_value = subprocess.CompletedProcess([], 0, '{"status":"done"}', '')
        with contextlib.redirect_stdout(io.StringIO()):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    @patch.object(dns.Path, 'exists', side_effect=[True, True, True, False, False])
    @patch.object(dns.subprocess, 'run')
    def test_missing_marker_without_failed_boot_is_not_retried(self, run, exists):
        run.return_value = subprocess.CompletedProcess([], 0, '{"status":"done"}', '')
        with patch.object(dns.time, 'monotonic', side_effect=[0, 0, 0, 301]), \
             self.assertRaisesRegex(RuntimeError, 'readiness marker.*300 seconds'):
            dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    def test_failed_boot_cannot_be_hidden_by_ready_marker(self):
        with patch.object(dns.Path, 'exists', return_value=True), \
             patch.object(dns.subprocess, 'run', return_value=subprocess.CompletedProcess(
                 [], 2, '{"status":"error"}', '')) as run:
            with self.assertRaisesRegex(RuntimeError, 'first boot did not succeed'):
                dns.resume_boot()
        self.assertEqual(run.call_count, 1)

    def test_missing_initialization_cannot_be_hidden_by_ready_marker(self):
        with patch.object(dns.Path, 'exists', return_value=False), \
             patch.object(dns.subprocess, 'run', return_value=subprocess.CompletedProcess(
                 [], 0, '{"status":"done"}', '')):
            with self.assertRaisesRegex(RuntimeError, 'initialization is incomplete'):
                dns.resume_boot()

    def test_boot_failure_prevents_workload_changes(self):
        with patch.object(dns.sys, 'argv', ['configure-controller.py', '--guest']), \
             patch.object(dns, 'resume_boot', side_effect=RuntimeError('incomplete')), \
             patch.object(dns, 'guest') as guest:
            with self.assertRaisesRegex(RuntimeError, 'incomplete'):
                dns.main()
        guest.assert_not_called()

    def test_workload_changes_follow_boot_and_precede_readiness_validation(self):
        order = []
        with patch.object(dns.sys, 'argv', ['configure-controller.py', '--guest']), \
             patch.object(dns, 'resume_boot', side_effect=lambda: order.append('boot')), \
             patch.object(dns, 'configuration_state', side_effect=lambda **kw: order.append('complete' if kw else 'pending')), \
             patch.object(dns, 'guest', side_effect=lambda: order.append('patch')), \
             patch.object(dns, 'wait_workload_rollouts', side_effect=lambda: order.append('rollouts')), \
             patch.object(dns.subprocess, 'run', side_effect=lambda *a, **k: order.append('validate')):
            dns.main()
        self.assertEqual(order, ['boot', 'pending', 'patch', 'rollouts', 'complete', 'validate'])

    def test_discovery_rollout_failure_prevents_readiness_revalidation(self):
        with patch.object(dns.sys, 'argv', ['configure-controller.py', '--guest']), \
             patch.object(dns, 'resume_boot'), patch.object(dns, 'guest'), \
             patch.object(dns, 'configuration_state'), \
             patch.object(dns, 'wait_workload_rollouts', side_effect=subprocess.TimeoutExpired([], 330)), \
             patch.object(dns.subprocess, 'run') as run:
            with self.assertRaises(subprocess.TimeoutExpired):
                dns.main()
        run.assert_not_called()

    def test_failed_patch_invalidates_ready_and_leaves_pending(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'run/lock').mkdir(parents=True)
            (root / 'var/lib/vm').mkdir(parents=True)
            ready = root / 'run/vm-nico-control-plane-ready'
            ready.touch()
            with patch.object(dns, 'Path', side_effect=lambda path: root / path.lstrip('/')), \
                 patch.object(dns.sys, 'argv', ['configure-controller.py', '--guest']), \
                 patch.object(dns, 'resume_boot'), \
                 patch.object(dns, 'guest', side_effect=RuntimeError('patch failed')):
                with self.assertRaisesRegex(RuntimeError, 'patch failed'):
                    dns.main()
            self.assertFalse(ready.exists())
            self.assertTrue((root / 'var/lib/vm/nico-configuration-pending').exists())

    def test_pending_configuration_can_reenter_and_restore_readiness(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'run/lock').mkdir(parents=True)
            state = root / 'var/lib/vm'
            state.mkdir(parents=True)
            for name in ('nico-initialized', 'nico-local-control-plane-prepared', 'nico-local-provisioned'):
                (state / name).touch()
            ready = root / 'run/vm-nico-control-plane-ready'
            ready.touch()
            def invoke(argv, **kwargs):
                if argv[0] == 'cloud-init':
                    return subprocess.CompletedProcess(argv, 0, '{"status":"done"}', '')
                self.assertEqual(argv, ['/usr/local/libexec/vm-nico-restore-ready'])
                self.assertFalse((state / 'nico-configuration-pending').exists())
                ready.touch()
                return subprocess.CompletedProcess(argv, 0, '', '')
            with patch.object(dns, 'Path', side_effect=lambda path: root / path.lstrip('/')), \
                 patch.object(dns.sys, 'argv', ['configure-controller.py', '--guest']), \
                 patch.object(dns.subprocess, 'run', side_effect=invoke), \
                 patch.object(dns, 'wait_workload_rollouts'), contextlib.redirect_stdout(io.StringIO()):
                with patch.object(dns, 'guest', side_effect=RuntimeError('patch failed')):
                    with self.assertRaisesRegex(RuntimeError, 'patch failed'):
                        dns.main()
                self.assertFalse(ready.exists())
                self.assertTrue((state / 'nico-configuration-pending').exists())
                with patch.object(dns, 'guest') as guest:
                    dns.main()
                    guest.assert_called_once()
            self.assertTrue(ready.exists())
            self.assertFalse((state / 'nico-configuration-pending').exists())

    def test_overall_deadline_limits_each_command(self):
        with patch.object(dns, 'execution_deadline', 110), \
             patch.object(dns.time, 'monotonic', return_value=100), \
             patch.object(dns.subprocess, 'run') as run:
            dns.execute(['kubectl'], timeout=330)
        self.assertEqual(run.call_args.kwargs['timeout'], 10)

    def test_expired_deadline_prevents_commands(self):
        with patch.object(dns, 'execution_deadline', 100), \
             patch.object(dns.time, 'monotonic', return_value=101), \
             patch.object(dns.subprocess, 'run') as run:
            with self.assertRaisesRegex(RuntimeError, 'one-hour deadline'):
                dns.execute(['kubectl'])
        run.assert_not_called()

    def test_recursive_dns_uses_cluster_forwarder_and_preserves_other_config(self):
        config = {'data': {'forwarders.conf': 'forward-zone:\n    name: .\n    forward-addr: 10.0.2.3\n',
                           'local_data.conf': 'unchanged'}}
        with patch.object(dns, 'kubernetes', return_value=subprocess.CompletedProcess(
                [], 0, json.dumps(config), '')) as run:
            dns.configure_recursive_dns(['kubectl'], '10.152.183.10')
        payload = json.loads(run.call_args_list[1].args[0][-1])
        self.assertEqual(payload, {'data': {'forwarders.conf':
            'forward-zone:\n    name: .\n    forward-addr: 10.152.183.10\n'}})
        self.assertIn('restart', run.call_args_list[2].args[0])
        self.assertIn('status', run.call_args_list[3].args[0])

    def test_recursive_dns_matching_forwarder_does_not_restart(self):
        config = {'data': {'forwarders.conf': 'forward-zone:\n    name: .\n    forward-addr: 10.152.183.10\n'}}
        with patch.object(dns, 'kubernetes', return_value=subprocess.CompletedProcess(
                [], 0, json.dumps(config), '')) as run:
            dns.configure_recursive_dns(['kubectl'], '10.152.183.10')
        self.assertEqual(run.call_count, 1)

    def test_initial_discovery_waits_for_microk8s_to_start(self):
        workload = {'kind': 'Deployment', 'metadata': {'name': 'nico-api', 'namespace': 'nico-system'},
                    'spec': {'template': {'spec': dns.dns_patch({})['spec']['template']['spec']}}}
        responses = [subprocess.CompletedProcess([], 1, '', 'MicroK8s is not running'),
                     subprocess.CompletedProcess([], 0, json.dumps({'items': [workload]}), ''),
                     subprocess.CompletedProcess([], 0, '{"spec":{"clusterIP":"10.152.183.10"}}', ''),
                     subprocess.CompletedProcess([], 0, '{"items":[]}', '')]
        with patch.object(dns.subprocess, 'run', side_effect=responses) as run, \
             patch.object(dns, 'configure_runtime_dns'), patch.object(dns, 'configure_recursive_dns'), patch.object(dns.time, 'sleep') as sleep, \
             contextlib.redirect_stdout(io.StringIO()):
            dns.guest()
        self.assertEqual(run.call_count, 4)
        sleep.assert_called_once_with(10)

    def test_initial_discovery_timeout_is_bounded(self):
        with patch.object(dns.subprocess, 'run', side_effect=subprocess.TimeoutExpired(['kubectl'], 45)), \
             patch.object(dns.time, 'monotonic', side_effect=[0, 601]):
            with self.assertRaisesRegex(RuntimeError, 'workload API.*10 minutes'):
                dns.guest()

    def test_transient_patch_failure_is_retried(self):
        argv = ['/snap/bin/microk8s', 'kubectl', 'patch', 'deployment/example']
        refused = subprocess.CompletedProcess(argv, 1, '', 'dial tcp: connection refused')
        success = subprocess.CompletedProcess(argv, 0, 'patched', '')
        with patch.object(dns.subprocess, 'run', side_effect=[refused, success]) as run, \
             patch.object(dns.time, 'sleep'), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(dns.kubernetes(argv).stdout, 'patched')
        self.assertEqual(run.call_count, 2)

    def test_unclassified_failure_gets_three_retries(self):
        failure = subprocess.CompletedProcess(['kubectl'], 1, '', 'bootstrap unavailable')
        success = subprocess.CompletedProcess(['kubectl'], 0, 'patched', '')
        with patch.object(dns.subprocess, 'run', side_effect=[failure] * 3 + [success]) as run, \
             patch.object(dns.time, 'sleep') as sleep, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(dns.kubernetes(['kubectl']).stdout, 'patched')
        self.assertEqual(run.call_count, 4)
        self.assertEqual(sleep.call_count, 3)

    def test_exhausted_retries_preserve_error(self):
        failure = subprocess.CompletedProcess(['kubectl'], 1, '', 'Error from server (Forbidden)')
        with patch.object(dns.subprocess, 'run', return_value=failure) as run, \
             patch.object(dns.time, 'sleep') as sleep, contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaises(RuntimeError) as caught:
                dns.kubernetes(['kubectl'])
        self.assertEqual(str(caught.exception),
                         'NICo Kubernetes command failed after 4 attempts\n'
                         '  system error: Error from server (Forbidden)')
        self.assertIsInstance(caught.exception.__cause__, subprocess.CalledProcessError)
        self.assertEqual(run.call_count, 4)
        self.assertEqual(sleep.call_count, 3)

    def test_timeouts_get_three_retries(self):
        with patch.object(dns.subprocess, 'run', side_effect=subprocess.TimeoutExpired(['kubectl'], 45)) as run, \
             patch.object(dns.time, 'sleep') as sleep, contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaisesRegex(RuntimeError, 'failed after 4 attempts'):
                dns.kubernetes(['kubectl'])
        self.assertEqual(run.call_count, 4)
        self.assertEqual(sleep.call_count, 3)

    def test_delayed_marker_does_not_restart_first_boot(self):
        with patch.object(dns.subprocess, 'run', return_value=subprocess.CompletedProcess(
                [], 0, '{"status":"done"}', '')) as run, \
             patch.object(dns.Path, 'exists', side_effect=[True, True, True, False, False, False, True]), \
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
