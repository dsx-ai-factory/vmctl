#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import io
import os
import pathlib
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location('reboot', pathlib.Path(__file__).with_name('external-reboot.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class Control:
    def __init__(self, new_generation='new', new_boot='new-boot', new_startup='2026-10-19T22:05:00Z',
                 new_dpu_boot='new-dpu-boot'):
        self.commands = []
        self.acknowledged = False
        self.new_generation, self.new_boot, self.new_startup = new_generation, new_boot, new_startup
        self.new_dpu_boot = new_dpu_boot
        self.cloud_init_checked = False
        self.bootstrap_checked = False

    def run(self, *args, **kwargs):
        self.commands.append(args)

    def inspect(self, machine):
        started = ('start', machine) in self.commands
        return {'state': 'running' if started else 'stopped',
                'runtime': {'generation': self.new_generation if started else 'old'}}

    def boot_id(self, machine):
        return self.new_boot if self.commands else 'old-boot'

    def objects(self, kind):
        return [{'metadata': {'uid': 'dpu-uid'}, 'status': {'agentStatus': {'lastStartupTime': self.new_startup}}}]

    def serial_boot_id(self, host, wait_cloud_init=False, check_bootstrap=False):
        if wait_cloud_init and not self.acknowledged:
            raise RuntimeError('cloud-final waits for host networking after reboot acknowledgement')
        self.cloud_init_checked |= wait_cloud_init
        self.bootstrap_checked |= check_bootstrap
        return self.new_dpu_boot if self.commands else 'old-dpu-boot'

    def acknowledge(self, node):
        self.acknowledged = True


class ExternalRebootTest(unittest.TestCase):
    def test_terminal_timeout_keeps_deadline_and_byte_diagnostic(self):
        def timeout(args, **kwargs):
            raise subprocess.TimeoutExpired(args, kwargs['timeout'], stderr=b'fixture vm timeout\n')

        with tempfile.TemporaryDirectory() as root, \
                mock.patch.object(module.sys, 'argv', [module.__file__, root]), \
                mock.patch.object(module.subprocess, 'run', side_effect=timeout), \
                mock.patch.object(module.sys, 'stderr', new_callable=io.StringIO) as output:
            with self.assertRaises(SystemExit) as caught:
                runpy.run_path(module.__file__, run_name='__main__')
        self.assertEqual(caught.exception.code, 1)
        self.assertEqual(output.getvalue(), (
            'External reboot command failed.\n'
            '  command: vm shell rshim-dpf-management -- sudo kubectl '
            '--kubeconfig=/etc/kubernetes/admin.conf --request-timeout=30s '
            '-n dpf-operator-system get dpunode -o json\n'
            '  timeout: 120 seconds\n'
            '  system error: fixture vm timeout\n'))

    def test_terminal_command_failure_includes_captured_guest_diagnostic_once(self):
        with tempfile.TemporaryDirectory() as root:
            path = pathlib.Path(root)
            vm = path / 'vm'
            vm.write_text('#!/bin/sh\nprintf "fixture guest failure\\n" >&2\nexit 17\n')
            vm.chmod(0o755)
            result = subprocess.run(
                [sys.executable, str(pathlib.Path(module.__file__)), str(path / 'artifacts')],
                env={**os.environ, 'PATH': root + os.pathsep + os.environ['PATH']},
                capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 1)
            self.assertEqual(result.stderr, (
                'External reboot command failed.\n'
                '  command: vm shell rshim-dpf-management -- sudo kubectl '
                '--kubeconfig=/etc/kubernetes/admin.conf --request-timeout=30s '
                '-n dpf-operator-system get dpunode -o json\n'
                '  exit code: 17\n'
                '  system error: fixture guest failure\n'))

    def setUp(self):
        self.node = {'metadata': {'name': 'worker1', 'namespace': module.NAMESPACE, 'uid': 'node-uid',
                                 'annotations': {module.ANNOTATION: 'true'}},
                     'spec': {'nodeRebootMethod': {'external': {}}},
                     'status': {'conditions': [{'type': 'DPUNodeRebootInProgress', 'status': 'True',
                                                'reason': 'WaitForExternalReboot'}]}}
        self.dpus = [{'metadata': {'uid': 'dpu-uid'}, 'spec': {'dpuNodeName': 'worker1'},
                      'status': {'phase': 'Rebooting', 'agentStatus': {
                          'lastStartupTime': '2026-10-19T22:00:00Z',
                          'rebootMethod': 'SystemLevelReset'}}}]

    def test_waits_for_agent_shutdown_before_restarting_either_vm(self):
        class ShuttingDownControl(Control):
            def __init__(self):
                super().__init__()
                self.observations = 0

            def inspect(self, machine):
                if not self.commands:
                    self.observations += 1
                    return {'state': 'running' if self.observations < 3 else 'stopped',
                            'runtime': {'generation': 'old'}}
                return super().inspect(machine)

            def run(self, *args, **kwargs):
                self_test.assertGreaterEqual(self.observations, 3,
                                             'power control raced the guest shutdown')
                super().run(*args, **kwargs)

        self_test = self
        control = ShuttingDownControl()
        with mock.patch.object(module.time, 'sleep'):
            module.reboot_pair(control, self.node, self.dpus, lambda event: None)
        self.assertTrue(control.acknowledged)
        self.assertFalse(any(command[0] == 'kill' for command in control.commands))

    def test_shutdown_timeout_does_not_force_power_off(self):
        class NeverStopsControl(Control):
            def inspect(self, machine):
                return {'state': 'running', 'runtime': {'generation': 'old'}}

        control = NeverStopsControl()
        with mock.patch.object(module.time, 'sleep'), \
                mock.patch.object(module.time, 'monotonic', side_effect=[0, 0, 601]):
            with self.assertRaisesRegex(TimeoutError, 'DPU agent shutdown'):
                module.reboot_pair(control, self.node, self.dpus, lambda event: None)
        self.assertEqual(control.commands, [])
        self.assertFalse(control.acknowledged)

    def test_acknowledges_only_after_actual_boot_evidence(self):
        control = Control()
        events = []
        module.reboot_pair(control, self.node, self.dpus, events.append)
        self.assertTrue(control.acknowledged)
        self.assertEqual([e['step'] for e in events],
                         ['requested', 'shutdown_observed', 'verified', 'acknowledged'])
        self.assertIn(('restart', '--force', 'rshim-dpf-host-1'), control.commands)
        self.assertIn(('start', 'rshim-dpf-dpu-1'), control.commands)

    def test_unchanged_vm_generation_is_never_acknowledged(self):
        control = Control(new_generation='old')
        with self.assertRaisesRegex(RuntimeError, 'no new running VM generation'):
            module.reboot_pair(control, self.node, self.dpus, lambda event: None)
        self.assertFalse(control.acknowledged)

    def test_missing_guest_reboot_evidence_is_never_acknowledged(self):
        for control in [Control(new_boot='old-boot'), Control(new_startup='2026-10-19T22:00:00Z')]:
            with self.assertRaises(TimeoutError):
                module.reboot_pair(control, self.node, self.dpus, lambda event: None, timeout=0.001)
            self.assertFalse(control.acknowledged)

    def test_other_host_cannot_be_powered(self):
        self.node['metadata']['name'] = 'unrelated'
        control = Control()
        with self.assertRaisesRegex(ValueError, 'outside this fixture'):
            module.reboot_pair(control, self.node, self.dpus, lambda event: None)
        self.assertEqual(control.commands, [])

    def test_legacy_requires_bootstrap_preparation_without_waiting_for_host_network(self):
        del self.dpus[0]['status']['agentStatus']
        control, events = Control(), []
        module.reboot_pair(control, self.node, self.dpus, events.append, legacy_serial=True)
        self.assertTrue(control.acknowledged)
        self.assertTrue(control.bootstrap_checked)
        self.assertFalse(control.cloud_init_checked)
        self.assertEqual(events[1]['dpu_boot_before'], 'old-dpu-boot')
        self.assertEqual(events[1]['dpu_boot_after'], 'new-dpu-boot')
        self.assertNotIn('agent_startup_after', events[1])

    def test_legacy_unchanged_boot_is_never_acknowledged(self):
        for new_boot in ('old-dpu-boot', ''):
            control = Control(new_dpu_boot=new_boot)
            with self.assertRaises(TimeoutError):
                module.reboot_pair(control, self.node, self.dpus, lambda event: None,
                                   timeout=0.001, legacy_serial=True)
            self.assertFalse(control.acknowledged)

    def test_legacy_stops_running_guest_gracefully_after_bootstrap_preparation(self):
        class RunningLegacyControl(Control):
            def inspect(self, machine):
                state = super().inspect(machine)
                if not self.commands:
                    state['state'] = 'running'
                return state

            def run(self, *args, **kwargs):
                self_test.assertTrue(self.bootstrap_checked)
                super().run(*args, **kwargs)

        self_test = self
        control = RunningLegacyControl()
        module.reboot_pair(control, self.node, self.dpus, lambda event: None, legacy_serial=True)
        self.assertEqual(control.commands[0], ('stop', 'rshim-dpf-dpu-1'))
        self.assertFalse(any(command[0] == 'kill' for command in control.commands))
        self.assertTrue(control.acknowledged)

    def test_annotation_before_controller_ready_is_not_a_request(self):
        self.node['status']['conditions'][0]['reason'] = ''
        self.assertFalse(module.requested(self.node))

    def test_reboot_timeout_preserves_transport_diagnostic(self):
        class UnreachableControl(Control):
            def boot_id(self, machine):
                if self.commands:
                    raise subprocess.CalledProcessError(255, ['vm', 'shell', machine],
                                                        stderr='fixture SSH handshake failed')
                return 'old-boot'

        control, events = UnreachableControl(), []
        with self.assertRaisesRegex(TimeoutError, 'fixture SSH handshake failed'):
            module.reboot_pair(control, self.node, self.dpus, events.append, timeout=0.001)
        self.assertFalse(control.acknowledged)
        self.assertEqual(events[-1]['step'], 'waiting')
        self.assertIn('fixture SSH handshake failed', events[-1]['transport_error'])

    def test_recovered_transport_does_not_hide_stalled_dpu(self):
        class RecoveredControl(Control):
            def __init__(self):
                super().__init__(new_startup='2026-10-19T22:00:00Z')
                self.failed = False

            def boot_id(self, machine):
                if self.commands and not self.failed:
                    self.failed = True
                    raise subprocess.CalledProcessError(255, ['vm', 'shell', machine],
                                                        stderr='temporary SSH failure')
                return super().boot_id(machine)

        control, events = RecoveredControl(), []
        with mock.patch.object(module.time, 'sleep'), \
                mock.patch.object(module.time, 'monotonic', side_effect=[0, 0, 0, 1, 601]):
            with self.assertRaisesRegex(TimeoutError, 'last transport error: None'):
                module.reboot_pair(control, self.node, self.dpus, events.append)
        self.assertFalse(control.acknowledged)
        self.assertEqual(events[-1]['host_boot_after'], 'new-boot')
        self.assertEqual(events[-1]['agent_startup_after'], '2026-10-19T22:00:00Z')
        self.assertIsNone(events[-1]['transport_error'])


if __name__ == '__main__':
    unittest.main()
