# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import MagicMock, patch

spec = importlib.util.spec_from_file_location('fabric_nfs', Path(__file__).resolve().parents[1] / 'fabric-nfs/run.py')
fabric = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fabric)


class FabricTests(unittest.TestCase):
    def test_test_vlan_uses_only_intended_data_ports(self):
        for number, expected in ((1, ['interface Ethernet1', 'interface Ethernet5']),
                                 (2, ['interface Ethernet2', 'interface Ethernet1'])):
            console = MagicMock()
            with patch.object(fabric.bootstrap, 'Console', return_value=console):
                fabric.configure(number)
            commands = [call.args[0] for call in console.command.call_args_list]
            self.assertEqual([c for c in commands if c.startswith('interface ')], expected)
            self.assertIn('switchport trunk allowed vlan 4090', commands)
            self.assertNotIn('write memory', commands)
            console.close.assert_called_once()

    def test_restore_removes_scratch_vlan_and_trunk_membership(self):
        console = MagicMock()
        with patch.object(fabric.bootstrap, 'Console', return_value=console):
            fabric.configure(1, restore=True)
        commands = [call.args[0] for call in console.command.call_args_list]
        self.assertIn('no vlan 4090', commands)
        self.assertEqual(commands.count('switchport access vlan 1'), 2)
        self.assertEqual(commands.count('no switchport trunk allowed vlan'), 2)

    def test_console_failure_is_not_hidden(self):
        console = MagicMock()
        console.expect.side_effect = RuntimeError('no console')
        with patch.object(fabric.bootstrap, 'Console', return_value=console):
            with self.assertRaisesRegex(RuntimeError, 'no console'):
                fabric.configure(1)
        console.close.assert_called_once()
