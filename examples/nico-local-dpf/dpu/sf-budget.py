#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Compare NICo's service endpoints with its selected DPU flavor's SF budget."""
from collections import Counter
import json
import sys


def calculate(deployment, flavor):
    if deployment['spec']['dpus']['flavor'] != flavor['metadata']['name']:
        raise ValueError('DPU flavor does not match the selected deployment')
    capacities = {int(parameter.split('=', 1)[1])
                  for device in flavor['spec']['nvconfig']
                  for parameter in device['parameters']
                  if parameter.startswith('PF_TOTAL_SF=')}
    if len(capacities) != 1 or next(iter(capacities)) <= 0:
        raise ValueError('Expected one positive PF_TOTAL_SF value in the selected flavor')
    endpoints = set()
    for switch in deployment['spec']['serviceChains']['switches']:
        for port in switch['ports']:
            if 'service' not in port:
                continue
            service = port['service']
            name, interface = service['name'], service['interface']
            if name not in deployment['spec']['services'] or not isinstance(interface, str) or not interface:
                raise ValueError('Service chain refers to an unknown service or empty interface')
            endpoints.add((name, interface))
    if not endpoints:
        raise ValueError('No SF service endpoints found in the selected deployment')
    configured = capacities.pop()
    required = len(endpoints)
    if required > configured:
        raise ValueError(f'Service endpoints need {required} SFs per DPU; selected flavor configures {configured}')
    return {'required': required, 'configured': configured,
            'services': dict(sorted(Counter(name for name, _ in endpoints).items()))}


def main():
    request = json.load(sys.stdin)
    result = calculate(request['deployment'], request['flavor'])
    print(json.dumps(result))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError) as error:
        print(f'Cannot validate the DPU SF budget\n  system error: {error}\n'
              '  hint: align the NICo topology, selected DPU flavor, and device capacity before provisioning',
              file=sys.stderr)
        sys.exit(1)
