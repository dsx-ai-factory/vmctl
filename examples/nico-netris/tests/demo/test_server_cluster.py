# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('cluster', Path(__file__).resolve().parents[2] / 'server-cluster.py')
cluster = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cluster)


class Controller:
    def __init__(self):
        self.writes = []
        self.site = {'id': 1, 'name': 'lab'}
        self.template = {'id': 2, 'name': 'storage', 'vnets': [
            {'postfix': 'NFS', 'type': 'l2vpn', 'serverNics': ['eth0']}]}
        self.servers = [{'id': identity, 'name': name, 'type': 'server',
                         'site': {'id': 1}, 'tenant': {'id': 1},
                         'links': [{'local': {'name': 'eth0'}, 'remote': {'id': 100 + identity}}]}
                        for identity, name in [(3, 'host'), (4, 'storage')]]
        self.current = None

    def __call__(self, method, path, payload=None):
        if method == 'POST' and path == cluster.CLUSTERS:
            self.writes.append((method, path, copy.deepcopy(payload)))
            self.current = dict(copy.deepcopy(payload), id=5, vpc={'id': 6})
            return {'id': 5}
        if method == 'PUT' and path == cluster.CLUSTERS + '/5':
            self.writes.append((method, path, copy.deepcopy(payload)))
            self.current.update(copy.deepcopy(payload))
            return None
        if method != 'GET':
            raise AssertionError((method, path))
        if path == '/api/v2/sites':
            return [self.site]
        if path == cluster.TEMPLATES:
            return [self.template]
        if path == '/api/v2/hw':
            return self.servers
        if path.startswith('/api/v2/hw/'):
            return next(item for item in self.servers if item['id'] == int(path.rsplit('/', 1)[1]))
        if path == cluster.CLUSTERS:
            return [self.current] if self.current else []
        if path == cluster.CLUSTERS + '/5':
            return copy.deepcopy(self.current)
        raise AssertionError((method, path))


