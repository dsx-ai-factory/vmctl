# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
p=Path(__file__).resolve().parents[2]/'arm-switch-policy.py'
spec=importlib.util.spec_from_file_location('policy',p);policy=importlib.util.module_from_spec(spec);spec.loader.exec_module(policy)
class PolicyTests(unittest.TestCase):
 def test_empty_cluster_policy_defines_its_verified_l3_vni(self):
  for vpc,vni in ((2,3),(3,8)):
   vrf=policy.tenant(4200000112,4266030000,vpc,vni)[0]['set']['vrf'][f'Vrf_{vpc}']
   self.assertEqual(vrf['evpn']['vni'],{str(vni):{}})
   self.assertEqual(vrf['router']['bgp']['route-distinguisher'],f'0:{vni}')
 def test_vpcs_keep_distinct_route_targets(self):
  a=policy.serialize(policy.tenant(4200000312,4266030000,3,13));b=policy.serialize(policy.tenant(4200000312,4266030000,4,14))
  self.assertIn('4266030000:13',a);self.assertNotIn('4266030000:14',a);self.assertNotIn('4266030000:13',b)
 def test_boot_peers_match_existing_physical_topology(self):
  d=policy.boot(4200000311,4266030000,[4268060458]*2+[4268060462]*2)[0]['set']['vrf']
  self.assertEqual(d['default']['router']['bgp']['neighbor']['swp3']['remote-as'],4268060462)
  self.assertIn('4266030000:50400',d['Vrf_1']['router']['bgp']['route-import']['from-evpn']['route-target'])
 def test_four_byte_rt_encoding_overflow_rejected(self):
  with self.assertRaises(ValueError):policy.tenant(4200000312,4266030000,3,65536)

class StorageTests(unittest.TestCase):
 def fixtures(self):
  return ({'servers':[{'id':8}],'vpc':{'id':3},'resources':{'vnets':[{'id':2}]}},
          {'id':2,'vpc':{'id':3},'vlan':2,'vxlanID':7,'gateways':[{'prefix':'198.18.250.1/24'}]},
          [{'id':39,'switchId':8,'connectedTo':{'portId':18}}, {'id':18,'switchId':2,'port':'swp2','mtu':9216}])
 def test_attachment_uses_controller_resources(self):
  doc=policy.storage_attachment(*self.fixtures(),8,2)[0]['set']
  self.assertIn('198.18.250.1/24',doc['interface']['vlan2']['ip']['address'])
  self.assertEqual(doc['interface']['swp2']['bridge']['domain']['br_default']['untagged'],2)
 def test_nonmember_cannot_receive_storage_attachment(self):
  cluster,vnet,ports=self.fixtures();cluster['servers']=[]
  with self.assertRaisesRegex(ValueError,'not a member'):policy.storage_attachment(cluster,vnet,ports,8,2)
 def test_cross_vpc_attachment_is_rejected(self):
  cluster,vnet,ports=self.fixtures();vnet['vpc']['id']=9
  with self.assertRaisesRegex(ValueError,'does not belong'):policy.storage_attachment(cluster,vnet,ports,8,2)
