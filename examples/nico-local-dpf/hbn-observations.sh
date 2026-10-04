#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Read-only predicates over native NVUE, iproute2, and FRR JSON, shared with
# no-VM tests. Missing state must never be treated as a successful observation.
hbn_bgp_established() {
  jq -e '.p0_if.state == "established" and .p1_if.state == "established"' >/dev/null
}
hbn_tenant_vrf() {
  jq -er '.[0].master | select(type == "string" and startswith("vpc"))'
}
hbn_l3_vnis() {
  jq -er '.evpn.vni | keys[] | tonumber'
}
hbn_tenant_address_prefix() {
  # HBN also assigns its metadata /30 to this interface with global scope.
  # Scope alone cannot identify the tenant-facing /31.
  jq -er --arg prefix "$1" '
    [.[0].addr_info[]? | select(.scope == "global") |
      select(.local | startswith($prefix)) | "\(.local)/\(.prefixlen)"] |
    if length == 1 then .[0]
    else error("expected exactly one tenant address on the HBN host interface") end'
}
hbn_route_present() {
  jq -e --arg prefix "$1" --argjson present "$2" \
    'if type != "array" then error("expected native route array") else
      any(.[]; .dst == $prefix and .protocol == "bgp") == $present end' >/dev/null
}
fabric_bgp_established() {
  jq -e --argjson count "${NICO_LOCAL_HOST_COUNT:-2}" '.ipv4Unicast.peers as $ip | .l2VpnEvpn.peers as $evpn |
    [range(1;$count + 1) | tostring as $n | "", "b" | "dpu" + $n + .] | all(.[];
      $ip[.].state == "Established" and $evpn[.].state == "Established")' >/dev/null
}
fabric_preserves_next_hop() {
  # FRR deliberately omits EVPN's default next-hop setting from running-config.
  # The misspelled "Propogated" key is FRR's actual operational JSON API.
  jq -e --arg peer "$1" \
    '.[$peer].addressFamilyInfo.l2VpnEvpn.unchangedNextHopPropogatedToNbr == true' >/dev/null
}

# supervisorctl exits 3 for a stopped process. Native DOCA must be running;
# software forwarding deliberately disables nl2doca.
hbn_nl2doca_ready() {
  case "$1:$2" in
    native:0) expected=RUNNING ;;
    software:0|software:3) expected=STOPPED ;;
    *) return 1 ;;
  esac
  printf '%s\n' "$3" | awk -v expected="$expected" '
    NF { count++; if ($1 != "nl2doca" || $2 != expected) bad=1 }
    END { exit !(count == 1 && !bad) }'
}
