# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Host-safe behavioral checks; live packet acceptance uses mlx5-stack.py test."""
import importlib.util
import json
import pathlib
import unittest
import subprocess
import tempfile
from types import SimpleNamespace
from unittest.mock import patch


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, pathlib.Path(__file__).parent/file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


guest = load('stack_guest', 'guest.py')
tool = load('stack_tool', 'mlx5-stack.py')


class RoutingTests(unittest.TestCase):
    def test_asymmetric_changes_return_next_hops_only(self):
        with patch.object(guest, 'ip') as ip:
            guest.set_routes('tor', 0, 'asymmetric')
            self.assertEqual([call.args for call in ip.call_args_list], [
                ('route', 'replace', '10.80.1.0/24', 'via', '10.82.1.2'),
                ('route', 'replace', '10.80.2.0/24', 'via', '10.82.2.2')])
        with patch.object(guest, 'ns') as ns:
            guest.set_routes('dpu', 1, 'asymmetric')
            self.assertEqual(ns.call_args.args[-3:], ('10.81.1.1', 'dev', 'uplink-a'))

    def test_symmetric_restores_both_return_paths(self):
        with patch.object(guest, 'ip') as ip:
            guest.set_routes('tor', 0, 'symmetric')
            self.assertEqual([call.args[-1] for call in ip.call_args_list], ['10.81.1.2', '10.81.2.2'])

    def test_stalled_result_is_not_a_successful_benchmark(self):
        with self.assertRaisesRegex(RuntimeError, 'without measured payload'):
            tool.parse_result({'end': {'sum_received': {'seconds': 10, 'bytes': 0}}})

    def test_iperf_error_is_preserved(self):
        with self.assertRaisesRegex(RuntimeError, 'connection refused'):
            tool.parse_result({'error': 'connection refused'})

    def test_receiver_rate_not_sender_buffering_is_reported(self):
        result = tool.parse_result({'end': {'sum_received': {
            'seconds': 10, 'bytes': 125000000, 'bits_per_second': 100000000},
            'sum_sent': {'bits_per_second': 150000000, 'retransmits': 7}}})
        self.assertEqual(result['receiver_mbps'], 100)
        self.assertEqual(result['retransmits'], 7)

    def test_existing_name_never_enters_cleanup_scope(self):
        with patch.object(tool, 'vm') as vm:
            vm.return_value.stdout = '[{"name":"mlx5-dev-host1"}]'
            with self.assertRaisesRegex(RuntimeError, 'already exists'):
                tool.up(3)
            self.assertEqual(vm.call_count, 1)


    def test_partial_creation_is_torn_down(self):
        with patch.object(tool, 'vm') as vm:
            vm.side_effect = [SimpleNamespace(stdout='{"machines":[]}'),
                              subprocess.CalledProcessError(1, ['vm', 'stack', 'up']), None]
            with self.assertRaises(subprocess.CalledProcessError):
                tool.up(3)
            self.assertEqual(vm.call_args.args[:3], ('stack', 'down', '--force'))

    def test_failed_measurement_restores_symmetric_routes(self):
        with tempfile.TemporaryDirectory() as directory:
            args = SimpleNamespace(output=pathlib.Path(directory)/'results', seconds=1,
                                   warmup=0, mss=[1460], modes=['asymmetric'], path='router')
            with patch.object(tool, 'vm', side_effect=[SimpleNamespace(stdout='version'), SimpleNamespace(stdout=json.dumps({'machines': [{'name': n} for n in tool.NODES]}))]), \
                 patch.object(tool, 'route') as route, patch.object(tool, 'connectivity'), \
                 patch.object(tool, 'snapshot'), \
                 patch.object(tool, 'measure', side_effect=RuntimeError('transfer failed')):
                with self.assertRaisesRegex(RuntimeError, 'transfer failed'):
                    tool.test(args)
                self.assertEqual([c.args[0] for c in route.call_args_list], ['asymmetric', 'symmetric'])


    def test_simple_up_configures_only_its_three_nodes(self):
        tool.select_profile('simple')
        self.addCleanup(tool.select_profile, 'full')
        with patch.object(tool, 'vm', return_value=SimpleNamespace(stdout='{"machines":[]}')), \
             patch.object(tool, 'configure') as configure, patch.object(tool, 'connectivity'):
            tool.up(3)
            self.assertEqual([c.args[0] for c in configure.call_args_list],
                ['mlx5-simple-dpu1', 'mlx5-simple-host1', 'mlx5-simple-tor'])

    def test_simple_tor_does_not_route_to_absent_second_pair(self):
        with patch.object(guest, 'ip') as ip:
            guest.set_routes('tor', 0, 'symmetric', 1)
            self.assertEqual(len(ip.call_args_list), 1)
            self.assertEqual(ip.call_args.args[2], '10.80.1.0/24')

    def test_simple_test_omits_second_host_and_restores_router(self):
        tool.select_profile('simple')
        self.addCleanup(tool.select_profile, 'full')
        with tempfile.TemporaryDirectory() as directory:
            args = SimpleNamespace(output=pathlib.Path(directory)/'results', seconds=1,
                warmup=0, mss=[1460,8960], modes=['symmetric'], path='bypass')
            with patch.object(tool, 'vm', side_effect=[SimpleNamespace(stdout='version'),
                    SimpleNamespace(stdout=json.dumps({'machines': [{'name': n} for n in tool.NODES]}))]), \
                 patch.object(tool, 'route'), patch.object(tool, 'path') as path, \
                 patch.object(tool, 'connectivity'), patch.object(tool, 'snapshot'), \
                 patch.object(tool, 'measure', return_value={'receiver_mbps': 1}) as measure:
                tool.test(args)
                self.assertEqual(measure.call_count, 4)
                self.assertTrue(all(c.args[2] == 1 for c in measure.call_args_list))
                self.assertEqual([c.args[0] for c in path.call_args_list], ['bypass', 'router'])


    def test_bypass_detaches_sf_before_exposing_host_to_uplink(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            (root/'physical.json').write_text(json.dumps({'hostrep': 'host-rep'}))
            (root/'sfs.json').write_text(json.dumps([{'number': 2, 'representor': 'sf-a-rep'}]))
            with patch.object(guest, 'ROOT', root), patch.object(guest, 'run') as run:
                run.return_value = 'dev-host'
                guest.set_path('dpu', 'bypass')
                self.assertEqual(run.call_args_list[1].args,
                    ('ovs-vsctl', '--if-exists', 'del-port', 'dev-uplink-a', 'sf-a-rep'))
                self.assertEqual(run.call_args_list[2].args[-3:],
                    ('add-port', 'dev-uplink-a', 'host-rep'))

    def test_router_restores_sf_and_host_representors(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            (root/'physical.json').write_text(json.dumps({'hostrep': 'host-rep'}))
            (root/'sfs.json').write_text(json.dumps([{'number': 2, 'representor': 'sf-a-rep'}]))
            with patch.object(guest, 'ROOT', root), patch.object(guest, 'run') as run:
                run.return_value = 'dev-uplink-a'
                guest.set_path('dpu', 'router')
                self.assertEqual(run.call_args_list[1].args[-3:],
                    ('add-port', 'dev-host', 'host-rep'))
                self.assertEqual(run.call_args_list[2].args,
                    ('ovs-vsctl', '--may-exist', 'add-port', 'dev-uplink-a', 'sf-a-rep'))


if __name__ == '__main__':
    unittest.main()
