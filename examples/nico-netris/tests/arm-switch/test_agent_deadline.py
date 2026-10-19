# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import subprocess
import unittest
from unittest.mock import Mock, mock_open, patch

spec = importlib.util.spec_from_file_location('agent', Path(__file__).parent / 'build/run-agent-probe.py')
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)


class AgentDeadlineTests(unittest.TestCase):
    def test_slow_emulated_reconcile_can_finish(self):
        def vendor(command, **kwargs):
            # A realistic first reconcile exceeds the old 45-second budget.
            if kwargs['timeout'] < 90:
                raise subprocess.TimeoutExpired(command, kwargs['timeout'])
            return subprocess.CompletedProcess(command, 0, stdout='')
        with patch.object(agent.sys, 'argv', ['probe', '--dry']), \
             patch('builtins.open', mock_open()) as lock, \
             patch.object(agent.fcntl, 'flock'), \
             patch.object(agent.Path, 'open', mock_open(read_data='[main]\n')), \
             patch.object(agent.Path, 'exists', return_value=True), \
             patch.object(agent.Path, 'stat', return_value=Mock(st_mtime_ns=2)), \
             patch.object(agent.time, 'time_ns', return_value=1), \
             patch.object(agent.subprocess, 'run', side_effect=vendor):
            agent.main()


if __name__ == '__main__':
    unittest.main()
