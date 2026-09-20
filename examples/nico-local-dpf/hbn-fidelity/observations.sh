#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# NVUE's CLI displays "up", but its native REST representation is {"up":{}}.
# Query the actual operational response; never substitute applied intent.
nvue_link_is() {
  jq -e --arg state "$1" '.link.state | has($state)' >/dev/null
}

fabric_two_peers_established() {
  jq -e '.ipv4Unicast.peers as $ip | .l2VpnEvpn.peers as $evpn |
    ["dpu1", "dpu2"] | all(.[];
      $ip[.].state == "Established" and $evpn[.].state == "Established")' >/dev/null
}

fabric_vtep_route_present() {
  jq -e --arg prefix "$1" 'any(.[];
    (.dst == $prefix or .dst == ($prefix + "/32")) and .protocol == "bgp")' >/dev/null
}

fabric_transit_only() {
  jq -e 'all(.[]; .linkinfo.info_kind != "vxlan" and .linkinfo.info_kind != "vrf")' >/dev/null
}

http_endpoint_is() {
  local response
  response=$(cat) || return 2
  [[ $response == "$1" ]]
}
