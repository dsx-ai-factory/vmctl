# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import sys
import unittest

SCRIPTS = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(SCRIPTS))
spec = importlib.util.spec_from_file_location('tenant_plan', SCRIPTS / '02_tenant_plan.py')
M = importlib.util.module_from_spec(spec)
spec.loader.exec_module(M)


class PlanTest(unittest.TestCase):
    def rows(self):
        return [{'id': f'machine-{n}', 'serialNumber': f'020000{n:02d}0004',
                 'status': 'Ready', 'siteId': 'site'} for n in (2, 1)]

    def test_waits_for_both_machines(self):
        self.assertIsNone(M.ready_machines(self.rows()[:1]))
        rows = self.rows()
        rows[0]['status'] = 'Initializing'
        self.assertIsNone(M.ready_machines(rows))

    def test_maps_by_serial_not_api_order(self):
        machines = M.ready_machines(self.rows())
        plan = M.make_plan(machines, {'id': 'site'}, {'id': 'tenant'},
                           {'id': 'image'}, {'id': 'block'}, 4200000112)
        self.assertEqual([t['machineId'] for t in plan['tenants']], ['machine-1', 'machine-2'])
        self.assertEqual(plan['tor2Asn'], 4200000112)
        self.assertEqual(plan['tenants'][0]['providerIpBlockId'], 'block')

    def test_rejects_allocated_host(self):
        rows = self.rows()
        rows[1]['instanceId'] = 'existing'
        with self.assertRaisesRegex(RuntimeError, 'already allocated'):
            M.ready_machines(rows)


if __name__ == '__main__':
    unittest.main()
