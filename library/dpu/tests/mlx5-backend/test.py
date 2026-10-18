#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Validate private OVS startup by executing its unit commands with stub tools."""
import pathlib
import os
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]

class BackendTests(unittest.TestCase):
    def test_wire_ingress_disables_gro_before_forwarding(self):
        self.run_wire_setup()

    def test_wire_gro_failure_stops_forwarding(self):
        for port in ('p0virt', 'p1virt'):
            with self.subTest(port=port):
                self.run_wire_setup(fail_port=port)

    def run_wire_setup(self, fail_port=''):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory)
            log = path / 'commands'
            for name in ('mlx5d0', 'mlx5b0', 'p0virt', 'p1virt'):
                (path / name).mkdir()
            for name in ('ethtool', 'ovs-vsctl', 'ip'):
                stub = path / name
                stub.write_text(
                    '#!/bin/sh\n'
                    'printf "%s %s\\n" "${0##*/}" "$*" >> "$COMMAND_LOG"\n'
                    'if [ "${0##*/}" = ethtool ] && [ "$2" = "$FAIL_PORT" ]; then exit 7; fi\n'
                )
                stub.chmod(0o755)
            script = (ROOT / 'build/mlx5-backend-network').read_text()
            script = script.replace('/sys/class/net/', str(path) + '/')
            script = script.replace('/opt/mlx5-ovs/bin/ovs-vsctl', str(path / 'ovs-vsctl'))
            env = dict(os.environ, PATH=str(path) + ':' + os.environ['PATH'],
                       COMMAND_LOG=str(log), FAIL_PORT=fail_port)
            result = subprocess.run(['bash', '-c', script], env=env, capture_output=True, text=True)
            commands = log.read_text().splitlines()
            expected = ['ethtool -K p0virt gro off', 'ethtool -K p1virt gro off']
            if fail_port:
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(commands, expected[:1 if fail_port == 'p0virt' else 2])
            else:
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(commands[:2], expected)
                self.assertTrue(any('add-br br-mlx5-wire ' in c for c in commands))
                self.assertTrue(any('add-br br-mlx5-wire1 ' in c for c in commands))

    def test_private_ovs_commands(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory)
            log = path / 'commands'
            for command in ('ovs-vsctl', 'ovs-vswitchd'):
                stub = path / command
                stub.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$COMMAND_LOG"\n')
                stub.chmod(0o755)
            env = dict(os.environ, COMMAND_LOG=str(log))
            for line in (ROOT / 'build/mlx5-ovs.service').read_text().splitlines():
                if line.startswith(('ExecStart=', 'ExecStartPre=')):
                    import shlex
                    args = shlex.split(line.split('=', 1)[1])
                    args[0] = str(path / pathlib.Path(args[0]).name)
                    subprocess.run(args, env=env, check=True)
            commands = log.read_text().splitlines()
            self.assertEqual(len(commands), 3)
            self.assertTrue(all('unix:/run/mlx5-ovs/db.sock' in c for c in commands))
            self.assertIn('other_config:hw-offload=false', commands[1])
            self.assertIn('other_config:doca-init=false', commands[1])
            self.assertIn('--unixctl=/run/mlx5-ovs/vswitchd.ctl', commands[2])

    def test_database_readiness_precedes_dependents(self):
        unit = (ROOT / "build/mlx5-ovsdb.service").read_text()
        self.assertIn("Type=forking", unit)
        self.assertIn("PIDFile=/run/mlx5-ovs/ovsdb.pid", unit)
        command = next(line for line in unit.splitlines() if line.startswith("ExecStart="))
        self.assertIn("--detach", command)
        self.assertIn("--pidfile=/run/mlx5-ovs/ovsdb.pid", command)

    def test_image_carries_backend(self):
        image = (ROOT / 'build/Image.pkr.hcl').read_text()
        provision = (ROOT / 'build/provision.sh').read_text()
        for name in ('mlx5-backend', 'mlx5-backend-start', 'mlx5-backend-network',
                     'mlx5-ovsdb-prepare', 'mlx5-backend.service', 'mlx5-ovs.service',
                     'mlx5-ovsdb.service'):
            self.assertIn('/tmp/' + name, image)
            self.assertIn('/tmp/' + name, provision)
        self.assertIn('./cmd/mlx5-backend', (ROOT / 'build-inputs.sh').read_text())
        self.assertIn('CGO_ENABLED=1', (ROOT / 'build-inputs.sh').read_text())

if __name__ == '__main__':
    unittest.main()
