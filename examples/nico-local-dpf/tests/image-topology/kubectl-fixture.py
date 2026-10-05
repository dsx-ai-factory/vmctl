#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import sys

args = sys.argv[1:]
if args[:1] == ['--kubeconfig']:
    args = args[2:]
payload = sys.stdin.read() if args[0] == 'apply' and args[-1] == '-' else ''
with Path(os.environ['FIXTURE_CALLS']).open('a') as log:
    log.write(json.dumps({'args': args, 'payload': payload}) + '\n')
if os.environ.get('FIXTURE_FAIL_PATCH') == 'true' and args[0] == 'patch':
    sys.exit(23)
site = 'allow_insecure_discovery = false\n[prefixes]\nprefix = "192.168.50.0/24"\n'
if args[0] in ('apply', 'patch', 'scale', 'delete', 'annotate', 'rollout'):
    pass
elif args[:2] == ['get', 'crd']:
    pass
elif args[:3] == ['get', 'configmap', 'nico-api-site-config-files']:
    print(json.dumps({'data': {'nico-api-site-config.toml': site}}) if args[-1] == 'json' else site)
elif args[:3] == ['get', 'configmap', 'nico-pxe-env-config']:
    print(json.dumps({'data': {}}) if args[-1] == 'json' else '')
elif args[:3] == ['get', 'configmap', 'nico-dhcp-config']:
    print(json.dumps({'data': {'kea_config.json': json.dumps({'Dhcp4': {'interfaces-config': {}}})}}))
elif args[:2] == ['get', 'service']:
    print('30085')
elif args[:2] == ['get', 'dpfoperatorconfigs']:
    print('{"items":[{"metadata":{"name":"dpfoperatorconfig"}}]}')
elif args[:3] == ['get', 'deployment', 'dpf-provisioning-controller-manager']:
    print(json.dumps({'spec': {'template': {'spec': {'containers': [{'args': [
        '--bfb-registry-load-balancer-address=http://192.168.50.250:30085',
        '--dms-pod-envs=KUBERNETES_SERVICE_HOST=192.168.50.250,KUBERNETES_SERVICE_PORT=16443',
    ]}]}}}}))
elif args[:2] == ['get', 'deployment']:
    print('registry.test/nico:fixture')
elif args[:2] == ['get', 'pods']:
    print(json.dumps({'items': [{'metadata': {'name': 'fixture', 'creationTimestamp': 'now'},
        'status': {'phase': 'Running', 'conditions': [{'type': 'Ready', 'status': 'True'}]}}]}))
elif args[:2] == ['get', 'pod']:
    print('[{},{}]')
else:
    sys.exit('unexpected fixture command: ' + ' '.join(args))
