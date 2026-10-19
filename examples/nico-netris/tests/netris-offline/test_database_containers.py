# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
from pathlib import Path
import runpy
import unittest

select = runpy.run_path(str(Path(__file__).with_name('database-containers.py')))['database_containers']


class DatabaseContainersTests(unittest.TestCase):
    def pod(self, owner, kind, container, namespace='netris-controller'):
        return {'metadata': {'name': owner + '-0', 'namespace': namespace,
                             'ownerReferences': [{'kind': kind, 'name': owner, 'controller': True}]},
                'spec': {'containers': [{'name': container}]}, 'status': {'phase': 'Running'}}

    def test_completed_sql_jobs_are_not_database_servers(self):
        server = self.pod('netris-controller-ha-mariadb-ha', 'StatefulSet', 'mariadb')
        job = self.pod('netris-controller-initdb-01-users', 'Job', 'mariadb')
        job['status']['phase'] = 'Succeeded'
        original = copy.deepcopy([server, job])
        self.assertEqual(list(select([server, job])), [(server, server['spec']['containers'][0])])
        self.assertEqual([server, job], original)

    def test_only_owned_database_statefulsets_are_selected(self):
        pods = [self.pod('netris-controller-ha-mariadb-ha', 'Job', 'mariadb'),
                self.pod('unrelated', 'StatefulSet', 'mariadb'),
                self.pod('netris-controller-ha-mongodb', 'StatefulSet', 'mongodb', 'other'),
                self.pod('netris-controller-ha-mariadb', 'StatefulSet', 'maxscale')]
        self.assertEqual(list(select(pods)), [(pods[-1], pods[-1]['spec']['containers'][0])])
