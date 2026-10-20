# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('enrollment', Path(__file__).resolve().parents[2] / 'enroll-switches.py')
enrollment = importlib.util.module_from_spec(spec)
spec.loader.exec_module(enrollment)


class EnrollmentTests(unittest.TestCase):
    def test_inventory_ok_does_not_prove_live_enrollment(self):
        with patch.object(enrollment, 'request', return_value={'status': 'ok', 'platform': None, 'conductorVersion': None}) as request, \
             patch.object(enrollment.time, 'monotonic', side_effect=[0, 301]), \
             patch.object(enrollment, 'guest', return_value='license key not found'):
            with self.assertRaisesRegex(RuntimeError, 'license key not found'):
                enrollment.verify_switches([('tor1', 1), ('tor2', 2)], {})
        self.assertTrue(all(call.args[0] == 'GET' for call in request.call_args_list))

    def test_both_switches_must_apply_controller_change(self):
        with patch.object(enrollment, 'request', return_value={'platform': 'vEOS', 'conductorVersion': '4.6.0'}) as request, \
             patch.object(enrollment, 'guest', return_value='applied') as guest:
            enrollment.verify_switches([('tor1', 1), ('tor2', 2)], {1: {'asn': 4200000011, 'mgmtAddress': '192.168.50.3'}, 2: {'asn': 4200000012, 'mgmtAddress': '192.168.50.4'}})
        puts = [call.args for call in request.call_args_list if call.args[0] == 'PUT']
        self.assertEqual(puts, [('PUT', '/api/v2/hw/switch/1', {'asn': 4200000111, 'mgmtAddress': '192.168.50.3'}),
                                ('PUT', '/api/v2/hw/switch/2', {'asn': 4200000112, 'mgmtAddress': '192.168.50.4'})])
        self.assertEqual(guest.call_count, 2)
        self.assertIn('router bgp 4200000112', guest.call_args.args[0])

    def test_oob_configuration_uses_inventory_address_not_list_position(self):
        with patch.object(enrollment, 'request', return_value={'platform': 'vEOS', 'conductorVersion': '4.6.0'}), \
             patch.object(enrollment, 'guest', return_value='applied') as guest:
            enrollment.verify_switches([('nico-netris-oob', 9)],
                                       {9: {'asn': 4200000013, 'mgmtAddress': '192.168.50.13'}})
        self.assertIn('admin@192.168.50.13', guest.call_args.args[0])
        self.assertIn('router bgp 4200000113', guest.call_args.args[0])

    def test_api_update_without_eos_change_fails(self):
        with patch.object(enrollment, 'request', return_value={'platform': 'vEOS', 'conductorVersion': '4.6.0'}), \
             patch.object(enrollment.time, 'monotonic', side_effect=[0, 0, 301]), \
             patch.object(enrollment, 'guest', return_value='pending'):
            with self.assertRaisesRegex(RuntimeError, 'ASN change was not observed'):
                enrollment.verify_switches([('tor1', 1)], {1: {'asn': 4200000011, 'mgmtAddress': '192.168.50.3'}})

    def test_guest_failure_never_prints_credentials(self):
        with patch.object(enrollment.subprocess, 'run', return_value=subprocess.CompletedProcess([], 1, 'secret', 'secret')):
            with self.assertRaises(RuntimeError) as caught:
                enrollment.guest('raise RuntimeError("secret")')
        self.assertNotIn('secret', str(caught.exception))

    def test_preparation_needs_no_api_and_stages_both_host_keys(self):
        import tempfile
        def command(argv, **kwargs):
            target = Path(argv[argv.index('--known-host') + 1])
            address = argv[argv.index('--address') + 1].split('/')[0]
            target.write_text(address + ' ssh-rsa AAAATEST\n')
        with patch.object(enrollment.demo, 'command', side_effect=command), \
             patch.object(enrollment, 'guest', side_effect=['ssh-ed25519 AAAATEST', '']) as guest, \
             patch.object(enrollment, 'request') as request:
            enrollment.prepare_switches()
        request.assert_not_called()
        script = guest.call_args.args[0]
        with tempfile.TemporaryDirectory() as directory:
            exec(compile(script.replace(enrollment.STATE, directory), 'guest-stage', 'exec'), {})
            self.assertEqual((Path(directory) / 'switches-prepared').read_text(), 'tor1,tor2\n')
            lines = (Path(directory) / 'known_hosts').read_text().splitlines()
            self.assertEqual([line.split()[0] for line in lines], ['192.168.50.3', '192.168.50.4'])

    def test_enrollment_requires_completed_preparation(self):
        with patch.object(enrollment, 'guest', return_value='tor1'), \
             patch.object(enrollment, 'request') as request:
            with self.assertRaisesRegex(RuntimeError, 'Both switches must finish'):
                enrollment.enroll_switches()
        request.assert_not_called()

    def test_management_profile_uses_reachable_dns_and_preserves_defaults(self):
        timezone = {'offset': '-08:00', 'label': '(GMT-08:00) Pacific Time', 'tzCode': 'America/Los_Angeles'}
        base = {'name': 'default-inventory-profile', 'timezone': json.dumps(timezone),
                'ipv4_ssh': '0.0.0.0/0', 'ipv6_ssh': '::/0', 'ntp_servers': 'ntp.example',
                'fabricProps': {'unnumberedBgpUnderlay': True}, 'customRules': []}
        owned = {'id': 2, 'name': 'nico-netris-management',
                 'description': 'Managed by the NICo/Netris example', 'dns_servers': '192.168.50.2'}
        with patch.object(enrollment, 'request', side_effect=[[base], {}, [base, owned]]) as request:
            self.assertEqual(enrollment.management_profile(), 2)
        method, path, payload = request.call_args_list[1].args
        self.assertEqual((method, path), ('POST', '/api/inventoryProfiles'))
        self.assertEqual(payload['dns_servers'], '192.168.50.2')
        self.assertEqual(payload['timezone'], timezone)
        self.assertEqual(payload['fabricProps'], base['fabricProps'])
        self.assertEqual(payload['ipv4_list'], base['ipv4_ssh'])

    def test_management_profile_is_reused_without_mutation(self):
        profile = {'id': 2, 'name': 'nico-netris-management',
                   'description': 'Managed by the NICo/Netris example', 'dns_servers': '192.168.50.2'}
        with patch.object(enrollment, 'request', return_value=[profile]) as request:
            self.assertEqual(enrollment.management_profile(), 2)
        request.assert_called_once_with('GET', '/api/inventoryProfiles')

    def test_management_profile_rejects_conflicting_dns(self):
        profile = {'id': 2, 'name': 'nico-netris-management',
                   'description': 'Managed by the NICo/Netris example', 'dns_servers': '1.1.1.1'}
        with patch.object(enrollment, 'request', return_value=[profile]) as request:
            with self.assertRaisesRegex(RuntimeError, 'management DNS'):
                enrollment.management_profile()
        request.assert_called_once_with('GET', '/api/inventoryProfiles')

    def test_both_switches_enroll_with_management_dns_profile(self):
        owned = {'id': 2, 'name': 'nico-netris-management',
                 'description': 'Managed by the NICo/Netris example', 'dns_servers': '192.168.50.2'}
        def request(method, path, payload=None):
            if method == 'GET':
                return {'/api/v2/sites': [{'id': 1, 'name': 'nico-netris-lab'}],
                        '/api/inventoryProfiles': [owned],
                        '/api/v2/hw': [{'id': 1, 'name': 'nico-netris-tor1'},
                                       {'id': 2, 'name': 'nico-netris-tor2'}]}[path]
            return {}
        with patch.object(enrollment, 'request', side_effect=request) as api, \
             patch.object(enrollment, 'guest', return_value='tor1,tor2'), \
             patch.object(enrollment, 'verify_switches') as verify:
            enrollment.enroll_switches()
        switches = [call.args[2] for call in api.call_args_list
                    if call.args[:2] == ('POST', '/api/v2/hw/switch')]
        self.assertEqual(len(switches), 2)
        self.assertEqual([switch['mgmtAddress'] for switch in switches],
                         ['192.168.50.3', '192.168.50.4'])
        self.assertEqual([switch['mainAddress'] for switch in switches],
                         ['10.78.255.11', '10.78.255.12'])
        allocations = [call.args[2]['prefix'] for call in api.call_args_list
                       if call.args[:2] == ('POST', '/api/v2/ipam/allocation')]
        self.assertEqual(allocations, ['10.78.0.0/16', '192.168.50.0/24'])
        subnets = {call.args[2]['purpose']: call.args[2]['prefix']
                   for call in api.call_args_list
                   if call.args[:2] == ('POST', '/api/v2/ipam/subnet')}
        self.assertEqual(subnets, {'loopback': '10.78.255.0/24',
                                  'management': '192.168.50.0/24'})
        # Netris rejects physical counts 6/2; 16 is its supported preliminary inventory size.
        self.assertTrue(all(switch['portCount'] == 16 for switch in switches))
        self.assertTrue(all(switch['profile'] == {'id': 2} for switch in switches))
        self.assertTrue(all(payload['profile'] == {'id': 2}
                            for payload in verify.call_args.args[1].values()))
