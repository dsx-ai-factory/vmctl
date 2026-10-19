# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[1] / 'netris-bootstrap/emulation-probes.py'


class ProbeTests(unittest.TestCase):
    def exercise(self, startup):
        container = {'name': 'service', 'livenessProbe': {'httpGet': {'path': '/', 'port': 80}, 'timeoutSeconds': 10},
                     'readinessProbe': {'timeoutSeconds': 10}}
        if startup is not None:
            container['startupProbe'] = startup
        resource = {'spec': {'template': {'spec': {'containers': [container]}}}}
        with patch('subprocess.run', return_value=subprocess.CompletedProcess([], 0, json.dumps(resource))) as command:
            runpy.run_path(str(SCRIPT))
        return [call.args[0] for call in command.call_args_list if 'patch' in call.args[0]]

    def test_helm_removal_is_repaired(self):
        self.assertEqual(len(self.exercise(None)), 2)

    def test_defaulted_probe_is_not_repatched(self):
        startup = {'httpGet': {'path': '/', 'port': 80}, 'periodSeconds': 10,
                   'timeoutSeconds': 10, 'failureThreshold': 60, 'successThreshold': 1}
        self.assertEqual(self.exercise(startup), [])
