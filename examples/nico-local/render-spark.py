#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Render the three-host native DOCA topology measured on Spark."""
import runpy
from pathlib import Path
import sys
import yaml

EXAMPLE = Path(__file__).resolve().parent


def render():
    stack = runpy.run_path(str(EXAMPLE / 'render-stack.py'))['render'](3, native_arm=True)
    control = stack['vms']['nico-local-dpf-nico']
    control.update(cpus=16, memory_mib=32768)
    for number in range(1, 4):
        host = stack['vms'][f'nico-local-dpf-host-{number}']
        host.update(cpus=1, memory_mib=8192, cpu_model='host',
                    firmware=str(EXAMPLE / 'host/build/output/host-firmware.fd'))
        # This profile reproduces the tenant dataplane lab, without nested VMs.
        host.pop('machine_type', None)
        host['depends_on'].append(f'nico-local-dpf-dpu-{number}')
        dpu = stack['vms'][f'nico-local-dpf-dpu-{number}']
        dpu.update(cpus=8, memory_mib=12288, accelerator='kvm', cpu_model='host')
    return stack


if __name__ == '__main__':
    try:
        yaml.safe_dump(render(), sys.stdout, sort_keys=False)
    except (OSError, ValueError, KeyError, yaml.YAMLError) as error:
        print(f'cannot render Spark topology: {error}', file=sys.stderr)
        sys.exit(1)
