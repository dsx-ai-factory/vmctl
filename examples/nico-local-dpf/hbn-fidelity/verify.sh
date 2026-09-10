#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ ${HBN_FIDELITY_DISPOSABLE:-} == 1 && $EUID == 0 ]] || {
  echo 'This verifier belongs in the disposable HBN slice VM.' >&2
  exit 1
}
source /opt/nico-hbn-fidelity/observations.sh
http_pids=()
verify_exit() {
  local result=$? pid stopped
  trap - EXIT
  for pid in "${http_pids[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then
      if ! kill "$pid"; then
        echo "warning: could not stop owned HTTP fixture process: $pid" >&2
        result=1
      fi
    fi
    stopped=0
    wait "$pid" || stopped=$?
    if [[ $stopped != 0 && $stopped != 143 ]]; then
      echo "warning: owned HTTP fixture exited unexpectedly: $pid (exit $stopped)" >&2
      result=1
    fi
  done
  exit "$result"
}
trap verify_exit EXIT

api() {
  podman exec "hbn-$1" curl -fsS --max-time 5 --unix-socket /run/nvue/nvue.sock \
    "http://localhost/nvue_v1/$2"
}

wait_for() {
  local description=$1 result
  shift
  for ((attempt=1; attempt<=${HBN_WAIT_ATTEMPTS:-60}; attempt++)); do
    if "$@"; then
      printf 'PASS: %s\n' "$description"
      return 0
    else
      result=$?
      if [[ $result != 1 ]]; then
        echo "Failed while checking: $description (exit $result)" >&2
        return "$result"
      fi
    fi
    sleep 1
  done
  echo "Timed out: $description" >&2
  return 1
}

bgp_state() {
  local data
  data=$(api "$1" vrf/default/router/bgp/neighbor) || return 2
  if [[ $2 == established ]]; then
    jq -e '.p0_if.state == "established"' <<< "$data" >/dev/null
  else
    jq -e '.p0_if.state != null and .p0_if.state != "established"' <<< "$data" >/dev/null
  fi
}

route_present() {
  local data
  data=$(podman exec "hbn-$1" ip -j route show vrf "$2") || return 2
  jq -e --arg prefix "$3" --argjson present "$4" \
    'any(.[]; .dst == $prefix and .protocol == "bgp") == $present' <<< "$data" >/dev/null
}

link_state() {
  local data
  data=$(api "$1" interface/p0_if) || return 2
  nvue_link_is "$2" <<< "$data"
}

reachable() {
  ip netns exec "$1" ping -q -c 1 -W 1 "$2" >/dev/null
}

traffic() {
  wait_for "$1 reaches $2" reachable "$1" "$2"
  # After convergence require all probes, not ping's usual 'any reply' success.
  ip netns exec "$1" ping -q -c 3 -w 5 "$2"
}

full_packet() {
  ip netns exec "$1" ping -q -c 3 -w 5 -M do -s 1472 "$2"
  printf 'PASS: %s reaches %s with full 1500-byte IPv4 packets\n' "$1" "$2"
}

http_matches() {
  local response
  response=$(ip netns exec "$1" curl --noproxy '*' -fsS --connect-timeout 2 --max-time 5 \
    "http://$2:8080/") || return 1
  http_endpoint_is "$3" <<< "$response"
}

http_matrix() {
  wait_for 'tenant A HTTP reaches only remote A' http_matches tenant-a1 10.10.1.1 remote-a
  wait_for 'tenant B HTTP reaches only remote B' http_matches tenant-b1 10.10.1.1 remote-b
  wait_for 'remote A HTTP reaches only tenant A' http_matches remote-a 10.10.0.1 tenant-a1
  wait_for 'remote B HTTP reaches only tenant B' http_matches remote-b 10.10.0.1 tenant-b1
}

unreachable() {
  local result
  if ip netns exec "$1" ping -q -c 2 -W 1 "$2"; then
    echo "Unexpected forwarding: $1 -> $2" >&2
    return 1
  else
    result=$?
    [[ $result == 1 ]] || { echo "Ping execution failed, not a reachability result: $result" >&2; return "$result"; }
  fi
  printf 'PASS: %s cannot reach %s\n' "$1" "$2"
}

apply() {
  podman exec "hbn-$1" nv config apply --assume-yes
}

for side in left right; do
  wait_for "$side native BGP established" bgp_state "$side" established
  wait_for "$side native fabric carrier up" link_state "$side" up
  podman exec "hbn-$side" nv show interface
  podman exec "hbn-$side" vtysh -c 'show bgp l2vpn evpn route'
  podman exec "hbn-$side" vtysh -c 'show evpn vni'
  # The offload service is explicitly stopped, not reported healthy.
  status=$(podman exec "hbn-$side" supervisorctl status nl2doca) || [[ $? == 3 ]]
  [[ $status == *STOPPED* ]]
