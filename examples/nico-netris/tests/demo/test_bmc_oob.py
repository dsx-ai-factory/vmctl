# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import base64
import contextlib
import io
import json
import subprocess
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('bmc_oob', Path(__file__).resolve().parents[1] / 'bmc-oob/run.py')
bmc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bmc)


class BMCAddressTests(unittest.TestCase):
    def test_readiness_does_not_require_a_registry(self):
        def run(argv, **kwargs):
            self.assertEqual(argv[0], 'ping')
            return subprocess.CompletedProcess(argv, 0)
        with patch.object(bmc, 'shell', side_effect=lambda _, script: exec(script, {})), \
             patch('subprocess.run', side_effect=run):
            bmc.services_ready()

    def test_mac_lookup_uses_link_details_not_ipv4_only_output(self):
        def run(argv, **kwargs):
            row = {'addr_info': [{'family': 'inet', 'local': '192.168.50.7', 'scope': 'global'}]}
            if '-4' not in argv:
                row['address'] = '52:54:00:6b:01:01'
            return subprocess.CompletedProcess(argv, 0, json.dumps([row]), '')
        def shell(_, script):
            output = io.StringIO()
            with contextlib.redirect_stdout(output), patch('subprocess.run', side_effect=run):
                exec(script, {})
            return output.getvalue()
        with patch.object(bmc, 'shell', side_effect=shell):
            self.assertEqual(bmc.address('bmc', '52:54:00:6b:01:01'), '192.168.50.7')

    def test_no_or_wrong_subnet_lease_is_not_readiness(self):
        for raw in ('[]', '["10.0.0.2"]', '["192.168.50.2", "192.168.50.3"]'):
            with patch.object(bmc, 'shell', return_value=raw):
                with self.assertRaises(RuntimeError):
                    bmc.address('bmc', 'mac')

    def test_controller_conflict_is_terminal_not_retried(self):
        for ip in ('192.168.50.2', '192.168.50.250'):
            with patch.object(bmc, 'shell', return_value='["' + ip + '"]'), \
                 patch.object(bmc.time, 'sleep') as sleep:
                with self.assertRaises(bmc.LeaseConflict):
                    bmc.retry('lease', lambda: bmc.address('bmc', 'mac'))
            sleep.assert_not_called()

    def test_deadline_preserves_the_failed_probe_and_does_not_sleep_again(self):
        failure = RuntimeError('probe failed')
        def probe():
            raise failure
        with patch.object(bmc.time, 'monotonic', side_effect=[0, 1201]), \
             patch.object(bmc.time, 'sleep') as sleep:
            with self.assertRaisesRegex(RuntimeError, 'lease did not pass within its deadline') as caught:
                bmc.retry('lease', probe)
        self.assertIs(caught.exception.__cause__, failure)
        sleep.assert_not_called()

    def test_accepts_a_single_bmc_subnet_address(self):
        with patch.object(bmc, 'shell', return_value='["192.168.50.41"]'):
            self.assertEqual(bmc.address('bmc', 'mac'), '192.168.50.41')


class TargetIsolationTests(unittest.TestCase):
    def check(self, rows, expected):
        with patch.object(bmc.demo, 'command', return_value=subprocess.CompletedProcess(
                [], 0, json.dumps({'machines': rows}), '')):
            bmc.verify_targets(expected)

    def test_only_expected_target_changes(self):
        self.check([{'name': 'one', 'state': 'stopped'}, {'name': 'two', 'state': 'running'}],
                   {'one': 'stopped', 'two': 'running'})

    def test_wrong_target_transition_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'Physical target states'):
            self.check([{'name': 'one', 'state': 'stopped'}, {'name': 'two', 'state': 'stopped'}],
                       {'one': 'stopped', 'two': 'running'})

    def test_missing_target_is_not_a_stopped_target(self):
        with self.assertRaises(RuntimeError):
            self.check([], {'one': 'stopped'})


class RedfishProfileTests(unittest.TestCase):
    def test_host_and_dpu_use_their_own_mock_profile(self):
        for role, system, credential in (('host', '1', b'root:factory_password'),
                                          ('dpu', 'Bluefield', b'root:0penBmc')):
            for action in (None, 'ForceOff', 'On'):
                def open_request(request, **kwargs):
                    path = '/redfish/v1/Systems/' + system
                    if action:
                        path += '/Actions/ComputerSystem.Reset'
                    self.assertEqual(request.full_url, 'https://192.168.50.7' + path)
                    self.assertEqual(request.get_header('Authorization'),
                                     'Basic ' + base64.b64encode(credential).decode())
                    self.assertEqual(request.get_method(), 'POST' if action else 'GET')
                    if action:
                        self.assertEqual(json.loads(request.data), {'ResetType': action})
                    response = io.StringIO(json.dumps({'Id': system, 'SerialNumber': 'test', 'PowerState': 'On'}))
                    response.status = 200
                    return response
                def shell(_, script):
                    output = io.StringIO()
                    with contextlib.redirect_stdout(output), patch('urllib.request.urlopen', side_effect=open_request):
                        exec(script, {})
                    return output.getvalue()
                with self.subTest(role=role, action=action), patch.object(bmc, 'shell', side_effect=shell):
                    result = bmc.redfish('192.168.50.7', action, role)
                    self.assertEqual(result, {} if action else {'Id': system, 'SerialNumber': 'test', 'PowerState': 'On'})
