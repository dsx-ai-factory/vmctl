#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run as root in a lab guest. No VM lifecycle or cluster changes; all links
# live in uniquely named test namespaces and are removed on exit.
set -euo pipefail
binary=$(realpath "${1:?path to the built vf-link binary}")
wire_mtu=${2:-1500}
[[ $wire_mtu == 1500 || $wire_mtu == 9000 ]] || { echo 'Wire MTU must be 1500 or 9000' >&2; exit 1; }
[[ $EUID == 0 ]] || { echo 'Run this check as root inside a lab guest' >&2; exit 1; }
scratch=$(mktemp -d /tmp/nico-vf-test.XXXXXXXX)
prefix=${scratch##*/}
host=$prefix-h
dpu=$prefix-d
pod=$prefix-p
created=()
capture_pid=
cleanup() {
  if [[ -n $capture_pid ]]; then
    kill "$capture_pid" 2>/dev/null || true
    wait "$capture_pid" 2>/dev/null || true
  fi
  for ns in "${created[@]}"; do
    ip netns delete "$ns" || printf 'warning: could not remove namespace %s\n' "$ns" >&2
  done
  printf 'VF packet-check logs: %s\n' "$scratch"
}
trap cleanup EXIT
for ns in "$host" "$dpu" "$pod"; do
  ip netns add "$ns"
  created+=("$ns")
  ip -n "$ns" link set lo up
done
ip -n "$host" link add wire0 mtu "$wire_mtu" type veth peer name wire1 netns "$dpu" mtu "$wire_mtu"
ip -n "$dpu" link set wire1 name wire0
for ns in "$host" "$dpu"; do
  ip -n "$ns" link set wire0 up
  for pf in 0 1; do
    # Both ends use host naming here: this checks the transport in isolated
    # namespaces without mounting synthetic sysfs over this guest's hardware.
    ip netns exec "$ns" "$binary" --side host --wire wire0 --pf "$pf" --vf 3
  done
done
ip -n "$host" address add 198.18.0.1/30 dev wire0
ip -n "$dpu" address add 198.18.0.2/30 dev wire0
ip -n "$host" address add 192.0.2.1/30 dev enp8s0f0v3
ip -n "$dpu" address add 192.0.2.2/30 dev enp8s0f0v3
ip -n "$host" address add 192.0.2.5/30 dev enp8s0f1v3
ip -n "$dpu" address add 192.0.2.6/30 dev enp8s0f1v3

# Catch VF0 broadcast leaking to VF1. VF1 is deliberately idle here.
# Interface-specific capture works with the stock tcpdump on both Ubuntu
# and the DPU OS, without relying on libpcap ifindex expressions.
ip netns exec "$dpu" timeout 3 tcpdump -l -n -i enp8s0f1v3 -c 1 \
  'arp and src host 192.0.2.1' > "$scratch/wrong-vf.log" 2>&1 &
capture_pid=$!
sleep 0.3
ip netns exec "$host" ping -c 3 -W 1 -M do -s 1472 -I enp8s0f0v3 192.0.2.2
set +e
wait "$capture_pid"
capture_status=$?
set -e
capture_pid=
[[ $capture_status == 124 ]] || { echo 'VF isolation capture failed or saw leaked traffic' >&2; exit 1; }
ip netns exec "$host" ping -c 2 -W 1 -I enp8s0f1v3 192.0.2.6
ip netns exec "$host" ping -c 2 -W 1 -I wire0 198.18.0.2

# Inner tenant VLAN survives the hardware transport encapsulation unchanged.
for ns in "$host" "$dpu"; do
  ip -n "$ns" link add link enp8s0f0v3 name tenant123 type vlan id 123
  ip -n "$ns" link set tenant123 up
done
ip -n "$host" address add 198.19.0.1/30 dev tenant123
ip -n "$dpu" address add 198.19.0.2/30 dev tenant123
ip netns exec "$host" ping -c 2 -W 1 -M do -s 1472 -I tenant123 198.19.0.2
ip -n "$host" link delete tenant123
ip -n "$dpu" link delete tenant123

# Native host-device CNI moves and renames the VF. Restoring the hardware
# must keep that exact peer alive, not duplicate it in the root namespace.
before=$(ip -n "$host" -j link show enp8s0f0v3 | jq -er '.[0].ifindex')
ip -n "$host" link set enp8s0f0v3 netns "$pod"
ip -n "$pod" link set enp8s0f0v3 name net1
ip -n "$pod" link set net1 up
# Moving a link removes its L3 configuration. This is the test's IPAM step,
# just as native host-device CNI configures the endpoint after moving it.
ip -n "$pod" address add 192.0.2.1/30 dev net1
ip netns exec "$host" "$binary" --side host --wire wire0 --pf 0 --vf 3
[[ $(ip -n "$pod" -j link show net1 | jq -er '.[0].ifindex') == "$before" ]]
[[ $(ip -n "$host" -j link show | jq '[.[] | select(.ifname=="enp8s0f0v3")] | length') == 0 ]]
ip netns exec "$pod" ping -c 2 -W 1 -M do -s 1472 -I net1 192.0.2.2
if ip netns exec "$pod" ping -c 1 -W 1 -M do -s 1473 -I net1 192.0.2.2; then
  echo 'Oversized VF packet unexpectedly passed' >&2; exit 1
fi
ip -n "$pod" link set net1 name enp8s0f0v3
ip -n "$pod" link set enp8s0f0v3 netns "$host"
ip -n "$host" link set enp8s0f0v3 up
ip -n "$host" address add 192.0.2.1/30 dev enp8s0f0v3
ip netns exec "$host" "$binary" --side host --wire wire0 --pf 0 --vf 3
ip netns exec "$host" ping -c 2 -W 1 -I enp8s0f0v3 192.0.2.2
echo "PASS: VF Ethernet transport, isolation, PF coexistence, VLAN, MTU, namespace move/return (wire MTU $wire_mtu)"
