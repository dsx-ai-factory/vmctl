# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check the exact diagnostic payload independently of terminal decorations."""


def verify_fragmented_output(output):
    expected = ''.join(f'UART_FRAGMENT_{i:04d}_0123456789abcdef\r\n' for i in range(320))
    if output.count(expected) != 1:
        raise ValueError('fragmented UART output is incomplete or changed')
    return len(expected)
