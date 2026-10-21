#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Regression for the actual Bash/UART transcript observed during activation."""
import importlib.util
import pathlib
import re
import unittest

spec = importlib.util.spec_from_file_location('activation', pathlib.Path(__file__).with_name('activation-console.py'))
activation = importlib.util.module_from_spec(spec)
spec.loader.exec_module(activation)


class ConsoleMarkerTest(unittest.TestCase):
    def test_terminal_control_sequence_does_not_hide_real_result(self):
        echo = b"printf 'RSHIM_INSTALLED_%s\\n' SERIAL_LOGIN_PASSED\r\n"
        pattern = activation.marker_pattern('RSHIM_INSTALLED_SERIAL_LOGIN_PASSED')
        self.assertIsNone(re.search(pattern, echo))
        for prefix in (b'\n', b'\r\n', b'\x1b[?2004l\r'):
            transcript = echo + prefix + b'RSHIM_INSTALLED_SERIAL_LOGIN_PASSED\r\n'
            self.assertIsNotNone(re.search(pattern, transcript))
        self.assertIsNone(re.search(pattern, b'\rRSHIM_INSTALLED_SERIAL_LOGIN_PASSED_PARTIAL'))


if __name__ == '__main__':
    unittest.main()
