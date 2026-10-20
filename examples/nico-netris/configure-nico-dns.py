#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Compatibility entrypoint for the shared NICo controller startup helper."""
from pathlib import Path
import runpy
import sys

if __name__ == '__main__':
    if not any(arg == '--machine' or arg.startswith('--machine=') for arg in sys.argv[1:]):
        sys.argv.extend(['--machine', 'nico-netris-demo-nico'])
    runpy.run_path(str(Path(__file__).resolve().parent.parent / 'nico-local/configure-controller.py'),
                  run_name='__main__')
