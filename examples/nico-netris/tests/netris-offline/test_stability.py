# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
from pathlib import Path
import runpy
import unittest

snapshot = runpy.run_path(str(Path(__file__).with_name('stability.py')))['snapshot']


class StabilityTests(unittest.TestCase):
    def pod(self):
        return {'metadata': {'namespace': 'netris-controller', 'name': 'monitor', 'uid': 'original'},
                'status': {'phase': 'Running', 'containerStatuses': [
                    {'name': 'monitor', 'ready': True, 'restartCount': 0}]}}

    def test_ready_snapshot_detects_restart_and_replacement(self):
        pod = self.pod()
        baseline = snapshot([pod])
        restarted = copy.deepcopy(pod)
        restarted['status']['containerStatuses'][0]['restartCount'] = 1
        self.assertNotEqual(snapshot([restarted]), baseline)
        replaced = copy.deepcopy(pod)
        replaced['metadata']['uid'] = 'replacement'
        self.assertNotEqual(snapshot([replaced]), baseline)

    def test_unready_and_terminating_pods_fail(self):
        pod = self.pod()
        pod['status']['containerStatuses'][0]['ready'] = False
        with self.assertRaisesRegex(ValueError, 'lost readiness'):
            snapshot([pod])
        pod = self.pod()
        pod['metadata']['deletionTimestamp'] = 'test'
        with self.assertRaisesRegex(ValueError, 'lost readiness'):
            snapshot([pod])

    def test_completed_jobs_are_ignored_but_empty_cluster_fails(self):
        job = self.pod()
        job['status']['phase'] = 'Succeeded'
        self.assertEqual(snapshot([self.pod(), job]), snapshot([self.pod()]))
        with self.assertRaisesRegex(ValueError, 'no running pods'):
            snapshot([job])
