#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
import os
import shlex
import shutil
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[4]
EXAMPLE = ROOT / 'examples/nico-local-dpf'
spec = importlib.util.spec_from_file_location('topology', ROOT / 'library/nico/lab/image-topology.py')
topology = importlib.util.module_from_spec(spec)
spec.loader.exec_module(topology)


class ImageTopologyTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.source = self.directory / 'input.json'
        self.destination = self.directory / 'baked.json'
        subprocess.run(['python3', str(EXAMPLE / 'export-topology.py'),
                        str(EXAMPLE / 'vm.yaml'), str(self.source)], check=True,
                       env=dict(os.environ, NICO_LOCAL_HOST_ARCH='aarch64'))
        self.settings = topology.read_topology(self.source)

    def test_export_matches_service_network(self):
        self.assertEqual(self.settings['NICO_SITE_API_VIP'], '192.168.51.221')
        self.assertEqual(self.settings['NICO_SITE_UNBOUND_VIP'], '192.168.51.206')
        self.assertEqual(self.settings['NICO_SITE_FABRIC_PREFIX'], '10.123.0.0/24')
        self.assertNotIn('NICO_ADMIN_MAC', self.settings)
        self.assertNotIn('NICO_CONFIGURE_TOPOLOGY', self.settings)

    def test_bake_applies_before_restart_and_records_only_after_readiness(self):
        calls = []
        real_run = subprocess.run

        def run(command, **kwargs):
            self.assertFalse(self.destination.exists())
            calls.append(command)
            if len(calls) == 1:
                environment = kwargs['env']
                self.assertEqual(environment['VM_NICO_DEFER_APPLICATION_START'], 'false')
                # Execute the generated assignments to verify their shell encoding.
                result = real_run(['sh', '-c',
                    '. "$1"; printf "%s" "$NICO_SITE_API_VIP"',
                    'test', environment['VM_NICO_ENVIRONMENT_FILE']],
                    text=True, capture_output=True, check=True)
                self.assertEqual(result.stdout, '192.168.51.221')

        with patch.object(topology.subprocess, 'run', side_effect=run):
            topology.bake(self.source, self.destination, {})
        self.assertEqual(calls[0], ['/usr/local/libexec/vm-nico-configure-topology'])
        self.assertEqual(calls[1][-2:], ['restart', 'deployment/nico-unbound'])
        self.assertEqual(calls[2][-3:], ['status', 'deployment/nico-unbound', '--timeout=5m'])
        self.assertEqual(json.loads(self.destination.read_text()), self.settings)

    def test_failure_never_marks_topology_baked(self):
        for failing_call in (1, 2, 3):
            count = 0

            def run(command, **kwargs):
                nonlocal count
                count += 1
                if count == failing_call:
                    raise subprocess.CalledProcessError(7, command)

            with patch.object(topology.subprocess, 'run', side_effect=run):
                with self.assertRaises(subprocess.CalledProcessError):
                    topology.bake(self.source, self.destination, {})
            self.assertFalse(self.destination.exists())

    def test_boot_accepts_same_topology_and_rejects_drift(self):
        topology.validate(self.settings, dict(self.settings, NICO_ADMIN_MAC='runtime'))
        for change in ({'NICO_SITE_API_VIP': '192.168.49.221'},
                       {'NICO_DPF_SERVICE_REGISTRY': 'different'},
                       {'NICO_LOCAL_PXE_ADMIN_ORIGIN': 'http://wrong'},
                       {'NICO_LOCAL_HOST_COUNT': '4'},
                       {'NICO_SITE_NEW_SETTING': 'value'}):
            with self.assertRaisesRegex(ValueError, 'rebuild the lab image'):
                topology.validate(self.settings, dict(self.settings, **change))
        with self.assertRaisesRegex(ValueError, 'NICO_SITE_API_VIP'):
            topology.validate(self.settings, {})

    def test_stage_passes_build_inputs_and_propagates_failure(self):
        mode = self.directory / 'mode'
        mode.write_text('dpf\n')
        env = {'NICO_LOCAL_PROVISIONING_MODE_FILE': str(mode)}
        calls = []

        def run(command, **kwargs):
            calls.append(command)
            self.assertEqual(kwargs['env']['NICO_LOCAL_HOST_ARCH'], 'aarch64')
            self.assertIn('NICO_LOCAL_PXE_ADMIN_ORIGIN=',
                          Path(kwargs['env']['VM_NICO_ENVIRONMENT_FILE']).read_text())

        with patch.object(topology.subprocess, 'run', side_effect=run):
            topology.stage(self.source, env)
        self.assertEqual(calls[0][-1], '/usr/local/libexec/nico-local-configure-dpf-endpoints')
        self.assertEqual(calls[1][-1], '--image-build')
        with patch.object(topology.subprocess, 'run', side_effect=subprocess.CalledProcessError(8, 'stage')):
            with self.assertRaises(subprocess.CalledProcessError):
                topology.stage(self.source, env)

    def test_image_attachments_are_stopped_and_runtime_does_not_rewrite(self):
        lab = ROOT / 'library/nico/lab'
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
        # A builder has no real VM bridges; no application may be started.
        subprocess.run(script + ['--image-build'], env=dict(env, FIXTURE_IP_STATUS='42'), check=True)
        self.assertTrue(marker.exists())
        self.assertFalse(prepared.exists())
        build_calls = [json.loads(line) for line in calls.read_text().splitlines()]
        self.assertTrue(any(c['args'][0] == 'patch' for c in build_calls))
        self.assertFalse(any('--replicas=1' in c['args'] for c in build_calls))
        relay = next(c['payload'] for c in build_calls if 'kind: Deployment' in c['payload'])
        self.assertIn('replicas: 0', relay)
        self.assertIn('192.168.51.206', relay)
        calls.write_text('')
        subprocess.run(script + ['--prepare-control-plane'], env=env, check=True)
        self.assertTrue(prepared.exists())
        boot_calls = [json.loads(line) for line in calls.read_text().splitlines()]
        self.assertFalse(any(c['args'][0] in ('patch', 'apply', 'annotate', 'delete') for c in boot_calls))
        self.assertEqual(sum('--replicas=1' in c['args'] for c in boot_calls), 2)
        # A failed patch cannot create the marker that bypasses boot setup.
        marker.unlink()
        result = subprocess.run(script + ['--image-build'], env=dict(env, FIXTURE_FAIL_PATCH='true'))
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(marker.exists())

    def test_dpf_build_sets_operator_and_repository_endpoints(self):
        calls = self.directory / 'endpoints.calls'
        env = dict(os.environ, **self.settings,
            NICO_LOCAL_KUBECTL_BIN=str(Path(__file__).with_name('kubectl-fixture.py')),
            NICO_LOCAL_ASSETS=str(ROOT / 'library/nico/lab'), FIXTURE_CALLS=str(calls))
        script = ['bash', str(ROOT / 'library/nico/lab/configure-dpf-endpoints.sh')]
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
