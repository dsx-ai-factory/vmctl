# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
spec=importlib.util.spec_from_file_location('native',Path(__file__).parent / 'build/nvue-apply-prototype.py')
native=importlib.util.module_from_spec(spec);spec.loader.exec_module(native)
class RoutedTests(unittest.TestCase):
 def test_numbered_peer_policies_and_limit(self):
  lines,af=native.render_numbered_neighbors({'neighbor':{'10.125.0.2':{'type':'numbered','remote-as':64512,'timers':{'keepalive':3,'hold':10},'address-family':{'ipv4-unicast':{'policy':{'inbound':{'route-map':'peer3_in'}},'prefix-limits':{'inbound':{'maximum':64}}}}}}})
  self.assertIn(' neighbor 10.125.0.2 remote-as 64512',lines)
  self.assertIn('  neighbor 10.125.0.2 route-map peer3_in in',af['ipv4-unicast'])
  self.assertIn('  neighbor 10.125.0.2 maximum-prefix 64',af['ipv4-unicast'])
 def test_explicit_route_targets(self):
  b={'route-import':{'from-evpn':{'route-target':{'4266030000:3':{}}}},'route-export':{'to-evpn':{'route-target':{'4266030000:3':{}}}}}
  self.assertEqual(native.evpn_route_policy(b),['  route-target import 4266030000:3','  route-target export 4266030000:3'])
 def test_prefix_minimum_preserved(self):
  self.assertEqual(native.prefix_rule('services',5,{'action':'permit','match':{'192.168.51.200/29':{'min-prefix-len':32,'max-prefix-len':32}}}),['ip prefix-list services seq 5 permit 192.168.51.200/29 ge 32 le 32'])
 def test_aliases_merge_without_mutating_input(self):
  raw={'Ethernet6':{'ip':{'vrf':'Vrf_1'}},'swp6':{'type':'swp'}}
  result=native.normalize_interfaces(raw)
  self.assertEqual(result['swp6']['ip']['vrf'],'Vrf_1');self.assertNotIn('Ethernet6',result);self.assertIn('Ethernet6',raw)
 def test_alias_conflict_is_rejected(self):
  with self.assertRaises(ValueError):native.normalize_interfaces({'Ethernet6':{'ip':{'vrf':'Vrf_1'}},'swp6':{'ip':{'vrf':'Vrf_2'}}})
 def test_numbered_bgp_firewall_allow_precedes_deny(self):
  rules=native.control_plane_rules({'Vrf_1':{'router':{'bgp':{'neighbor':{'10.125.0.2':{'type':'numbered'}}}}}})
  self.assertLess(rules.index('ip saddr 10.125.0.2 tcp dport 179 accept'),rules.index('meta nfproto ipv4 tcp dport 179 drop'))

 def test_changed_vrf_config_restarts_and_checks_frr(self):
  from unittest.mock import patch, Mock
  with patch.object(native.subprocess,'run',return_value=Mock(returncode=0)), patch.object(native,'run') as run:
   native.reconcile_frr(True)
   self.assertEqual(run.call_args_list,[unittest.mock.call('systemctl','restart','frr'),unittest.mock.call('systemctl','is-active','--quiet','frr')])
 def test_unchanged_frr_is_not_restarted(self):
  from unittest.mock import patch, Mock
  with patch.object(native.subprocess,'run',return_value=Mock(returncode=0)), patch.object(native,'run') as run:
   native.reconcile_frr(False)
   run.assert_called_once_with('systemctl','is-active','--quiet','frr')

 def test_unnumbered_ports_forward_transit_packets(self):
  self.assertTrue(native.forwarding_enabled({},'ipv4'))
  self.assertTrue(native.forwarding_enabled({},'ipv6'))
  self.assertFalse(native.forwarding_enabled({'ipv4':{'forward':'off'}},'ipv4'))
