#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Pass the rendered control-plane topology to its image build."""
import argparse
import json
import os
from pathlib import Path
import sys

import yaml


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('stack')
    parser.add_argument('destination')
    args = parser.parse_args()
    try:
        stack = yaml.safe_load(Path(args.stack).read_text())
        environment = stack['vms']['nico-local-dpf-nico']['env']
        topology = {}
        for name, item in environment.items():
            if not (name.startswith(('NICO_SITE_', 'NICO_DPF_', 'NICO_LOCAL_'))
                    or name == 'NICO_OOB_MAC'):
                continue
            if 'value' in item:
                topology[name] = str(item['value'])
            elif item == {'valueFrom': {'env': 'NICO_LOCAL_HOST_ARCH'}}:
                topology[name] = os.environ['NICO_LOCAL_HOST_ARCH']
            else:
                raise ValueError(f'{name} requires a literal build-time value')
        if not topology:
            raise ValueError('control-plane topology is empty')
        Path(args.destination).write_text(json.dumps(topology, sort_keys=True, indent=2) + '\n')
    except (OSError, ValueError, KeyError, TypeError, yaml.YAMLError) as error:
        print(f'cannot export control-plane topology\n  system error: {error}', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
