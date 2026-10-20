# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
import pathlib
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import os
import yaml
import importlib.util
import json

ROOT = pathlib.Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('ready', ROOT / 'nico-controller/build/check-ready.py')
ready = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ready)


class CertificateProbeTests(unittest.TestCase):
    def run_probe(self, *, active=False, completed=True, cert_age=60, service_age=60,
                  api='ok', refresh_restarts=False, initialized=True, boot='done', replicas=1, oob=True):
        vm = yaml.safe_load((ROOT / 'vm.yaml').read_text())['vms']['nico-netris-demo-nico']
        self.assertTrue(vm['wait_ready'])
        self.assertNotIn('probes', vm)
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            refresh = root / 'var/lib/vm/nico-cert-refresh'
            history = root / 'var/lib/vm/nico-last-cert-refresh'
            history.parent.mkdir(parents=True)
            if active:
                refresh.mkdir()
            if completed:
                history.mkdir()
            if initialized:
                for name in ('nico-initialized', 'nico-local-control-plane-prepared', 'nico-local-provisioned'):
                    (history.parent / name).touch()
            certs = root / 'var/snap/microk8s/current/certs'
            certs.mkdir(parents=True)
            for name in ('server.crt', 'front-proxy-client.crt'):
                path = certs / name
                path.write_text('test certificate')
                os.utime(path, (100 - cert_age, 100 - cert_age))
            (root / 'run').mkdir()
            (root / 'run/vm-nico-control-plane-ready').touch()
            (root / 'proc').mkdir()
            (root / 'proc/uptime').write_text('100 0')
            def run(argv, **kwargs):
                if argv[0] == 'systemctl':
                    return subprocess.CompletedProcess(argv, 0, str((100-service_age)*1000000), '')
                if argv[0] == 'cloud-init':
                    value = json.dumps({'status': boot})
                elif '--raw=/readyz' in argv:
                    if refresh_restarts:
                        refresh.mkdir()
                    if api == 'refused':
                        raise subprocess.CalledProcessError(1, argv, stderr='connection refused')
                    value = api
                elif 'deployments' in argv:
                    value = json.dumps({'items': [
                        {'metadata': {'namespace': ns, 'name': name, 'generation': 1},
                         'spec': {'replicas': replicas},
                         'status': {'observedGeneration': 1, 'readyReplicas': replicas,
                                    'updatedReplicas': replicas, 'availableReplicas': replicas}}
                        for ns, name in ready.EXPECTED]})
                elif argv[0] == 'ip':
                    value = json.dumps([{'addr_info': [{'local': '192.168.50.250', 'prefixlen': 24}]}] if oob else [])
                else:
                    self.fail('Unexpected probe command: ' + str(argv))
                return subprocess.CompletedProcess(argv, 0, value, '')
            with patch.object(ready, 'Path', side_effect=lambda value: root / value.lstrip('/')), \
                 patch('time.time', return_value=100), patch('subprocess.run', side_effect=run):
                ready.check()

    def test_stable_ready_controller_passes(self):
        self.run_probe()

    def test_active_refresh_and_missing_completion_fail(self):
        for kwargs in ({'active': True}, {'completed': False}):
            with self.subTest(kwargs=kwargs), self.assertRaisesRegex(RuntimeError, 'incomplete|history is missing'):
                self.run_probe(**kwargs)

    def test_recent_certificate_change_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'certificates changed'):
            self.run_probe(cert_age=5)

    def test_recent_service_restart_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'not been stable'):
            self.run_probe(service_age=5)

    def test_unavailable_api_fails(self):
        with self.assertRaises(subprocess.CalledProcessError):
            self.run_probe(api='refused')

    def test_non_ready_response_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'API is not ready'):
            self.run_probe(api='not ready')

    def test_refresh_restarting_during_probe_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'readiness changed'):
            self.run_probe(refresh_restarts=True)

    def test_incomplete_boot_with_healthy_api_fails(self):
        with self.assertRaisesRegex(RuntimeError, 'initialization is incomplete'):
            self.run_probe(initialized=False)

    def test_failed_cloud_init_is_not_readiness(self):
        with self.assertRaisesRegex(RuntimeError, 'cloud-init has not completed'):
            self.run_probe(boot='error')

    def test_zero_replica_discovery_is_not_ready(self):
        with self.assertRaisesRegex(RuntimeError, 'deployment is not ready'):
            self.run_probe(replicas=0)

    def test_missing_oob_address_is_not_ready(self):
        with self.assertRaisesRegex(RuntimeError, 'OOB address'):
            self.run_probe(oob=False)
