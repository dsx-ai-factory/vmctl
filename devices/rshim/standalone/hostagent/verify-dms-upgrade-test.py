#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location('upgrade', pathlib.Path(__file__).with_name('verify-dms-upgrade.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def pods(version):
    document = {'items': [{
        'metadata': {'uid': node + version},
        'spec': {'nodeName': node, 'containers': [
            {'name': name, 'image': 'registry/' + name + ':' + version}
            for name in ['hostagent', 'dms']], 'initContainers': [
                {'name': 'rshim', 'image': 'registry/rshim:' + version, 'restartPolicy': 'Always'}]},
        'status': {'phase': 'Running', 'containerStatuses': [
            {'name': name, 'ready': True, 'imageID': 'sha256:' + name + version}
            for name in ['hostagent', 'dms']], 'initContainerStatuses': [
                {'name': 'rshim', 'ready': True, 'imageID': 'sha256:rshim' + version}]},
    } for node in sorted(module.NODES)]}
    if version == 'v25.10.1':
        for pod in document['items']:
            del pod['spec']['initContainers']
            del pod['status']['initContainerStatuses']
            pod['spec']['containers'][1]['args'] = ['rshim --force && /hostagent rundms']
    return document


class UpgradeEvidenceTest(unittest.TestCase):
    def setUp(self):
        self.before, self.after = pods('v25.10.1'), pods('v26.4.0')

    def verify(self):
        return module.verify(self.before, self.after, 'v25.10.1', 'v26.4.0')

    def test_both_hosts_have_new_ready_pods_and_new_image_content(self):
        self.assertEqual(set(self.verify()['after']), module.NODES)

    def test_empty_or_partial_pod_list_cannot_pass(self):
        for count in [0, 1]:
            self.after['items'] = pods('v26.4.0')['items'][:count]
            with self.assertRaisesRegex(ValueError, 'both'):
                self.verify()

    def test_duplicate_host_cannot_stand_in_for_second_host(self):
        self.after['items'][1]['spec']['nodeName'] = 'worker1'
        with self.assertRaisesRegex(ValueError, 'duplicate'):
            self.verify()

    def test_new_image_tag_without_new_running_content_cannot_pass(self):
        self.after['items'][0]['status']['containerStatuses'][0]['imageID'] = self.before['items'][0]['status']['containerStatuses'][0]['imageID']
        with self.assertRaisesRegex(ValueError, 'image ID did not change'):
            self.verify()

    def test_unreplaced_pod_cannot_pass(self):
        self.after['items'][0]['metadata']['uid'] = self.before['items'][0]['metadata']['uid']
        with self.assertRaisesRegex(ValueError, 'UID did not change'):
            self.verify()

    def test_unready_container_cannot_pass(self):
        self.after['items'][0]['status']['containerStatuses'][0]['ready'] = False
        with self.assertRaisesRegex(ValueError, 'readiness'):
            self.verify()

    def test_unupgraded_rshim_sidecar_cannot_pass(self):
        self.after['items'][0]['status']['initContainerStatuses'][0]['imageID'] = self.before['items'][0]['status']['containerStatuses'][1]['imageID']
        with self.assertRaisesRegex(ValueError, 'rshim: running image ID did not change'):
            self.verify()

    def test_previous_release_runs_rshim_from_the_dms_image(self):
        result = self.verify()
        for node in module.NODES:
            self.assertEqual(result['before'][node]['images']['rshim'], result['before'][node]['images']['dms'])
            self.assertEqual(result['before'][node]['rshim_container'], 'dms')
            self.assertEqual(result['after'][node]['rshim_container'], 'rshim')

    def test_missing_old_rshim_launch_is_rejected(self):
        self.before['items'][0]['spec']['containers'][1]['args'] = ['/hostagent rundms']
        with self.assertRaisesRegex(ValueError, 'bundled RShim'):
            self.verify()


if __name__ == '__main__':
    unittest.main()
