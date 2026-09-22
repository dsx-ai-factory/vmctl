#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[2] / 'dpu/native-sfs.py'
spec = importlib.util.spec_from_file_location('native_sfs', SCRIPT)
sfs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sfs)


class NativeSFTests(unittest.TestCase):
    def test_pool_uses_device_reported_capacity(self):
        parent = Path('/sys/bus/pci/devices/0000:01:00.0')
        for count in (7, 33, 63):
            data = {'resources': {'pci/0000:01:00.0': [
                {'name': 'max_external_SFs', 'size': 0},
                {'name': 'max_local_SFs', 'size': count}]}}
            with self.subTest(count=count), patch.object(sfs, 'run', return_value=json.dumps(data)) as run, \
                 patch.object(sfs, 'ensure_sf') as ensure:
                self.assertEqual(sfs.ensure_pool(parent), count)
                self.assertEqual([call.args for call in ensure.call_args_list],
                                 [(parent, number) for number in range(count)])
                run.assert_called_once_with('devlink', '-j', 'resource', 'show', 'pci/0000:01:00.0')

    def test_invalid_capacity_fails_before_any_allocation(self):
        parent = Path('/sys/bus/pci/devices/0000:01:00.0')
        for resources in ([], [{'name': 'max_local_SFs', 'size': 0}],
                          [{'name': 'max_local_SFs', 'size': True}],
                          [{'name': 'max_local_SFs', 'size': 63}] * 2):
            with self.subTest(resources=resources), patch.object(sfs, 'run', return_value=json.dumps(
                    {'resources': {'pci/0000:01:00.0': resources}})), \
                 patch.object(sfs, 'ensure_sf') as ensure:
                with self.assertRaises(ValueError):
                    sfs.ensure_pool(parent)
                ensure.assert_not_called()

    def test_physical_uplink_discovery_accepts_auxiliary_devlink(self):
        for physical_handle in ('pci/0000:01:00.0/65535',
                                'auxiliary/mlx5_core.eth.0/131071'):
            with self.subTest(handle=physical_handle), tempfile.TemporaryDirectory() as directory:
                parent = Path(directory) / '0000:01:00.0'
                uplink = parent / 'net/ens18np0'
                uplink.mkdir(parents=True)
                (uplink / 'address').write_text('02:11:22:33:44:55\n')
                auxiliary = parent / 'mlx5_core.sf.7'
                endpoint = auxiliary / 'net/eth7'
                endpoint.mkdir(parents=True)
                (auxiliary / 'sfnum').write_text('26\n')
                (auxiliary / 'driver').symlink_to(Path(directory) / 'mlx5_core.sf')
                port = 'pci/0000:01:00.0/98765'
                inventory = {
                    physical_handle: {'flavour': 'physical', 'netdev': 'ens18np0'},
                    'auxiliary/mlx5_core.eth.99/131071':
                        {'flavour': 'physical', 'netdev': 'other-parent'},
                    port: {'flavour': 'pcisf', 'sfnum': 26, 'netdev': 'rep7',
                           'function': {'state': 'inactive', 'opstate': 'detached'}},
                }
                attached = {**inventory, port: {**inventory[port],
                            'function': {'state': 'active', 'opstate': 'attached'}}}

                def command(*args):
                    if args == ('udevadm', 'settle', '--timeout=30'):
                        endpoint.rename(auxiliary / 'net/ensf26')
                    return '{"dev":{"auxiliary/mlx5_core.sf.7":{}}}'

                with patch.object(sfs, 'ports', side_effect=[inventory, attached, attached]), \
                     patch.object(sfs, 'run', side_effect=command) as run:
                    sfs.ensure_sf(parent, 26)
                run.assert_any_call('devlink', 'port', 'function', 'set', port, 'state', 'active')
                run.assert_any_call('devlink', 'dev', 'reload', 'auxiliary/mlx5_core.sf.7')
                run.assert_any_call('udevadm', 'settle', '--timeout=30')
                # Jumbo RX buffers otherwise multiply by every guest CPU for
                # each SF, exhausting the DPU before its pool is ready.
                channels = ('ethtool', '-L', 'ensf26', 'combined', '1')
                run.assert_any_call(*channels)
                run.assert_any_call('ip', 'link', 'set', 'dev', 'ensf26', 'mtu', '9216', 'up')
                run.assert_any_call('ip', 'link', 'set', 'dev', 'rep7', 'mtu', '9216', 'up')
                calls = [call.args for call in run.call_args_list]
                self.assertLess(calls.index(channels), calls.index(
                    ('ip', 'link', 'set', 'dev', 'ensf26', 'mtu', '9216', 'up')))

    def test_allocated_endpoint_in_pod_is_not_reloaded(self):
        inventory = {'pci/0000:01:00.0/32768': {'flavour': 'pcisf', 'sfnum': 26,
                     'function': {'state': 'active', 'opstate': 'attached'}}}
        with patch.object(sfs, 'ports', return_value=inventory), patch.object(sfs, 'run') as run:
            sfs.ensure_sf(Path('/sys/bus/pci/devices/0000:01:00.0'), 26)
            run.assert_not_called()

    def test_auxiliary_index_is_independent_and_parent_scoped(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for parent, index, number in [('one', 7, 26), ('one', 26, 7), ('two', 8, 26)]:
                path = root / parent / f'mlx5_core.sf.{index}'
                path.mkdir(parents=True)
                (path / 'sfnum').write_text(str(number))
            self.assertEqual(sfs.sf_aux(root / 'one', 26), root / 'one/mlx5_core.sf.7')
            self.assertIsNone(sfs.sf_aux(root / 'one', 5))

    def test_native_create_uses_kernel_port_not_guessed_index(self):
        port = 'pci/0000:01:00.0/98765'
        ready = {port: {'flavour':'pcisf','sfnum':26,'netdev':'rep7',
                       'function':{'state':'active','opstate':'attached'}}}
        with patch.object(sfs, 'ports', side_effect=[{}, ready]), patch.object(sfs, 'run') as run:
            sfs.ensure_sf(Path('/sys/bus/pci/devices/0000:01:00.0'),26)
            run.assert_called_once_with('devlink','port','add','pci/0000:01:00.0',
                                        'flavour','pcisf','pfnum','0','sfnum','26')

    def test_create_error_is_not_hidden(self):
        with patch.object(sfs, 'ports', return_value={}), patch.object(sfs, 'run', side_effect=OSError('failed')):
            with self.assertRaisesRegex(OSError,'failed'):
                sfs.ensure_sf(Path('/sys/bus/pci/devices/0000:01:00.0'),26)


if __name__ == '__main__':
    unittest.main()
