#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run the maintained tenant allocation and NFS isolation flow with a runtime plan."""
import argparse
import json
from pathlib import Path
from common import HERE, check_client, entry, guest, module


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('plan', help='Runtime JSON plan described in tenant-flow.md')
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    parser.add_argument('--netris-vm', default='nico-netris-demo-netris')
    parser.add_argument('--nico-api', default='http://127.0.0.1:19388/v2/org/ncx/nico')
    parser.add_argument('--nico-keycloak', default='http://127.0.0.1:19082')
    args = parser.parse_args()
    check_client()
    demo = module('demo', HERE / 'run-demo.py')
    flow = module('flow', HERE / 'tenant-flow.py')
    args.tenant_flow = args.plan
    routes = module('tenant_routes', Path(__file__).with_name('02_tenant_routes.py'))
    routes.configure(args.nico_vm, json.loads(Path(args.plan).read_text()),
        lambda method, path: demo.nico_request(args.nico_api, args.nico_keycloak, method, path))
    def prepare_vni(vni):
        if type(vni) is not int or not 1 <= vni <= 16777215:
            raise ValueError('Invalid Netris-assigned VNI')
        source = Path(__file__).with_name('nico_vni_pool_guest.py').read_text()
        print('Preparing NICo VNI pool for Netris-assigned VNI ' + str(vni), flush=True)
        print(guest(args.nico_vm, ['python3', '-'], input='PROBE_VNI = ' + str(vni) + '\n' + source,
                    timeout=600), end='', flush=True)
    print(flow.run(demo, args, prepare_vni=prepare_vni), flush=True)



if __name__ == '__main__':
    entry(main)
