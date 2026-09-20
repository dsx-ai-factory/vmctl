# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Real NVUE patch, parameterized by a side of topology.json. No routes or FDBs
# are installed by the harness; FRR exchanges EVPN type-5 routes itself.
.[$side] as $node |
def families:
  {"ipv4-unicast": {enable:"on"}, "l2vpn-evpn": {enable:"on"}};
def tenant($vni):
  {evpn: {enable:"on", vni:{($vni):{}}}, router:{bgp:{
    enable:"on", "autonomous-system":$node.asn,
    "address-family":{"ipv4-unicast":{
      enable:"on", redistribute:{connected:{enable:"on"}},
      "route-export":{"to-evpn":{enable:"on"}}
    }}
  }}};
[{set:{
  evpn:{enable:"on", "route-advertise":{}},
  interface: (
    {lo:{type:"loopback", ip:{address:{($node.vtep + "/32"):{}}}}} +
    ($node.ports | map({key:.name, value: (
      {type:"swp", link:{mtu: (if .name == "p0_if" then 9000 else 1500 end)}} +
      (if .vrf then {ip:{vrf:.vrf, address:{(.address):{}}}} else {} end)
    )}) | from_entries)
  ),
  nve:{vxlan:{enable:"on", "arp-nd-suppress":"on", source:{address:$node.vtep}}},
  router:{bgp:{enable:"on"}},
  vrf:{
    default:{router:{bgp:{
      enable:"on", "autonomous-system":$node.asn, "router-id":$node.vtep,
      "address-family":(families * {"ipv4-unicast":{redistribute:{connected:{enable:"on"}}}}),
      neighbor:{p0_if:{type:"unnumbered", "peer-group":"fabric", "address-family":{"l2vpn-evpn":{enable:"on"}}}},
      "peer-group":{fabric:{"remote-as":"external", "address-family":families}}
    }}},
    vpc_100:tenant("100001"),
    vpc_200:tenant("100002")
  }
}}]
