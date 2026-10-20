#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import contextlib
import importlib.util
import io
from pathlib import Path
import subprocess
import unittest
from types import SimpleNamespace
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('demo', Path(__file__).resolve().parents[2] / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


class RegistrationTests(unittest.TestCase):
    def exercise(self, existing, sites=None):
        calls = []
        def request(api, keycloak, method, path, payload=None):
            calls.append((method, path, payload))
            if path.startswith('/site?'):
                return [{'id': 'site'}] if sites is None else sites
            if method == 'GET':
                return existing
            return payload
        with patch.object(demo, 'nico_request', side_effect=request):
            demo.register_nico_machines(SimpleNamespace(nico_api='api', nico_keycloak='kc'))
        return [body for method, path, body in calls if method == 'POST']

    def test_missing_inventory_registers_both_dpf_hosts(self):
        created = self.exercise([])
        self.assertEqual([x['bmcMacAddress'] for x in created],
                         ['02:00:00:01:00:04', '02:00:00:02:00:04'])
        self.assertEqual([x['fallbackDPUSerialNumbers'] for x in created],
                         [['MT020000010003'], ['MT020000020003']])
        self.assertTrue(all(x['isDpfEnabled'] for x in created))
        self.assertEqual(self.exercise(created), [])

    def test_conflicting_ownership_is_rejected(self):
        existing = self.exercise([])
        for field, value in [('siteId', 'other'), ('isDpfEnabled', False),
                             ('chassisSerialNumber', 'other')]:
            with self.subTest(field=field):
                altered = [dict(x) for x in existing]
                altered[0][field] = value
                with self.assertRaisesRegex(RuntimeError, 'conflicts with the demo topology'):
                    self.exercise(altered)

    def test_ambiguous_site_is_rejected(self):
        with self.assertRaisesRegex(RuntimeError, 'exactly one demo site'):
            self.exercise([], [{'id': 'a'}, {'id': 'b'}])


class RunnerTests(unittest.TestCase):
    def test_checks_both_even_when_first_fails(self):
        called = []
        def failed():
            raise RuntimeError('unavailable')
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            status = demo.run([('nico', failed), ('netris', lambda: called.append('netris'))])
        self.assertEqual(status, 1)
        self.assertEqual(called, ['netris'])

    def test_healthy_apis_do_not_claim_working_demo(self):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(demo.run([('nico', lambda: 'ok'), ('netris', lambda: 'ok')]), 2)

    def test_oob_probe_checks_all_switches_and_nico_both_directions(self):
        with patch.object(demo, 'command') as command:
            demo.verify_oob()
        destinations = [call.args[0][-1] for call in command.call_args_list]
        self.assertEqual(destinations, ['192.168.50.3', '192.168.50.4',
                                        '192.168.50.250', '192.168.50.2'])
        self.assertIn('nico-vm-oob', command.call_args.args[0])

    def test_oob_failure_stops_connectivity_check(self):
        with patch.object(demo, 'command', side_effect=RuntimeError('no path')):
            with self.assertRaisesRegex(RuntimeError, 'no path'):
                demo.verify_oob()

    @patch.object(demo, 'netris_request')
    def test_netris_creation_failure_is_not_hidden(self, request):
        request.side_effect = [[], RuntimeError('HTTP 403')]
        with self.assertRaisesRegex(RuntimeError, 'HTTP 403'):
            demo.create_netris_site('controller')
        self.assertEqual(request.call_args.args[1:3], ('POST', '/api/v2/sites'))

    @patch.object(demo, 'verify_client')
    @patch.object(demo, 'command')
    def test_partial_startup_failure_cleans_stack(self, command, verify):
        def invoke(argv, **kwargs):
            if argv[-1] == 'up':
                raise RuntimeError('partial startup failed')
            return subprocess.CompletedProcess(argv, 0, 'NAME STATE IMAGE NETWORKS\n', '')
        command.side_effect = invoke
        with contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaisesRegex(RuntimeError, 'partial startup'):
                demo.managed(SimpleNamespace(cleanup=True))
        self.assertEqual(command.call_args.args[0][-3:], ['down', '--force', '--volumes'])

    @patch.object(demo, 'verify_client')
    @patch.object(demo, 'command')
    def test_default_deployment_is_retained_after_startup_failure(self, command, verify):
        def invoke(argv, **kwargs):
            if argv[-1] == 'up':
                raise RuntimeError('partial startup failed')
            return subprocess.CompletedProcess(argv, 0, 'NAME STATE IMAGE NETWORKS\n', '')
        command.side_effect = invoke
        with contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaisesRegex(RuntimeError, 'partial startup'):
                demo.managed(SimpleNamespace())
        self.assertFalse(any('down' in call.args[0] for call in command.call_args_list))

    @patch.object(demo, 'verify_client')
    @patch.object(demo, 'command')
    def test_existing_stack_is_not_adopted_or_deleted(self, command, verify):
        command.return_value = subprocess.CompletedProcess([], 0, 'NAME STATE\nexisting running\n', '')
        with self.assertRaisesRegex(RuntimeError, 'refusing to adopt'):
            demo.managed(SimpleNamespace())
        self.assertFalse(any('down' in call.args[0] or 'up' in call.args[0] for call in command.call_args_list))

    @patch.object(demo.subprocess, 'run')
    def test_netris_logical_failure_is_failure(self, run):
        run.return_value = subprocess.CompletedProcess([], 0, '{"isSuccess":false,"data":[]}', '')
        with self.assertRaisesRegex(RuntimeError, 'Netris rejected'):
            demo.netris_probe('controller')

    @patch.object(demo.subprocess, 'run')
    def test_netris_http_status_is_reported_without_response_credentials(self, run):
        run.return_value = subprocess.CompletedProcess([], 1, '', 'HTTP 403 secret-token')
        with self.assertRaisesRegex(RuntimeError, 'HTTP 403') as caught:
            demo.netris_request('controller', 'POST', '/api/v2/vnet', {})
        self.assertNotIn('secret-token', str(caught.exception))

    @patch.object(demo.subprocess, 'run')
    def test_netris_auth_failure_preserves_actual_endpoint(self, run):
        run.return_value = subprocess.CompletedProcess([], 1, '',
            'Controller API operation failed: POST /api/auth: HTTP 502 private-secret')
        with self.assertRaises(RuntimeError) as caught:
            demo.netris_request('controller', 'POST', '/api/inventoryProfiles', {})
        self.assertEqual(str(caught.exception), 'Netris POST /api/auth: HTTP 502')
        run.assert_called_once()

    @patch.object(demo.subprocess, 'run')
    def test_netris_retry_warning_does_not_mask_final_operation_status(self, run):
        warning = 'Authentication temporarily unavailable: HTTP 502; retrying (1/2)'
        run.return_value = subprocess.CompletedProcess([], 1, '', warning + '\n' +
            'Controller API operation failed: POST /api/inventoryProfiles: HTTP 403')
        with contextlib.redirect_stderr(io.StringIO()) as stderr:
            with self.assertRaises(RuntimeError) as caught:
                demo.netris_request('controller', 'POST', '/api/inventoryProfiles', {})
        self.assertEqual(str(caught.exception), 'Netris POST /api/inventoryProfiles: HTTP 403')
        self.assertEqual(stderr.getvalue(), warning + '\n')

    @patch.object(demo.subprocess, 'run')
    def test_auth_failure_does_not_expose_output(self, run):
        run.return_value = subprocess.CompletedProcess([], 1, b'sensitive-token', b'sensitive-token')
        with self.assertRaises(RuntimeError) as caught:
            demo.nico_probe('http://localhost', 'http://localhost')
        self.assertNotIn('sensitive-token', str(caught.exception))


class PreparationTests(unittest.TestCase):
    def test_cleanup_stops_owned_preparation_group(self):
        from unittest.mock import MagicMock
        process = MagicMock(pid=1234)
        process.poll.return_value = None
        with patch.object(demo.os, 'killpg') as kill:
            demo.stop_preparation(process)
        kill.assert_called_once_with(1234, demo.signal.SIGTERM)
        process.wait.assert_called_once_with(timeout=10)

    def test_completed_preparation_is_not_signalled(self):
        from unittest.mock import MagicMock
        process = MagicMock()
        process.poll.return_value = 0
        with patch.object(demo.os, 'killpg') as kill:
            demo.stop_preparation(process)
        kill.assert_not_called()


class TenantModeTests(unittest.TestCase):
    def test_tenant_mode_dispatches_without_stack_deployment(self):
        with patch.object(demo.sys, 'argv', ['run-demo.py', '--tenant-flow', 'plan.json']), \
             patch.object(demo, 'tenant_flow', return_value='qualified') as tenant, \
             patch.object(demo, 'managed') as managed, \
             contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(demo.main(), 0)
        self.assertEqual(tenant.call_args.args[0].tenant_flow, 'plan.json')
        managed.assert_not_called()


class ExtendedChecksTests(unittest.TestCase):
    def exercise(self, fail_bmc=False, cleanup=True):
        from unittest.mock import MagicMock
        calls = []
        def command(argv, **kwargs):
            calls.append(argv)
            if fail_bmc and any(str(a).endswith('tests/bmc-oob/run.py') for a in argv):
                raise RuntimeError('BMC acceptance failed')
            return subprocess.CompletedProcess(argv, 0, 'NAME STATE\n', '')
        process = MagicMock()
        process.wait.return_value = 0
        process.poll.return_value = 0
        with contextlib.ExitStack() as stack:
            for name in ('verify_client', 'wait_shell', 'nico_probe', 'netris_probe',
                         'register_nico_machines', 'create_netris_site', 'verify_oob'):
                stack.enter_context(patch.object(demo, name))
            stack.enter_context(patch.object(demo, 'create_netris_fabric_link',
                                            side_effect=lambda: calls.append(['fabric-link'])))
            stack.enter_context(patch.object(demo, 'command', side_effect=command))
            stack.enter_context(patch.object(demo.subprocess, 'Popen', return_value=process))
            stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
            stack.enter_context(contextlib.redirect_stderr(io.StringIO()))
            status = demo.managed(SimpleNamespace(extended_checks=True, cleanup=cleanup,
                                                 nico_api='unused', nico_keycloak='unused'))
        return status, calls

    def test_failed_bmc_still_tests_fabric_but_skips_enrollment_and_cleans(self):
        status, calls = self.exercise(fail_bmc=True)
        self.assertEqual(status, 1)
        self.assertTrue(any(str(a).endswith('tests/fabric-nfs/run.py') for argv in calls for a in argv))
        self.assertFalse(any('enroll' in argv for argv in calls))
        self.assertNotIn(['cluster-membership'], calls)
        self.assertEqual(calls[-1][-3:], ['down', '--force', '--volumes'])

    def test_default_deployment_is_retained_after_checks(self):
        status, calls = self.exercise(cleanup=False)
        self.assertEqual(status, 2)
        self.assertFalse(any('down' in argv for argv in calls))

    def test_controller_startup_is_owned_by_image(self):
        _, calls = self.exercise()
        forbidden = ('configure-controller.py', 'configure-service-uplink.py', 'publish-site-root.sh')
        self.assertFalse(any(any(str(arg).endswith(name) for name in forbidden)
                             for argv in calls for arg in argv))
        self.assertTrue(any('up' in argv for argv in calls))
        self.assertIn(['vm', 'health', 'nico-netris-demo-nico'], calls)

    def test_license_activation_precedes_switch_enrollment(self):
        _, calls = self.exercise()
        activation = next(i for i, argv in enumerate(calls) if 'netris-license.service' in argv)
        enrollment = next(i for i, argv in enumerate(calls) if 'enroll' in argv)
        self.assertLess(activation, enrollment)
        self.assertTrue(any('--license-on-boot' in argv for argv in calls))

    def test_passing_children_precede_enrollment_and_parent_cleanup(self):
        status, calls = self.exercise()
        self.assertEqual(status, 2)  # These checks cannot qualify full VPC forwarding.
        bmc = next(i for i, argv in enumerate(calls) if any(str(a).endswith('tests/bmc-oob/run.py') for a in argv))
        fabric = next(i for i, argv in enumerate(calls) if any(str(a).endswith('tests/fabric-nfs/run.py') for a in argv))
        enrollment = next(i for i, argv in enumerate(calls) if 'enroll' in argv)
        self.assertLess(bmc, fabric)
        self.assertLess(fabric, enrollment)
        self.assertLess(enrollment, calls.index(['fabric-link']))
        self.assertNotIn(['cluster-membership'], calls)
        self.assertEqual(calls[-1][-3:], ['down', '--force', '--volumes'])


if __name__ == '__main__':
    unittest.main()
