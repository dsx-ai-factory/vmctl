#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
import shlex
import shutil
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[4]
EXAMPLE = ROOT / 'examples/nico-local'


class RuntimeTopologyTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        import yaml
        environment = yaml.safe_load((EXAMPLE / 'vm.yaml').read_text())['vms']['nico-local-dpf-nico']['env']
        self.settings = {name: str(item['value']) for name, item in environment.items()
                         if 'value' in item}
        self.settings['NICO_LOCAL_HOST_ARCH'] = 'aarch64'

    def test_first_boot_applies_attachments_before_starting_apps(self):
        lab = ROOT / 'library/nico/lab/build'
        assets = self.directory / 'assets'
        assets.mkdir()
        shutil.copy(lab / 'attach-nico.sh', assets)
        shutil.copytree(lab / 'k8s', assets / 'k8s')
        shutil.copy(lab / 'k8s/dhcp-relay-dpf.yaml', assets / 'k8s/dhcp-relay.yaml')
        shutil.copy(lab / 'k8s/pxe-dpf-patch.json', assets / 'k8s/pxe-patch.json')
        settings = self.directory / 'environment'
        settings.write_text(''.join(f'{key}={shlex.quote(value)}\n'
                                   for key, value in self.settings.items()))
        mode = self.directory / 'mode'
        mode.write_text('dpf\n')
        calls = self.directory / 'calls'
        marker = self.directory / 'attachments'
        prepared = self.directory / 'prepared'
        ip = self.directory / 'ip'
        ip.write_text('#!/bin/sh\nexit "${FIXTURE_IP_STATUS:-0}"\n')
        ip.chmod(0o755)
        env = dict(os.environ, VM_NICO_ENVIRONMENT_FILE=str(settings),
            NICO_LOCAL_IMAGE_ATTACHMENTS_FILE=str(marker),
            NICO_LOCAL_PREPARED_MARKER=str(prepared),
            NICO_LOCAL_PROVISIONING_MODE_FILE=str(mode),
            NICO_LOCAL_RENDER_TEMPLATE=str(lab / 'render-template.py'),
            KUBECTL_BIN=str(Path(__file__).with_name('kubectl-fixture.py')),
            FIXTURE_CALLS=str(calls), PATH=str(self.directory) + ':' + os.environ['PATH'])
        script = ['sh', str(assets / 'attach-nico.sh')]
        # A stale marker from an older image cannot suppress runtime setup.
        marker.touch()
        subprocess.run(script + ['--prepare-control-plane'], env=env, check=True)
        self.assertTrue(prepared.exists())
        boot_calls = [json.loads(line) for line in calls.read_text().splitlines()]
        patches = [i for i, c in enumerate(boot_calls) if c['args'][0] == 'patch']
        starts = [i for i, c in enumerate(boot_calls) if '--replicas=1' in c['args']]
        self.assertTrue(patches)
        self.assertEqual(len(starts), 2)
        self.assertLess(max(patches), min(starts))
        relay = next(c['payload'] for c in boot_calls if 'kind: Deployment' in c['payload'])
        self.assertIn('replicas: 0', relay)
        self.assertIn('192.168.51.206', relay)
        prepared.unlink()
        calls.write_text('')
        result = subprocess.run(script + ['--prepare-control-plane'],
                                env=dict(env, FIXTURE_FAIL_PATCH='true'))
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(prepared.exists())
        self.assertFalse(any('--replicas=1' in json.loads(line)['args']
                             for line in calls.read_text().splitlines()))

    def test_dpf_sets_operator_and_repository_endpoints(self):
        calls = self.directory / 'endpoints.calls'
        env = dict(os.environ, **self.settings,
            NICO_LOCAL_KUBECTL_BIN=str(Path(__file__).with_name('kubectl-fixture.py')),
            NICO_LOCAL_ASSETS=str(ROOT / 'library/nico/lab/build'), FIXTURE_CALLS=str(calls))
        script = ['bash', str(ROOT / 'library/nico/lab/build/configure-dpf-endpoints.sh')]
        subprocess.run(script, env=env, check=True)
        commands = [json.loads(line) for line in calls.read_text().splitlines()]
        operator = next(c['args'] for c in commands if c['args'][:2] == ['patch', 'dpfoperatorconfig'])
        spec = json.loads(operator[operator.index('-p') + 1])['spec']
        self.assertEqual(spec['overrides'], {'kubernetesAPIServerVIP': '192.168.50.250',
                                            'kubernetesAPIServerPort': 16443})
        self.assertEqual(spec['provisioningController']['registry']['loadBalancerAddress'],
                         'http://192.168.50.250:30085')
        self.assertTrue(any('url: 192.168.49.250:32443/nico' in c['payload'] for c in commands))
        self.assertTrue(any('--iface=oob_net0' in ' '.join(c['args']) for c in commands))
        result = subprocess.run(script, env=dict(env, FIXTURE_FAIL_PATCH='true'))
        self.assertNotEqual(result.returncode, 0)


if __name__ == '__main__':
    unittest.main()
