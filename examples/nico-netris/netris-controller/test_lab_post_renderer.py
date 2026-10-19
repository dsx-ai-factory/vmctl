# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import configparser
import importlib.util
import io
from unittest.mock import patch
import yaml
from pathlib import Path
import unittest
spec = importlib.util.spec_from_file_location('renderer', (Path(__file__).parent / 'build').joinpath('lab-post-renderer.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

class RendererTests(unittest.TestCase):
    def test_backup_volume_gets_a_consumer_before_scheduled_backup(self):
        name = 'netris-controller-ha-mongodb-backup-0'
        pvc = {'apiVersion': 'v1', 'kind': 'PersistentVolumeClaim',
               'metadata': {'name': name, 'labels': {'netris.io/component': 'mongodb-backup'}},
               'spec': {'storageClassName': 'local-path'}}
        cron = {'apiVersion': 'batch/v1', 'kind': 'CronJob', 'metadata': {'name': name},
                'spec': {'schedule': '0 */12 * * *', 'jobTemplate': {'spec': {'template': {'spec': {
                    'nodeSelector': {'kubernetes.io/hostname': 'test-controller'},
                    'volumes': [{'name': 'backup', 'persistentVolumeClaim': {'claimName': name}}],
                    'containers': [{'name': 'backup', 'command': ['vendor-backup-command']}]
                }}}}}}
        docs = self.documents() + [pvc, cron]
        original = copy.deepcopy(docs)
        output = m.render(docs)
        job = next(d for d in output if d['kind'] == 'Job')
        self.assertEqual(job['metadata']['name'], name + '-bind')
        pod = job['spec']['template']['spec']
        self.assertEqual(pod['nodeSelector'], {'kubernetes.io/hostname': 'test-controller'})
        self.assertEqual(pod['volumes'][0]['persistentVolumeClaim']['claimName'], name)
        self.assertTrue(pod['containers'][0]['volumeMounts'][0]['readOnly'])
        self.assertEqual(pod['containers'][0]['image'], 'alpine:3.18')
        self.assertFalse(pod['automountServiceAccountToken'])
        self.assertEqual(output[2:4], original[2:4])
        self.assertEqual(docs, original)
        self.assertEqual(m.render(output), output)

    def monitor(self):
        name = 'netris-controller-ha-self-monitoring-ha'
        return {'apiVersion': 'apps/v1', 'kind': 'Deployment', 'metadata': {'name': name},
                'spec': {'template': {'spec': {'containers': [{'name': name,
                    'image': 'docker.io/netrisai/controller-telescope-client:4.11.0-003',
                    'command': ['/app/servicebin', '--config', 'config/netris.conf', '--plugins', 'plugins-ha.conf'],
                    'volumeMounts': [{'name': 'credentials', 'mountPath': '/app/config/'}]}],
                    'volumes': [{'name': 'credentials', 'emptyDir': {}}]}}}}

    def test_monitor_retains_every_vendor_check_and_credentials(self):
        docs = self.documents() + [self.monitor()]
        original = copy.deepcopy(docs)
        output = m.render(docs)
        config = next(d for d in output if d['kind'] == 'ConfigMap')
        actual = configparser.ConfigParser(interpolation=None)
        actual.read_string(config['data']['plugins-ha.conf'])
        vendor = configparser.ConfigParser(interpolation=None)
        vendor.read(Path(__file__).with_name('testdata') / 'monitor-plugins-vendor.conf')
        self.assertEqual(actual.sections(), vendor.sections())
        starts = set()
        for section in vendor.sections():
            for key, value in vendor[section].items():
                if section.startswith('check') and key in ('interval', 'timeout'):
                    continue
                self.assertEqual(actual[section][key], value)
            if section.startswith('check'):
                self.assertGreaterEqual(int(actual[section]['timeout']), 60)
                parts = actual[section]['interval'].split()
                self.assertEqual(parts[1:], ['*/2', '*', '*', '*', '*'])
                starts.add(parts[0])
        self.assertEqual(len(starts), 15)
        pod = output[2]['spec']['template']['spec']
        container = pod['containers'][0]
        self.assertEqual(container['command'], original[2]['spec']['template']['spec']['containers'][0]['command'])
        self.assertIn({'name': 'credentials', 'mountPath': '/app/config/'}, container['volumeMounts'])
        self.assertIn({'name': 'lab-monitor-checks', 'mountPath': '/app/plugins-ha.conf',
                       'subPath': 'plugins-ha.conf', 'readOnly': True}, container['volumeMounts'])
        self.assertEqual(docs, original)
        self.assertEqual(m.render(output), output)

    def test_monitor_unknown_image_fails(self):
        monitor = self.monitor()
        monitor['spec']['template']['spec']['containers'][0]['image'] = 'unknown:latest'
        with self.assertRaises(ValueError):
            m.render(self.documents() + [monitor])

    def test_monitor_accepts_vendor_short_image_reference(self):
        monitor = self.monitor()
        monitor['spec']['template']['spec']['containers'][0]['image'] = 'netrisai/controller-telescope-client:4.11.0-003'
        self.assertTrue(any(d['kind'] == 'ConfigMap' for d in m.render(self.documents() + [monitor])))

    def backend(self):
        probe = {'httpGet': {'path': '/health/', 'port': 'http'}, 'timeoutSeconds': 1}
        return {'apiVersion': 'apps/v1', 'kind': 'Deployment',
                'metadata': {'name': 'netris-controller-ha-web-service-backend'},
                'spec': {'template': {'spec': {'containers': [{
                    'name': 'netris-controller-ha-web-service-backend',
                    'livenessProbe': copy.deepcopy(probe),
                    'readinessProbe': copy.deepcopy(probe), 'resources': {}}]}}}}

    def test_backend_startup_retains_http_checks_and_input(self):
        docs = self.documents() + [self.backend()]
        original = copy.deepcopy(docs)
        output = m.render(docs)
        container = output[-1]['spec']['template']['spec']['containers'][0]
        self.assertEqual(container['startupProbe']['httpGet'], {'path': '/health/', 'port': 'http'})
        self.assertGreaterEqual(container['startupProbe']['failureThreshold'] * container['startupProbe']['periodSeconds'], 600)
        for key in ('startupProbe', 'livenessProbe', 'readinessProbe'):
            self.assertGreaterEqual(container[key]['timeoutSeconds'], 10)
        self.assertEqual(container['resources'], {})
        self.assertEqual(docs, original)
        self.assertEqual(m.render(output), output)

    def test_backend_longer_budget_is_preserved(self):
        backend = self.backend()
        container = backend['spec']['template']['spec']['containers'][0]
        container['startupProbe'] = {'httpGet': {'path': '/health/', 'port': 'http'},
                                     'failureThreshold': 120, 'periodSeconds': 20, 'timeoutSeconds': 30}
        output = m.render(self.documents() + [backend])
        self.assertEqual(output[-1]['spec']['template']['spec']['containers'][0]['startupProbe'], container['startupProbe'])

    def test_backend_missing_http_health_check_fails(self):
        backend = self.backend()
        del backend['spec']['template']['spec']['containers'][0]['livenessProbe']['httpGet']
        with self.assertRaises(ValueError):
            m.render(self.documents() + [backend])

    def documents(self):
        return [{'apiVersion': 'k8s.mariadb.com/v1alpha1', 'kind': kind,
                 'metadata': {'name': name}, 'spec': {'replicas': 1}}
                for kind, name in [('MariaDB', 'netris-controller-ha-mariadb-ha'),
                                   ('MaxScale', 'netris-controller-ha-mariadb')]]
    def test_grace_keeps_database_checks_and_other_resources(self):
        docs=self.documents()
        docs[0]['spec']['startupProbe']={'exec': {'command': ['database-health-check']}}
        docs.append({'kind':'Secret','metadata':{'name':'test-only'},'stringData':{'password':'test-value'}})
        original=copy.deepcopy(docs)
        output=m.render(docs)
        probe=output[0]['spec']['startupProbe']
        self.assertGreaterEqual(probe['failureThreshold']*probe['periodSeconds'],600)
        self.assertEqual(probe['exec'],{'command':['database-health-check']})
        self.assertEqual(output[2],original[2])
        self.assertEqual(docs,original)
        self.assertEqual(output[1]['spec']['readinessProbe']['timeoutSeconds'],10)
    def test_longer_settings_are_preserved_and_rendering_is_idempotent(self):
        docs=self.documents()
        docs[0]['spec']['startupProbe']={'failureThreshold':120,'periodSeconds':20,'timeoutSeconds':30}
        output=m.render(docs)
        self.assertEqual(output[0]['spec']['startupProbe'],docs[0]['spec']['startupProbe'])
        self.assertEqual(m.render(output),output)
    def test_missing_duplicate_or_unexpected_api_fails(self):
        for docs in [[],self.documents()[:1],self.documents()+self.documents()[:1]]:
            with self.assertRaises(ValueError):m.render(docs)
        docs=self.documents();docs[0]['apiVersion']='unexpected/v1'
        with self.assertRaises(ValueError):m.render(docs)

    def test_empty_helm_documents_do_not_become_null_manifest_documents(self):
        source = yaml.safe_dump_all([None, *self.documents(), None])
        output = io.StringIO()
        with patch.object(m.sys, 'stdin', io.StringIO(source)), patch.object(m.sys, 'stdout', output):
            m.main()
        documents = list(yaml.safe_load_all(output.getvalue()))
        self.assertEqual(len(documents), 2)
        self.assertTrue(all(isinstance(document, dict) for document in documents))
