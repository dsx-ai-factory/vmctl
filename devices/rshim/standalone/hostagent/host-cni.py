#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Wrap the existing primary CNI without creating another IPAM allocation pool."""
import json
import pathlib
import sys


def multus_config(primary):
    if not primary.get('name') or not primary.get('plugins'):
        raise ValueError('primary CNI must have its existing network name and plugins')
    return {
        'name': 'multus-cni-network', 'type': 'multus', 'cniVersion': '0.3.1',
        'capabilities': {'portMappings': True}, 'delegates': [primary],
        'kubeconfig': '/etc/cni/net.d/multus.d/multus.kubeconfig',
    }


if __name__ == '__main__':
    primary = json.loads(pathlib.Path(sys.argv[1]).read_text())
    # JSON is also a Helm values document; no YAML dependency is needed.
    print(json.dumps({'multusDaemonConfig': {'daemonConfigJson': json.dumps(multus_config(primary))}}))
