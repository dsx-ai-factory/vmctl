# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch, MagicMock

spec = importlib.util.spec_from_file_location('bootstrap', Path(__file__).resolve().parents[2] / 'bootstrap-switch.py')
bootstrap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bootstrap)


class BootstrapTests(unittest.TestCase):
    def test_ztp_reboot_and_console_host_key(self):
        console = MagicMock()
        def command(line):
            if line == 'show zerotouch':
                return 'ZeroTouch is enabled\nswitch#'
            if line == 'show management ssh hostkey rsa public':
                return 'ssh-ed25519 AAAATEST root@switch\nswitch#'
            return 'switch#'
        console.command.side_effect = command
        with patch.object(bootstrap, 'Console', return_value=console):
            result = bootstrap.bootstrap('vm', 'nico-netris-tor2', '192.168.50.4/24',
                                         '192.168.50.2', 'ssh-ed25519 AAAATEST')
        self.assertEqual(result, '192.168.50.4 ssh-ed25519 AAAATEST\n')
        console.send.assert_any_call('zerotouch disable')
        console.command.assert_any_call('hostname nico-netris-tor2')
        console.command.assert_any_call('show management ssh hostkey rsa public')
        console.command.assert_any_call('ip address 192.168.50.4/24')
        console.close.assert_called_once()

    def test_oob_configures_all_access_ports_before_saving(self):
        console = MagicMock()
        console.command.side_effect = lambda line: ('ssh-rsa AAAATEST\n' if line ==
            'show management ssh hostkey rsa public' else 'disabled')
        with patch.object(bootstrap, 'Console', return_value=console):
            bootstrap.bootstrap('oob', 'nico-netris-oob', '192.168.50.13/24',
                                '192.168.50.2', 'ssh-ed25519 AAAATEST', oob=True)
        commands = [call.args[0] for call in console.command.call_args_list]
        for port in range(1, 9):
            self.assertIn(f'interface Ethernet{port}', commands)
        self.assertEqual(commands.count('switchport access vlan 1'), 8)
        self.assertLess(commands.index('interface Ethernet8'), commands.index('write memory'))

    def test_console_closed_on_failure(self):
        console = MagicMock()
        console.expect.side_effect = RuntimeError('timeout')
        with patch.object(bootstrap, 'Console', return_value=console):
            with self.assertRaisesRegex(RuntimeError, 'timeout'):
                bootstrap.bootstrap('vm', 'tor', '192.168.50.4/24', '192.168.50.2', 'ssh-ed25519 AAAATEST')
        console.close.assert_called_once()

    def test_rejects_command_injection_before_console(self):
        with patch.object(bootstrap, 'Console') as console:
            with self.assertRaises(ValueError):
                bootstrap.bootstrap('vm', 'tor\nreload', '192.168.50.4/24', '192.168.50.2', 'ssh-ed25519 AAAATEST')
            console.assert_not_called()

    def test_rejects_eos_command_error(self):
        console = object.__new__(bootstrap.Console)
        console.send = MagicMock()
        console.expect = MagicMock(return_value='% Invalid input\nswitch#')
        with self.assertRaisesRegex(RuntimeError, 'EOS rejected'):
            console.command('bad command')


class HostKeyTests(unittest.TestCase):
    def test_rsa_host_without_ed25519_is_supported(self):
        output = 'bash sudo cat /etc/ssh/ssh_host_*_key.pub\nssh-rsa AAAARSA root@switch\nswitch#'
        self.assertEqual(bootstrap.known_hosts(output, '192.168.50.3'),
                         '192.168.50.3 ssh-rsa AAAARSA\n')

    def test_multiple_host_key_types_are_pinned(self):
        output = 'ssh-rsa AAAARSA root@switch\necdsa-sha2-nistp256 AAAAECDSA root@switch\n'
        self.assertEqual(len(bootstrap.known_hosts(output, '192.168.50.3').splitlines()), 2)

    def test_missing_and_conflicting_keys_fail(self):
        for output in ('cat: no matching files', 'ssh-rsa AAAAone\nssh-rsa AAAAtwo\n'):
            with self.assertRaises(RuntimeError):
                bootstrap.known_hosts(output, '192.168.50.3')
