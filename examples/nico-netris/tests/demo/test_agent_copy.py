# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import hashlib
import importlib.util
from pathlib import Path
import shlex
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('agent', Path(__file__).resolve().parents[1] / 'arista-enrollment/install-agent.py')
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)


class AgentCopyTests(unittest.TestCase):
    def run_copy(self, expected=None, fail_write=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'agent.rpm'
            source.write_bytes(bytes(range(256)) * 1024)
            destination = root / 'switch'
            destination.mkdir()
            installed = destination / source.name
            installed.write_bytes(b'previous verified file')
            real_run = subprocess.run
            def remote(argv, **kwargs):
                words = shlex.split(argv[-1])
                self.assertEqual(words[:2], ['bash', 'sudo'])
                if 'stdin' in kwargs:
                    if fail_write:
                        raise subprocess.CalledProcessError(1, argv)
                    kwargs['stdout'] = subprocess.PIPE
                    result = real_run(words[2:], **kwargs)
                    self.assertEqual(result.stdout, b'', 'Receiver echoed the RPM over SSH')
                    return result
                return real_run(words[2:], **kwargs)
            digest = expected or hashlib.sha256(source.read_bytes()).hexdigest()
            with patch.object(agent.subprocess, 'run', side_effect=remote):
                if expected or fail_write:
                    with self.assertRaises((RuntimeError, subprocess.CalledProcessError)):
                        agent.copy_rpm(['ssh', 'switch', 'unused'], source, digest, str(destination))
                    self.assertEqual(installed.read_bytes(), b'previous verified file')
                else:
                    agent.copy_rpm(['ssh', 'switch', 'unused'], source, digest, str(destination))
                    self.assertEqual(installed.read_bytes(), source.read_bytes())
            self.assertFalse(Path(str(installed) + '.partial').exists())

    def test_receiver_writes_verified_bytes_without_echo(self):
        self.run_copy()

    def test_checksum_failure_preserves_previous_file_and_removes_partial(self):
        self.run_copy(expected='0' * 64)

    def test_transfer_failure_preserves_previous_file_and_removes_partial(self):
        self.run_copy(fail_write=True)


class ReleaseTests(unittest.TestCase):
    def test_matching_release(self):
        for version in ('4.18.0', '4.18.0-015', '4.18.0.1'):
            agent.validate_release(version, {'controller': '4.18.0', 'arista': '4.18.0.003'})

    def test_other_release_is_rejected(self):
        for version in ('4.6.0.1', '4.18.01', '4.19.0'):
            with self.assertRaisesRegex(ValueError, 'does not match'):
                agent.validate_release(version, {'controller': '4.18.0', 'arista': '4.18.0.003'})

    def test_agent_path_cannot_escape_cache(self):
        with self.assertRaisesRegex(ValueError, 'Invalid cached Arista'):
            agent.validate_release('4.18.0', {'controller': '4.18.0', 'arista': '../agent'})


class ControllerTests(unittest.TestCase):
    def test_controller_management_ip_and_existing_forms(self):
        for value in ('192.168.50.2', 'netris.nico-netris.test', '::hostName::'):
            self.assertEqual(agent.enrollment_controller(value), 'netris.nico-netris.test')

    def test_unrelated_controller_is_rejected(self):
        for value in ('192.168.50.3', '127.0.0.1', 'other.example', 'https://192.168.50.2'):
            with self.assertRaisesRegex(ValueError, 'Unexpected enrollment controller'):
                agent.enrollment_controller(value)
