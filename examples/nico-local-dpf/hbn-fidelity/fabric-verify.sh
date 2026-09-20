#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $EUID == 0 && -f /run/nico-fabric-ready ]]
cd /opt/nico-hbn-fidelity
source ./observations.sh
summary=$(vtysh -c 'show bgp summary json')
printf '%s\n' "$summary"
fabric_two_peers_established <<< "$summary"
for peer in dpu1 dpu2; do
  vtysh -c "show bgp neighbors $peer json" |
    jq -e --arg peer "$peer" \
      '.[$peer].addressFamilyInfo.l2VpnEvpn.unchangedNextHopPropogatedToNbr == true' >/dev/null
done
for side in left right; do
  vtep=$(jq -er --arg side "$side" '.[$side].vtep' topology.json)
  ip -j route show "$vtep/32" | fabric_vtep_route_present "$vtep"
done
ip -d -j link show | fabric_transit_only
vtysh -c 'show bgp l2vpn evpn route'
echo 'PASS: stock-FRR ToR has two real IPv4/EVPN peers, learned VTEPs, unchanged EVPN next hops, and no tenant termination'
