#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-native-hbn-test.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
source "$example_dir/hbn-observations.sh"
NICO_LOCAL_HOST_COUNT=2
jq -n '{machines:[]}' | jq -e --argjson count 2 --argjson allow_empty true -f "$example_dir/dpu/build/native-stack.jq" >/dev/null
if jq -n '{machines:[]}' | jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/build/native-stack.jq" >/dev/null; then
  echo 'provisioning accepted an absent native stack' >&2; exit 1
fi
native_stack=$(jq -n '{machines:([
  range(1;3) | tostring as $n | {name:("nico-local-dpf-dpu-" + $n),nics:[
    {slot:1,native_device:"nic-client",network_name:("nico-local-dpf-uplink-" + $n)},
    {slot:2,native_device:"nic-fabric-b",network_name:("nico-local-dpf-uplink-" + $n + "b")}],
    devices:[{name:"nic-client",port:"dpu",descriptor:{ports:{dpu:{network:true}}}},
      {name:"nic-fabric-b",port:"dpu-b",descriptor:{ports:{"dpu-b":{network:true}}}}]}
] + [{name:"nico-local-dpf-tor",nics:([range(1;17) | tostring as $n | "", "b" |
  {network_name:("nico-local-dpf-uplink-" + $n + .)}] + [{network_name:"nico-local-dpf-fabric"}])}])}')
jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/build/native-stack.jq" <<< "$native_stack" >/dev/null
if jq '.machines[0].nics[0].network_name="nico-local-dpf-fabric"' <<< "$native_stack" |
    jq -e --argjson count 2 --argjson allow_empty true -f "$example_dir/dpu/build/native-stack.jq" >/dev/null; then
  echo 'old shared-fabric stack passed native preflight' >&2; exit 1
fi
if jq '(.machines[] | select(.name == "nico-local-dpf-dpu-2").nics) |= map(select(.slot != 2))' <<< "$native_stack" |
    jq -e --argjson count 2 --argjson allow_empty false -f "$example_dir/dpu/build/native-stack.jq" >/dev/null; then
  echo 'missing second DPU uplink passed native preflight' >&2; exit 1
fi
hbn_bgp_established <<< '{"p0_if":{"state":"established"},"p1_if":{"state":"established"}}'
[[ $(hbn_tenant_vrf <<< '[{"master":"vpc_100"}]') == vpc_100 ]]
[[ $(hbn_l3_vnis <<< '{"evpn":{"vni":{"100001":{}}}}') == 100001 ]]
[[ $(hbn_tenant_address_prefix 10.123.0. <<< '[{"addr_info":[{"scope":"global","local":"169.254.169.253","prefixlen":30},{"scope":"global","local":"10.123.0.0","prefixlen":31}]}]') == 10.123.0.0/31 ]]
for addresses in '[]' '[{"addr_info":[]}]' \
  '[{"addr_info":[{"scope":"global","local":"169.254.169.253","prefixlen":30}]}]' \
  '[{"addr_info":[{"scope":"global","local":"10.123.0.0","prefixlen":31},{"scope":"global","local":"10.123.0.2","prefixlen":31}]}]'; do
  if hbn_tenant_address_prefix 10.123.0. <<< "$addresses" >/dev/null 2>&1; then
    echo 'missing or ambiguous tenant prefix was accepted' >&2; exit 1
  fi
done
hbn_route_present 10.123.0.2/31 true <<< '[{"dst":"10.123.0.2/31","protocol":"bgp"}]'
hbn_route_present 10.123.0.2/31 false <<< '[]'
for missing in '{}' '{"p0_if":{"state":"idle"}}' \
  '{"p0_if":{"state":"established"}}' \
  '{"p0_if":{"state":"established"},"p1_if":{"state":"idle"}}'; do
  if hbn_bgp_established <<< "$missing"; then
    echo 'absent/down BGP was reported established' >&2; exit 1
  fi
done
for wrong in '[]' '[{"dst":"10.123.0.2/31","protocol":"static"}]' '[{"dst":"10.123.0.0/31","protocol":"bgp"}]'; do
  if hbn_route_present 10.123.0.2/31 true <<< "$wrong"; then
    echo 'missing remote BGP route was reported present' >&2; exit 1
  fi
done
bgp=$(jq -n '["dpu1","dpu2","dpu1b","dpu2b"] | map({key:.,value:{state:"Established"}}) | from_entries | {ipv4Unicast:{peers:.},l2VpnEvpn:{peers:.}}')
fabric_bgp_established <<< "$bgp"
fabric_preserves_next_hop dpu1 <<< '{"dpu1":{"addressFamilyInfo":{"l2VpnEvpn":{"unchangedNextHopPropogatedToNbr":true}}}}'
if fabric_preserves_next_hop dpu1 <<< '{"dpu1":{"addressFamilyInfo":{"ipv4Unicast":{"unchangedNextHopPropogatedToNbr":true}}}}'; then
  echo 'IPv4 policy was mistaken for EVPN next-hop preservation' >&2; exit 1
fi
if jq '.l2VpnEvpn.peers.dpu2.state = "Idle"' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored a failed EVPN peer' >&2; exit 1
fi
if jq '.l2VpnEvpn.peers.dpu2b.state = "Idle"' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored a failed second uplink' >&2; exit 1
fi
if jq 'del(.ipv4Unicast.peers.dpu2b)' <<< "$bgp" | fabric_bgp_established; then
  echo 'fabric verification ignored an absent second uplink' >&2; exit 1
fi

mkdir "$fixture/apparmor"
printf '%s\n' 'include if exists <local/bgpd>' > "$fixture/apparmor/bgpd"
printf '%s\n' '#include <local/usr.sbin.rsyslogd>' > "$fixture/apparmor/usr.sbin.rsyslogd"
sh "$example_dir/dpu/build/configure-hbn-apparmor.sh" "$fixture/apparmor"
sh "$example_dir/dpu/build/configure-hbn-apparmor.sh" "$fixture/apparmor"
[[ $(grep -Fc 'signal (receive) peer=unconfined,' "$fixture/apparmor/local/bgpd") == 1 ]]
[[ $(grep -Fc 'signal (receive) peer=runc,' "$fixture/apparmor/local/bgpd") == 1 ]]
[[ $(grep -Fc '/{usr/,}sbin/rotate_now rix,' "$fixture/apparmor/local/usr.sbin.rsyslogd") == 1 ]]
[[ $(grep -Fc 'signal (receive) peer=runc,' "$fixture/apparmor/local/usr.sbin.rsyslogd") == 1 ]]
[[ $(grep -Fc '/var/lib/logrotate/** rwk,' "$fixture/apparmor/local/usr.sbin.rsyslogd") == 1 ]]
printf '%s\n' 'unexpected profile' > "$fixture/apparmor/staticd"
if sh "$example_dir/dpu/build/configure-hbn-apparmor.sh" "$fixture/apparmor" >/dev/null 2>&1; then
  echo 'missing local AppArmor include was accepted' >&2
  exit 1
fi

echo 'HBN route observations, native stack preflight, and AppArmor configuration passed.'
