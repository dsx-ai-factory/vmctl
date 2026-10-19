# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / 'netris-controller/build/ready.sh'


def pod(name, phase='Running', ready=True):
    return {'metadata': {'name': name}, 'status': {'phase': phase, 'containerStatuses': [{'ready': ready}]}}


class ControllerReadinessTests(unittest.TestCase):
    def check(self, pods, available=1):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            marker = root / 'installed'
            marker.touch()
            hostname = root / 'hostname'
            hostname.write_text('netris.test\n')
            for name, content in {
                'systemctl': '#!/bin/sh\nexit 0\n',
                'kubectl': '#!/bin/sh\ncase "$*" in *"get deployment"*) echo "$DEPLOYMENTS";; *"get pods"*) echo "$PODS";; *) exit 70;; esac\n',
                'curl': '#!/bin/sh\ntouch "$HTTPS_CHECKED"\n',
            }.items():
                path = root / name
                path.write_text(content)
                path.chmod(0o755)
            script = SCRIPT.read_text().replace('/var/lib/netris-bootstrap/installed', str(marker)).replace('/var/lib/netris-bootstrap/hostname', str(hostname))
            environment = dict(os.environ, PATH=str(root) + ':' + os.environ['PATH'],
                               PODS=json.dumps({'items': pods}),
                               DEPLOYMENTS=json.dumps({'items': [{'spec': {'replicas': 1}, 'status': {'availableReplicas': available}}]}),
                               HTTPS_CHECKED=str(root / 'https'))
            result = subprocess.run(['bash', '-c', script], env=environment, capture_output=True, text=True, timeout=5)
            return result, (root / 'https').exists()

    def test_ready_workloads_and_completed_jobs_pass(self):
        result, https = self.check([pod('backend'), pod('graphite'), pod('helm', phase='Succeeded', ready=False)])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(https)

    def test_available_deployments_cannot_hide_unready_graphite(self):
        result, https = self.check([pod('backend'), pod('graphite', ready=False)])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('graphite', result.stderr)
        self.assertFalse(https)

    def test_running_pod_without_container_status_is_not_ready(self):
        candidate = pod('database')
        del candidate['status']['containerStatuses']
        self.assertNotEqual(self.check([candidate])[0].returncode, 0)

    def test_pending_or_terminating_pod_is_not_ready(self):
        candidates = [pod('database', phase='Pending')]
        terminating = pod('old-backend')
        terminating['metadata']['deletionTimestamp'] = '2026-10-14T00:00:00Z'
        candidates.append(terminating)
        for candidate in candidates:
            with self.subTest(pod=candidate):
                self.assertNotEqual(self.check([candidate])[0].returncode, 0)

    def test_empty_cluster_is_not_ready(self):
        self.assertNotEqual(self.check([])[0].returncode, 0)

    def test_unavailable_deployment_still_fails(self):
        self.assertNotEqual(self.check([pod('backend')], available=0)[0].returncode, 0)
