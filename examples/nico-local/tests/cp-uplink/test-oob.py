# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('nico_network',
    Path(__file__).resolve().parents[3] / 'nico-local/configure-service-uplink.py')
network = importlib.util.module_from_spec(spec)
spec.loader.exec_module(network)


def observed(prefix=24):
    return json.dumps([{'ifname': 'nico-vm-oob', 'addr_info': [
        {'local': '192.168.50.250', 'prefixlen': prefix}]}])


class NetworkTests(unittest.TestCase):
    def test_oob_mode_uses_shared_setup_without_touching_fabric(self):
        with patch.object(network.sys, 'argv', ['configure-service-uplink.py', '--oob-only',
                '--control-machine', 'nico-netris-demo-nico']), \
             patch.object(network, 'configure_oob') as configure, \
             patch.object(network.subprocess, 'run') as run:
            self.assertEqual(network.main(), 0)
        self.assertEqual(configure.call_args.args[1], 'nico-netris-demo-nico')
        run.assert_not_called()

    def test_standalone_mode_uses_same_oob_setup_and_keeps_fabric_routes(self):
        with patch.object(network.sys, 'argv', ['configure-service-uplink.py']), \
             patch.object(network, 'configure_oob') as configure, \
             patch.object(network.subprocess, 'run') as run, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(network.main(), 0)
        self.assertEqual(configure.call_args.args[1], 'nico-local-dpf-nico')
        self.assertEqual([call.args[0][2] for call in run.call_args_list],
                         ['nico-local-dpf-tor', 'nico-local-dpf-nico'])

    def test_oob_failure_is_rendered_once(self):
        output = io.StringIO()
        with patch.object(network.sys, 'argv', ['configure-service-uplink.py', '--oob-only']), \
             patch.object(network, 'configure_oob', side_effect=RuntimeError('bridge unavailable')), \
             contextlib.redirect_stderr(output):
            self.assertEqual(network.main(), 1)
        self.assertEqual(output.getvalue(), 'cannot configure provisioning transit and return route\n'
                         '  system error: bridge unavailable\n')

    def test_waits_for_runtime_then_verifies_address_after_apply(self):
        responses = [subprocess.CompletedProcess([], code, value, '') for code, value in
                     [(1, ''), (0, ''), (0, ''), (0, '[]'), (0, observed())]]
        with patch.object(network.subprocess, 'run', side_effect=responses) as run, \
             patch.object(network.time, 'sleep'), contextlib.redirect_stdout(io.StringIO()):
            network.configure_oob('vm', 'example-nico')
        calls = [call.args[0] for call in run.call_args_list]
        self.assertTrue(all(call[:3] == ['vm', 'shell', 'example-nico'] for call in calls))
        self.assertIn('Address=192.168.50.250/24', calls[2][-1])
        self.assertNotIn('nico-vm-fabric', calls[2][-1])
        self.assertEqual(calls[-1][-7:], ['ip', '-j', '-4', 'address', 'show', 'dev', 'nico-vm-oob'])

    def test_missing_runtime_bridge_is_bounded(self):
        with patch.object(network.subprocess, 'run', return_value=subprocess.CompletedProcess([], 1)) as run, \
             patch.object(network.time, 'monotonic', side_effect=[0, 301]):
            with self.assertRaisesRegex(RuntimeError, 'runtime bridge.*300 seconds'):
                network.configure_oob('vm', 'example')
        self.assertEqual(run.call_count, 1)

    def test_shell_failure_is_not_treated_as_missing_runtime(self):
        with patch.object(network.subprocess, 'run', return_value=subprocess.CompletedProcess([], 255)) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                network.configure_oob('vm', 'example')
        self.assertEqual(run.call_count, 1)

    def test_wrong_prefix_is_not_reported_as_configured(self):
        responses = [subprocess.CompletedProcess([], 0, value, '') for value in ('', '', observed(32))]
        with patch.object(network.subprocess, 'run', side_effect=responses), \
             patch.object(network.time, 'monotonic', side_effect=[0, 0, 31]):
            with self.assertRaisesRegex(RuntimeError, '192.168.50.250/24.*30 seconds'):
                network.configure_oob('vm', 'example')

    def test_dropin_survives_base_recreation_and_rejects_conflicting_state(self):
        interface, filename, contents = network.configuration({})['nico-oob']
        script = network.guest_script(interface, filename, contents)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            networks = root / 'network'
            networks.mkdir()
            base = networks / filename
            base.write_text('[Network]\nLinkLocalAddressing=ipv6\n')
            for name in ('ip', 'networkctl'):
                tool = root / name
                tool.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$CALL_LOG"\n')
                tool.chmod(0o755)
            env = dict(os.environ, PATH=str(root) + ':' + os.environ['PATH'], CALL_LOG=str(root / 'calls'))
            script = script.replace('/etc/systemd/network', str(networks))
            target = networks / (filename + '.d/50-nico-provisioning.conf')
            for _ in range(2):
                base.write_text('[Network]\nLinkLocalAddressing=ipv6\n')
                result = subprocess.run(['sh', '-ec', script], env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(target.read_text(), '[Network]\nAddress=192.168.50.250/24\n')
            self.assertIn('reconfigure ' + interface, (root / 'calls').read_text())
            target.write_text('[Network]\nAddress=192.168.50.99/24\n')
            result = subprocess.run(['sh', '-ec', script], env=env, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('provisioning routing configuration has changed', result.stderr)
            self.assertIn('192.168.50.99/24', target.read_text())


if __name__ == '__main__':
    unittest.main()
