#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Render the runtime topology review and native DOCA build specification."""
import json
from pathlib import Path
import sys

import yaml


def render(destination):
    example = Path(__file__).resolve().parents[2] / 'nico-local'
    stack = yaml.safe_load((Path(__file__).resolve().parents[1] / 'vm.yaml').read_text())
    environment = stack['vms']['nico-netris-demo-nico']['env']
    topology = {}
    for name, item in environment.items():
        if not (name.startswith(('NICO_SITE_', 'NICO_DPF_', 'NICO_LOCAL_')) or name == 'NICO_OOB_MAC'):
            continue
        if 'value' in item:
            topology[name] = str(item['value'])
        elif item == {'valueFrom': {'env': 'NICO_LOCAL_HOST_ARCH'}}:
            topology[name] = 'aarch64'
        else:
            raise ValueError(f'{name} has no supported build-time value')
    if topology['NICO_LOCAL_HOST_COUNT'] != '2':
        raise ValueError('controller image must contain exactly two systems')
    flavor = yaml.safe_load((example / 'flavors/doca-on-v1.yaml').read_text())['spec']
    destination.mkdir(parents=True, exist_ok=True)
    for name, value in [('topology.json', topology), ('native-doca-spec.json', flavor)]:
        (destination / name).write_text(json.dumps(value, sort_keys=True, indent=2) + '\n')


if __name__ == '__main__':
    try:
        if len(sys.argv) != 2:
            raise ValueError('usage: render-inputs.py OUTPUT_DIRECTORY')
        render(Path(sys.argv[1]))
    except (KeyError, ValueError, OSError, yaml.YAMLError) as error:
        print(f'Cannot render NICo controller inputs: {error}', file=sys.stderr)
        sys.exit(1)
