#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Preparation-only hardware check. Both guests must already expose idle
# modeled VFs and the DPU's isolated PF endpoint. This is not an HBN test.
# Run with the installed vm client matching the host daemon, never build/bin/vm.
set -euo pipefail
host=${1:?host VM name}
dpu=${2:?DPU VM name}
pf=${3:?PF index 0 or 1}
[[ $host != "$dpu" && ( $pf == 0 || $pf == 1 ) ]]
host_interface=enp8s0f${pf}v3
dpu_interface=pf${pf}vf3
host_address=198.18.254.$((pf * 4 + 1))
dpu_address=198.18.254.$((pf * 4 + 2))
host_added=0
dpu_added=0
capture_pid=
scratch=$(mktemp -d /tmp/nico-vf-crosswire.XXXXXXXX)
cleanup() {
  local result=$?
  trap - EXIT
  if [[ -n $capture_pid ]]; then
    # The remote capture has a strict timeout. Wait for it to stop before
    # permitting another run; killing only vm shell could orphan tcpdump.
    wait "$capture_pid" || true
  fi
  if (( host_added )); then
    if ! vm shell "$host" -- sudo ip address del "$host_address/30" dev "$host_interface"; then
      printf 'WARNING: remove test address %s/30 from %s %s\n' "$host_address" "$host" "$host_interface" >&2
      result=1
    fi
  fi
  if (( dpu_added )); then
    if ! vm shell "$dpu" -- sudo ip address del "$dpu_address/30" dev "$dpu_interface"; then
      printf 'WARNING: remove test address %s/30 from %s %s\n' "$dpu_address" "$dpu" "$dpu_interface" >&2
      result=1
    fi
  fi
  printf 'VF_HARDWARE_EXIT=%s host=%s dpu=%s pf=%s logs=%s\n' "$result" "$host" "$dpu" "$pf" "$scratch"
  exit "$result"
}
trap cleanup EXIT
for item in "$host:$host_interface" "$dpu:$dpu_interface"; do
  guest=${item%:*}; interface=${item#*:}
  vm shell "$guest" -- sudo ip -j -d address show "$interface" | jq -e '
    length == 1 and all(.[]; (.ifalias | startswith("nico-vf-link:")) and
      (.master == null) and all(.addr_info[]; .family != "inet"))' >/dev/null
done
# Refuse live OVS ports as well: userspace OVS does not set a Linux master.
vm shell "$dpu" -- sudo ovs-vsctl list-ports br-sfc | awk -v name="$dpu_interface" '$0 == name { found=1 } END { exit found }'
vm shell "$dpu" -- sudo ovs-vsctl list-ports br-vpc | awk -v name="$dpu_interface" '$0 == name { found=1 } END { exit found }'
ports=$(vm shell "$dpu" -- sudo ovs-vsctl list-ports br-vpc)
grep -Fxq hostpf0 <<<"$ports"
if grep -Fxq host0 <<<"$ports"; then echo 'Raw transport still attached to PF OVS' >&2; exit 1; fi
vm shell "$dpu" -- ip -j link show host0 | jq -e '.[0].flags | index("PROMISC") != null' >/dev/null
host_mac=$(vm shell "$host" -- ip -j link show "$host_interface" | jq -er '.[0].address')
dpu_mac=$(vm shell "$dpu" -- ip -j link show "$dpu_interface" | jq -er '.[0].address')
vm shell "$host" -- sudo ip address add "$host_address/30" dev "$host_interface"
host_added=1
vm shell "$dpu" -- sudo ip address add "$dpu_address/30" dev "$dpu_interface"
dpu_added=1
vm shell "$dpu" -- sudo timeout 30 tcpdump -l -nne -i br-vpc -c 1 \
  "ether src $host_mac or ether src $dpu_mac" >"$scratch/pf-leak.log" 2>&1 &
capture_pid=$!
for attempt in {1..150}; do
  grep -q 'listening on' "$scratch/pf-leak.log" && break
  kill -0 "$capture_pid" 2>/dev/null || { cat "$scratch/pf-leak.log" >&2; exit 1; }
  sleep 0.1
done
grep -q 'listening on' "$scratch/pf-leak.log"
vm shell "$host" -- sudo ping -c 3 -W 2 -M do -s 1472 -I "$host_interface" "$dpu_address"
vm shell "$dpu" -- sudo ping -c 3 -W 2 -M do -s 1472 -I "$dpu_interface" "$host_address"
# The capture must cover BOTH directions, not expire before traffic finishes.
kill -0 "$capture_pid" 2>/dev/null || { cat "$scratch/pf-leak.log" >&2; exit 1; }
set +e
wait "$capture_pid"
capture_status=$?
set -e
capture_pid=
[[ $capture_status == 124 ]] || { cat "$scratch/pf-leak.log" >&2; exit 1; }
echo 'PASS: 1500-byte VF connectivity both ways, with no VF frames on the PF OVS bridge'
