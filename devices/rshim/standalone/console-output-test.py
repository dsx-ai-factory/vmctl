#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import unittest

from console_output import verify_fragmented_output


class ConsoleOutputTest(unittest.TestCase):
    def setUp(self):
        self.payload = ''.join(f'UART_FRAGMENT_{i:04d}_0123456789abcdef\r\n' for i in range(320))

    def test_real_shell_integration_prefix_does_not_hide_first_line(self):
        # Ubuntu 26.04's systemd shell integration writes OSC 3008 immediately
        # before output, without another line boundary after the ESC terminator.
        output = '\x1b]3008;start=uuid;user=rshimdebug;type=command\x1b\\' + self.payload
        self.assertEqual(verify_fragmented_output(output), len(self.payload))

    def test_missing_changed_or_reordered_bytes_are_rejected(self):
        for output in (self.payload[1:], self.payload.replace('0042', '0043'),
                       self.payload.replace('0123456789abcdef', '0123456789abcdeg', 1)):
            with self.assertRaises(ValueError):
                verify_fragmented_output(output)

    def test_command_echo_cannot_satisfy_output_check(self):
        with self.assertRaises(ValueError):
            verify_fragmented_output('data="UART_FRAGMENT_%04d_0123456789abcdef\\n" % i\r\n')


if __name__ == '__main__':
    unittest.main()
