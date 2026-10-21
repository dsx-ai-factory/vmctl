#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Remove the old DPF template's unsupported cloud-init debug block."""
import pathlib


def normalize(text):
    block = '\ndebug:\n  verbose: true\n'
    if text.count(block) != 1 or text.count('\ndebug:') != 1:
        raise ValueError('expected exactly one legacy debug block in generated cloud-config')
    return text.replace(block, '\n', 1)


if __name__ == '__main__':
    path = pathlib.Path('/var/lib/cloud/seed/nocloud-net/user-data')
    path.write_bytes(normalize(path.read_bytes().decode()).encode())
