#!/usr/bin/env python3
"""Validate private OVS startup by executing its unit commands with stub tools."""
import pathlib
import os
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]

class BackendTests(unittest.TestCase):
    def test_private_ovs_commands(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory)
            log = path / 'commands'
            for command in ('ovs-vsctl', 'ovs-vswitchd'):
                stub = path / command
                stub.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$COMMAND_LOG"\n')
                stub.chmod(0o755)
            env = dict(os.environ, COMMAND_LOG=str(log))
            for line in (ROOT / 'mlx5-ovs.service').read_text().splitlines():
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
        unit = (ROOT / "mlx5-ovsdb.service").read_text()
        self.assertIn("Type=forking", unit)
        self.assertIn("PIDFile=/run/mlx5-ovs/ovsdb.pid", unit)
        command = next(line for line in unit.splitlines() if line.startswith("ExecStart="))
        self.assertIn("--detach", command)
        self.assertIn("--pidfile=/run/mlx5-ovs/ovsdb.pid", command)

    def test_image_carries_backend(self):
        image = (ROOT / 'build/Image.pkr.hcl').read_text()
        provision = (ROOT / 'provision.sh').read_text()
        for name in ('mlx5-backend', 'mlx5-backend-start', 'mlx5-backend-network',
                     'mlx5-ovsdb-prepare', 'mlx5-backend.service', 'mlx5-ovs.service',
                     'mlx5-ovsdb.service'):
            self.assertIn('/tmp/' + name, image)
            self.assertIn('/tmp/' + name, provision)
        self.assertIn('./cmd/mlx5-backend', (ROOT / 'build-inputs.sh').read_text())
        self.assertIn('CGO_ENABLED=1', (ROOT / 'build-inputs.sh').read_text())

if __name__ == '__main__':
    unittest.main()
