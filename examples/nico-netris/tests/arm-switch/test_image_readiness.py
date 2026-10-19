# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch
spec = importlib.util.spec_from_file_location('qualify_image', Path(__file__).with_name('qualify-image.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

class ReadinessTests(unittest.TestCase):
    def test_retries_ssh_until_runtime_key_is_installed(self):
        with patch.object(m, 'guest', side_effect=[subprocess.CompletedProcess([], 255), subprocess.CompletedProcess([], 0)]) as guest, patch.object(m.time, 'sleep'):
            m.wait_shell('switch')
        self.assertEqual(guest.call_count, 2)

    def test_permanent_authentication_failure_is_not_success(self):
        with patch.object(m, 'guest', return_value=subprocess.CompletedProcess([], 255)), patch.object(m.time, 'monotonic', side_effect=[0, 181]):
            with self.assertRaisesRegex(RuntimeError, 'authenticated guest shell'):
                m.wait_shell('switch')

    def test_guest_command_failure_is_not_retried(self):
        with patch.object(m, 'guest', return_value=subprocess.CompletedProcess([], 1)) as guest:
            with self.assertRaisesRegex(RuntimeError, 'command failed'):
                m.wait_shell('switch')
        self.assertEqual(guest.call_count, 1)
