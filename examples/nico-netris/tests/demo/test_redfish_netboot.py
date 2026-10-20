# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import sys
import unittest
from unittest.mock import Mock, patch
import json

scripts = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(scripts))
import redfish_boot_guest as boot
spec = importlib.util.spec_from_file_location('netboot', scripts / '02_netboot_hosts.py')
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class RedfishBootTests(unittest.TestCase):
    def test_override_readback_precedes_reset(self):
        request = Mock(side_effect=[None, {'Boot': {
            'BootSourceOverrideEnabled': 'Once', 'BootSourceOverrideTarget': 'Pxe',
            'BootSourceOverrideMode': 'UEFI'}}, None])
        boot.boot_once(request)
        calls = request.call_args_list
        self.assertEqual([c.args[0] for c in calls], ['PATCH', 'GET', 'POST'])
        self.assertEqual(calls[0].args[2]['Boot']['BootSourceOverrideEnabled'], 'Once')
        self.assertEqual(calls[2].args[2], {'ResetType': 'ForceRestart'})

    def test_failed_override_never_resets(self):
        request = Mock(side_effect=[None, {'Boot': {'BootSourceOverrideEnabled': 'Disabled'}}])
        with self.assertRaisesRegex(RuntimeError, 'host not reset'):
            boot.boot_once(request)
        self.assertEqual(request.call_count, 2)

    def test_netboot_uses_own_bmc_and_guest_redfish_helper(self):
        links = [{'address': '02:00:00:02:00:04', 'addr_info': [
            {'scope': 'global', 'local': '192.168.50.15'}]}]
        with patch.object(m, 'guest', side_effect=[json.dumps(links), 'accepted\n']) as guest:
            m.netboot('nico', 2)
        self.assertEqual(guest.call_args_list[0].args, ('nico-netris-demo-host-bmc-2', ['ip', '-j', 'address']))
        self.assertEqual(guest.call_args_list[1].args, ('nico', ['python3', '-']))
        self.assertIn("main('192.168.50.15')", guest.call_args_list[1].kwargs['input'])