done
for vrf in vpc_100 vpc_200; do
  wait_for "$vrf learned remote prefix" route_present left "$vrf" 10.10.1.0/31 true
  wait_for "$vrf learned return prefix" route_present right "$vrf" 10.10.0.0/31 true
done
# HTTP endpoints are test workloads, not networking shims. Different response
# bodies distinguish the two tenants even though they use identical IPs.
for endpoint in tenant-a1 tenant-b1 remote-a remote-b; do
  if [[ $endpoint == remote-* ]]; then address=10.10.1.1; else address=10.10.0.1; fi
  directory="/opt/nico-hbn-fidelity/http/$endpoint"
  install -d -m 0755 "$directory"
  printf '%s\n' "$endpoint" > "$directory/index.html"
  ip netns exec "$endpoint" python3 -m http.server 8080 --bind "$address" --directory "$directory" \
    > "$directory/server.log" 2>&1 &
  http_pids+=("$!")
done
traffic tenant-a1 10.10.0.3
traffic tenant-b1 10.10.0.3
traffic tenant-a1 10.10.1.1
traffic tenant-b1 10.10.1.1
traffic remote-a 10.10.0.1
traffic remote-b 10.10.0.1
full_packet tenant-a1 10.10.1.1
full_packet tenant-b1 10.10.1.1
full_packet remote-a 10.10.0.1
full_packet remote-b 10.10.0.1
http_matrix

# Native discovery must expose live counters, not a synthetic "up" answer.
before=$(api left interface/pf0hpf_if | jq -er '.link.stats["in-pkts"] | tonumber')
traffic tenant-a1 10.10.1.1
after=$(api left interface/pf0hpf_if | jq -er '.link.stats["in-pkts"] | tonumber')
(( after > before ))
echo 'PASS: native NVUE ingress counters increased with real packets'
podman exec hbn-left nv set interface pf0vf0_if link mtu 1400
apply left
api left interface/pf0vf0_if | jq -e '(.link.mtu | tonumber) == 1400' >/dev/null
podman exec hbn-left /usr/sbin/ip -j link show dev pf0vf0_if | jq -e '.[0].mtu == 1400' >/dev/null
echo 'PASS: NVUE MTU agrees with kernel MTU (not a PMTU test)'

# Same address space, different VRFs: withdrawing A must not affect B.
podman exec hbn-right nv set vrf vpc_100 router bgp address-family ipv4-unicast route-export to-evpn enable off
apply right
wait_for 'tenant A remote route withdrawn' route_present left vpc_100 10.10.1.0/31 false
unreachable tenant-a1 10.10.1.1
traffic tenant-b1 10.10.1.1
wait_for 'tenant B HTTP survives tenant A withdrawal' http_matches tenant-b1 10.10.1.1 remote-b
bgp_state left established
podman exec hbn-right nv set vrf vpc_100 router bgp address-family ipv4-unicast route-export to-evpn enable on
apply right
wait_for 'tenant A remote route restored' route_present left vpc_100 10.10.1.0/31 true
traffic tenant-a1 10.10.1.1

# Actual carrier loss drives native observation and protocol withdrawal.
podman exec hbn-right ip link set dev p0_if down
if [[ ${HBN_FIDELITY_TOPOLOGY:-direct} == tor ]]; then
  # The other DPU's physical uplink and its ToR session remain healthy. Let
  # native BGP hold-time expiration withdraw the failed peer's routes; do not
  # synthesize carrier loss on an independent wire or shorten native timers.
  wait_for 'right native NVUE observes carrier down' link_state right down
  wait_for 'right native BGP leaves established' bgp_state right down
  bgp_state left established
  link_state left up
  export HBN_WAIT_ATTEMPTS=240
else
  wait_for 'native NVUE observes carrier down' link_state left down
  wait_for 'native BGP leaves established' bgp_state left down
fi
for vrf in vpc_100 vpc_200; do
  wait_for "$vrf loses remote route" route_present left "$vrf" 10.10.1.0/31 false
done
unreachable tenant-a1 10.10.1.1
unreachable tenant-b1 10.10.1.1
traffic tenant-a1 10.10.0.3
traffic tenant-b1 10.10.0.3
podman exec hbn-right ip link set dev p0_if up
wait_for 'right native carrier recovers' link_state right up
wait_for 'right native BGP recovers' bgp_state right established
wait_for 'native carrier recovers' link_state left up
wait_for 'native BGP recovers' bgp_state left established
traffic tenant-a1 10.10.1.1
traffic tenant-b1 10.10.1.1
traffic remote-a 10.10.0.1
traffic remote-b 10.10.0.1
full_packet tenant-a1 10.10.1.1
full_packet tenant-b1 10.10.1.1
full_packet remote-a 10.10.0.1
full_packet remote-b 10.10.0.1
http_matrix

echo 'PASS: real-HBN routing/discovery acceptance slice'
echo 'UNSUPPORTED: routed ACL enforcement, offload, DPF service-chain integration, and NICo end-to-end integration.'
