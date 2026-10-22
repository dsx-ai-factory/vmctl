#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Wait for queued SF renames before the old DPF bootstrap queries names."""
import os
import subprocess
import sys


def main(args):
    subprocess.run(['/usr/bin/udevadm', 'settle', '--timeout=60'], check=True)
    os.execv('/sbin/mlnx-sf', ['/sbin/mlnx-sf', *args])


if __name__ == '__main__':
    main(sys.argv[1:])