class ClusterTests(unittest.TestCase):
    def setUp(self):
        self.api = Controller()

    def apply(self, dedicated=('host', 'storage'), shared=()):
        return cluster.reconcile(self.api, name='demo', site_name='lab', admin_id=1,
                                 template_name='storage', dedicated=dedicated, shared=shared)

    def test_creates_cluster_and_delegates_vpc_allocation(self):
        result = self.apply()
        method, path, payload = self.api.writes[0]
        self.assertEqual((method, path), ('POST', '/api/v2/server-cluster'))
        self.assertEqual(payload['vpc']['id'], 0)
        self.assertEqual(payload['srvClusterTemplate']['id'], 2)
        self.assertEqual(cluster.members(payload['servers']), {(3, False), (4, False)})
        self.assertEqual(result['vpc']['id'], 6)

    def test_create_empty_then_attach_storage_keeps_vpc(self):
        empty = self.apply(dedicated=())
        self.assertEqual(empty['servers'], [])
        self.assertEqual(self.api.writes[0][2]['servers'], [])
        attached = self.apply(dedicated=('storage',))
        self.assertEqual(attached['vpc'], empty['vpc'])
        self.assertEqual(cluster.members(attached['servers']), {(4, False)})
        self.assertEqual([w[0] for w in self.api.writes], ['POST', 'PUT'])

    def test_empty_membership_may_be_omitted_by_live_controller(self):
        def request(method, path, payload=None):
            result = self.api(method, path, payload)
            if method == 'GET' and path == cluster.CLUSTERS + '/5' and not result['servers']:
                result.pop('servers')
            return result
        result = cluster.reconcile(request, name='demo', site_name='lab', admin_id=1,
                                   template_name='storage', dedicated=())
        self.assertEqual(result['servers'], [])
        result = cluster.reconcile(request, name='demo', site_name='lab', admin_id=1,
                                   template_name='storage', dedicated=('storage',))
        self.assertEqual(cluster.members(result['servers']), {(4, False)})

    def test_missing_membership_cannot_confirm_nonempty_attachment(self):
        def request(method, path, payload=None):
            result = self.api(method, path, payload)
            if method == 'GET' and path == cluster.CLUSTERS + '/5':
                result.pop('servers')
            return result
        with self.assertRaisesRegex(RuntimeError, 'membership readback'):
            cluster.reconcile(request, name='demo', site_name='lab', admin_id=1,
                              template_name='storage', dedicated=('storage',))

    def test_repeated_reconciliation_does_not_create_or_update(self):
        self.apply()
        self.apply()
        self.assertEqual(len(self.api.writes), 1)

    def test_removing_storage_updates_membership_without_recreating_vpc(self):
        self.apply()
        result = self.apply(dedicated=('host',))
        self.assertEqual(self.api.writes[-1][0], 'PUT')
        self.assertEqual(set(self.api.writes[-1][2]), {'servers', 'tags'})
        self.assertEqual(cluster.members(result['servers']), {(3, False)})
        self.assertEqual(result['vpc']['id'], 6)

    def test_shared_storage_is_explicit(self):
        result = self.apply(dedicated=('host',), shared=('storage',))
        self.assertEqual(cluster.members(result['servers']), {(3, False), (4, True)})

    def test_no_server_can_be_both_dedicated_and_shared(self):
        with self.assertRaisesRegex(ValueError, 'unique'):
            self.apply(shared=('storage',))
        self.assertEqual(self.api.writes, [])

    def test_shared_l3vpn_fails_before_changes(self):
        self.api.template['vnets'][0]['type'] = 'l3vpn'
        with self.assertRaisesRegex(RuntimeError, 'ignores l3vpn'):
            self.apply(dedicated=('host',), shared=('storage',))
        self.assertEqual(self.api.writes, [])

    def test_missing_or_unconnected_template_nic_prevents_mutation(self):
        self.api.servers[1]['links'] = []
        with self.assertRaisesRegex(RuntimeError, 'storage lacks connected template NICs: eth0'):
            self.apply()
        self.assertEqual(self.api.writes, [])

    def test_netris_managed_dpu_inventory_is_rejected(self):
        self.api.servers[0]['dpus'] = [{'id': 9, 'serialNumber': 'DPU-1'}]
        with self.assertRaisesRegex(RuntimeError, 'NICo/DPF must retain DPU ownership'):
            self.apply()
        self.assertEqual(self.api.writes, [])

    def test_missing_server_prevents_mutation(self):
        self.api.servers.pop()
        with self.assertRaisesRegex(RuntimeError, 'server named storage; found 0'):
            self.apply()
        self.assertEqual(self.api.writes, [])

    def test_wrong_site_or_owner_prevents_mutation(self):
        for field, message in [('site', 'different site'), ('tenant', 'different administrative owner')]:
            with self.subTest(field=field):
                self.api = Controller()
                self.api.servers[1][field]['id'] = 9
                with self.assertRaisesRegex(RuntimeError, message):
                    self.apply()
                self.assertEqual(self.api.writes, [])

    def test_existing_name_does_not_authorize_adoption(self):
        self.apply()
        self.api.current['tags'] = []
        with self.assertRaisesRegex(RuntimeError, 'not owned by this example'):
            self.apply(dedicated=('host',))
        self.assertEqual(len(self.api.writes), 1)

    def test_locked_template_is_not_replaced(self):
        self.apply()
        self.api.current['srvClusterTemplate']['id'] = 99
        with self.assertRaisesRegex(RuntimeError, 'conflicting srvClusterTemplate'):
            self.apply()
        self.assertEqual(len(self.api.writes), 1)

    def test_failed_update_is_propagated(self):
        self.apply()
        original = self.api
        def rejected(method, path, payload=None):
            if method == 'PUT':
                raise RuntimeError('HTTP 403')
            return original(method, path, payload)
        self.api = rejected
        with self.assertRaisesRegex(RuntimeError, 'HTTP 403'):
            self.apply(dedicated=('host',))

    def test_stale_readback_is_not_success(self):
        self.apply()
        original = self.api
        def stale(method, path, payload=None):
            return None if method == 'PUT' else original(method, path, payload)
        self.api = stale
        with self.assertRaisesRegex(RuntimeError, 'readback did not match'):
            self.apply(dedicated=('host',))


if __name__ == '__main__':
    unittest.main()
