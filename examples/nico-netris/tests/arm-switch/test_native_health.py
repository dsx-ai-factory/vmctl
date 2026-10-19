# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import unittest
from unittest.mock import patch, MagicMock

spec = importlib.util.spec_from_file_location('health', Path(__file__).parent / 'build/check-native.py')
health = importlib.util.module_from_spec(spec)
spec.loader.exec_module(health)


class HealthTests(unittest.TestCase):
    def test_failed_new_intent_is_not_reported_healthy(self):
        applied = [{'set': {'interface': {}}}]
        generated = [{'set': {'interface': {'swp1': {'link': {'mtu': 1500}}}}}]
        def path(value):
            mock = MagicMock()
            mock.read_text.return_value = json.dumps(applied if value.endswith('applied.json') else generated)
            return mock
        with patch.object(health, 'Path', side_effect=path), patch.object(health.subprocess, 'run'), patch.object(health.subprocess, 'check_output', return_value=b'[]'):
            with self.assertRaisesRegex(ValueError, 'Latest controller intent is not applied'):
                health.check()
