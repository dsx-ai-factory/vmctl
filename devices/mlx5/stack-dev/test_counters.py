# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import tempfile
import pathlib
import unittest
import counters


def fixture():
    return {'dpu': {'generation': 'one', 'entries': [
        {'endpoint': 'http://127.0.0.1:1234', 'id': 1, 'attachment': 'dpu', 'groups': {
            'sf/32768': {'rx_no_buffer_drops': 3, 'tx_transport_waits': 9,
                         'queue_depth': 10, 'queue_peak': 20, 'resets': 0, 'ring_capacity': 4}}}]}}


class CounterTests(unittest.TestCase):
    def test_drops_waits_and_gauges_stay_separate(self):
        before, after = fixture(), fixture()
        after['dpu']['entries'][0]['groups']['sf/32768'].update(
            rx_no_buffer_drops=5, tx_transport_waits=13, queue_depth=0)
        row = counters.difference(before, after)[0]
        self.assertEqual(row['delta']['rx_no_buffer_drops'], 2)
        self.assertEqual(row['delta']['tx_transport_waits'], 4)
        self.assertNotIn('queue_depth', row['delta'])
        self.assertEqual(row['gauges']['queue_depth'], {'before': 10, 'after': 0})

    def test_restart_is_not_reported_as_zero_loss(self):
        after = fixture()
        after['dpu']['generation'] = 'two'
        with self.assertRaisesRegex(RuntimeError, 'identities changed'):
            counters.difference(fixture(), after)

    def test_decreasing_counter_is_rejected(self):
        after = fixture()
        after['dpu']['entries'][0]['groups']['sf/32768']['rx_no_buffer_drops'] = 0
        with self.assertRaisesRegex(RuntimeError, 'decreased'):
            counters.difference(fixture(), after)

    def test_same_named_attachments_remain_separate(self):
        before = fixture()
        duplicate = copy.deepcopy(before['dpu']['entries'][0])
        duplicate['id'] = 2
        before['dpu']['entries'].append(duplicate)
        self.assertEqual(len(counters.difference(before, before)), 2)

    def test_missing_or_stale_profiler_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            log = pathlib.Path(directory)/'qemu.log'
            log.write_text('mlx5 pprof pid=100 port=dpu url=http://127.0.0.1:1234\n')
            machine = {'name': 'dpu', 'runtime': {'pid': 101, 'log_path': str(log)},
                       'devices': [{'port': 'dpu'}]}
            with self.assertRaisesRegex(RuntimeError, 'missing device statistics'):
                counters.endpoints(machine)
            machine['runtime']['pid'] = 100
            self.assertEqual(counters.endpoints(machine), ['http://127.0.0.1:1234'])

    def test_guest_driver_and_kernel_deltas_remain_independent(self):
        before = {'links': [{'ifname': 'sf1', 'stats64': {'rx': {'dropped': 4}}}],
                  'ethtool': {'sf1': 'NIC statistics:\n rx_out_of_buffer: 9\n'},
                  'snmp': 'Tcp: RetransSegs\nTcp: 12\n', 'netstat': '',
                  'softnet': '00000010 00000002 00000003\n', 'qdiscs': []}
        after = copy.deepcopy(before)
        after['ethtool']['sf1'] = 'NIC statistics:\n rx_out_of_buffer: 11\n'
        after['snmp'] = 'Tcp: RetransSegs\nTcp: 14\n'
        changed = counters.guest_difference(before, after)['changed']
        self.assertEqual(changed['root/ethtool/sf1/rx_out_of_buffer']['change'], 2)
        self.assertEqual(changed['root/snmp/Tcp:/RetransSegs']['change'], 2)
        self.assertNotIn('root/link/sf1/rx/dropped', changed)

    def test_ring_depth_can_decrease_without_becoming_a_drop(self):
        before, after = fixture(), fixture()
        for data in (before, after):
            data['dpu']['entries'][0]['groups']['sf/32768'].update(
                ring_depth=8, ring_generation=1, ring_observations=10)
        after['dpu']['entries'][0]['groups']['sf/32768'].update(ring_depth=0, ring_observations=14)
        row = counters.difference(before, after)[0]
        self.assertEqual(row['gauges']['ring_depth'], {'before': 8, 'after': 0})
        self.assertEqual(row['delta']['ring_observations'], 4)
        after['dpu']['entries'][0]['groups']['sf/32768']['ring_generation'] = 2
        with self.assertRaisesRegex(RuntimeError, 'recreated'):
            counters.difference(before, after)

    def test_poller_is_bounded_and_writes_timestamped_samples(self):
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory, patch.object(counters, 'device_snapshot', return_value=fixture()):
            output = pathlib.Path(directory)/'series.jsonl'
            with counters.Poller([], output, 0.1, 0.3) as poller:
                poller.future.result(timeout=2)
            records = [__import__('json').loads(line) for line in output.read_text().splitlines()]
            self.assertGreaterEqual(len(records), 2)
            self.assertLessEqual(len(records), 4)
            self.assertTrue(all(r['unix_ns'] > 0 and r['collection_seconds'] >= 0 for r in records))
            self.assertEqual(records[0]['devices'], fixture())
            with self.assertRaises(FileExistsError):
                with counters.Poller([], output, 0.1, 1):
                    pass

    def test_background_poll_failure_reaches_caller(self):
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory, patch.object(counters, 'device_snapshot', side_effect=[fixture(), RuntimeError('endpoint lost')]):
            with self.assertRaisesRegex(RuntimeError, 'endpoint lost'):
                with counters.Poller([], pathlib.Path(directory)/'series.jsonl', 0.1, 1) as poller:
                    poller.future.result(timeout=2)
            self.assertTrue(poller.stream.closed)
            self.assertTrue(poller.future.done())

    def test_poll_stops_when_measurement_fails(self):
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory, patch.object(counters, 'device_snapshot', return_value=fixture()):
            with self.assertRaisesRegex(RuntimeError, 'iperf failed'):
                with counters.Poller([], pathlib.Path(directory)/'series.jsonl', 0.1, 30) as poller:
                    raise RuntimeError('iperf failed')
            self.assertTrue(poller.future.done())
            self.assertTrue(poller.stream.closed)

    def test_poller_accepts_main_statistics_without_hardware_ring_gauges(self):
        import json
        from unittest.mock import patch
        data = fixture()
        del data['dpu']['entries'][0]['groups']['sf/32768']['ring_capacity']
        with tempfile.TemporaryDirectory() as directory, patch.object(counters, 'device_snapshot', return_value=data):
            output = pathlib.Path(directory)/'series.jsonl'
            with counters.Poller([], output, 0.1, 1):
                pass
            record = json.loads(output.read_text().splitlines()[0])
            self.assertEqual(record['devices'], data)
            self.assertEqual(record['devices']['dpu']['entries'][0]['groups']['sf/32768']['queue_depth'], 10)
