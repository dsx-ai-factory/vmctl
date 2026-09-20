#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Root-only guest regression. A private userspace OVS instance reproduces
# AF_PACKET delivery before ingress tc; the guest's real OVS is never changed.
set -euo pipefail
vf_binary=$(realpath "${1:?vf-link binary}")
pf_binary=$(realpath "${2:?host-link binary}")
mtu=${3:-1500}
mode=${4:-full}
[[ $EUID == 0 && ( $mtu == 1500 || $mtu == 9000 ) ]]
[[ $mode == full || $mode == pf-baseline ]]
scratch=$(mktemp -d /tmp/nico-pf-test.XXXXXXXX)
export OVS_RUNDIR=$scratch
host=${scratch##*/}-h
dpu=${scratch##*/}-d
created=()
workers=()
capture_pid=
cleanup() {
  local result=$?
  trap - EXIT
  if (( result != 0 )) && ip netns exec "$dpu" true 2>/dev/null; then
    ip -n "$dpu" -j -d link show >"$scratch/links.json" || echo 'WARNING: link snapshot failed' >&2
    ip netns exec "$dpu" tc -s filter show dev host0 ingress >"$scratch/filters.log" || echo 'WARNING: tc snapshot failed' >&2
  fi
  if [[ -n $capture_pid ]]; then
    kill "$capture_pid" 2>/dev/null || true
    wait "$capture_pid" 2>/dev/null || true
  fi
  for pid in "${workers[@]}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  for ns in "${created[@]}"; do
    if ! ip netns delete "$ns"; then
      printf 'WARNING: failed to remove test namespace %s\n' "$ns" >&2
      result=1
    fi
  done
  printf 'PF_OVS_EXIT=%s mtu=%s logs=%s\n' "$result" "$mtu" "$scratch"
  exit "$result"
}
trap cleanup EXIT
for ns in "$host" "$dpu"; do
  ip netns add "$ns"
  created+=("$ns")
  ip -n "$ns" link set lo up
done
ip -n "$host" link add wire0 mtu "$mtu" type veth peer name host0 netns "$dpu" mtu "$mtu"
ip -n "$host" link set wire0 up
ip -n "$dpu" link set host0 up
for pf in 0 1; do
  # Host naming at both ends avoids changing the guest's real sysfs mounts.
  ip netns exec "$host" "$vf_binary" --side host --wire wire0 --pf "$pf" --vf 3
  ip netns exec "$dpu" "$vf_binary" --side host --wire host0 --pf "$pf" --vf 3
  ip -n "$host" address add "192.0.2.$((pf*4+1))/30" dev "enp8s0f${pf}v3"
  ip -n "$dpu" address add "192.0.2.$((pf*4+2))/30" dev "enp8s0f${pf}v3"
done

ovsdb-tool create "$scratch/db" /usr/share/openvswitch/vswitch.ovsschema
ip netns exec "$dpu" ovsdb-server "$scratch/db" --remote="punix:$scratch/db.sock" \
  --unixctl="$scratch/db.ctl" --pidfile="$scratch/db.pid" --no-chdir >"$scratch/db.log" 2>&1 &
workers+=("$!")
for attempt in {1..50}; do
  [[ -S $scratch/db.sock ]] && break
  sleep 0.1
done
ip netns exec "$dpu" ovs-vsctl --timeout=5 --no-wait init
ip netns exec "$dpu" ovs-vswitchd "unix:$scratch/db.sock" --unixctl="$scratch/vswitchd.ctl" \
  --pidfile="$scratch/vswitchd.pid" --no-chdir >"$scratch/vswitchd.log" 2>&1 &
workers=("$!" "${workers[@]}")
# Model an existing raw-wire OVS attachment before migration. OVS remembers
# the pre-attachment flags; closing that port can undo the VF shim's later
# promiscuous setting. veth RX itself does not enforce MAC filtering like
# virtio, so explicitly assert the final flag as well as packet behavior.
ip -n "$dpu" link set host0 promisc off
ip netns exec "$dpu" ovs-vsctl --timeout=10 --may-exist add-br br-vpc \
  -- set bridge br-vpc datapath_type=netdev \
  -- --may-exist add-port br-vpc host0
# A mount namespace keeps host-link's readiness marker out of the real /run.
ip netns exec "$dpu" unshare --mount --propagation private bash -ceu '
  mount -t tmpfs tmpfs /run
  exec "$1"
' -- "$pf_binary"

for interface in host0 hostpf0 br-vpc; do
  [[ $mode != pf-baseline || $interface != hostpf0 ]] || continue
  ip netns exec "$dpu" tcpdump -l -nne -i "$interface" >"$scratch/$interface.log" 2>&1 &
  workers=("$!" "${workers[@]}")
done

# The exact same assertion fails with the old host-link: userspace OVS
# receives a pre-tc copy of the VF broadcast and delivers it on br-vpc.
if [[ $mode == full ]]; then
for pf in 0 1; do
  mac=$(ip -n "$host" -j link show "enp8s0f${pf}v3" | jq -er '.[0].address')
  ip netns exec "$dpu" timeout 4 tcpdump -l -n -e -i br-vpc -c 1 \
    "ether src $mac" >"$scratch/pf-leak-$pf.log" 2>&1 &
  capture_pid=$!
  for attempt in {1..50}; do
    grep -q 'listening on' "$scratch/pf-leak-$pf.log" && break
    sleep 0.05
  done
  grep -q 'listening on' "$scratch/pf-leak-$pf.log"
  ip netns exec "$host" ping -c 2 -W 1 -M do -s 1472 -I "enp8s0f${pf}v3" "192.0.2.$((pf*4+2))"
  set +e
  wait "$capture_pid"
  capture_status=$?
  set -e
  capture_pid=
  if [[ $capture_status != 124 ]]; then
    cat "$scratch/pf-leak-$pf.log" >&2
    echo 'FAIL: VF traffic reached the PF userspace OVS bridge (or capture failed)' >&2
    exit 1
  fi
done
[[ $(ip netns exec "$dpu" ovs-vsctl list-ports br-vpc) == hostpf0 ]]
ip -n "$dpu" -j link show host0 | jq -e '.[0].flags | index("PROMISC") != null' >/dev/null

# A restart must keep the exact endpoint and preserve both installed VF
# filters. Repeat setup after the first traffic has populated OVS state.
before=$(ip -n "$dpu" -j link show hostpf0 | jq -er '.[0].ifindex')
ip netns exec "$dpu" unshare --mount --propagation private bash -ceu '
  mount -t tmpfs tmpfs /run
  exec "$1"
' -- "$pf_binary"
[[ $(ip -n "$dpu" -j link show hostpf0 | jq -er '.[0].ifindex') == "$before" ]]
for pf in 0 1; do
  ip netns exec "$host" ping -c 1 -W 1 -M do -s 1472 -I "enp8s0f${pf}v3" "192.0.2.$((pf*4+2))"
done

# VF channels without a DPU endpoint must not fall through into PF0. Check
# both ends of the reserved VID block (2048 and 2303), not only active VFs.
for item in 0:0 1:127; do
  pf=${item%:*}; vf=${item#*:}
  interface=enp8s0f${pf}v${vf}
  ip netns exec "$host" "$vf_binary" --side host --wire wire0 --pf "$pf" --vf "$vf"
  ip -n "$host" address add 198.18.200.1/30 dev "$interface"
  mac=$(ip -n "$host" -j link show "$interface" | jq -er '.[0].address')
  ip netns exec "$dpu" timeout 3 tcpdump -l -n -e -i br-vpc -c 1 \
    "ether src $mac" >"$scratch/unassigned-$pf.log" 2>&1 &
  capture_pid=$!
  for attempt in {1..50}; do
    grep -q 'listening on' "$scratch/unassigned-$pf.log" && break
    sleep 0.05
  done
  grep -q 'listening on' "$scratch/unassigned-$pf.log"
  if ip netns exec "$host" ping -c 1 -W 1 -I "$interface" 198.18.200.2; then
    echo 'An unassigned VF unexpectedly received a response' >&2; exit 1
  fi
  set +e
  wait "$capture_pid"
  capture_status=$?
  set -e
  capture_pid=
  [[ $capture_status == 124 ]] || { cat "$scratch/unassigned-$pf.log" >&2; exit 1; }
  ip -n "$host" address del 198.18.200.1/30 dev "$interface"
done
fi

# Untagged PF Ethernet and a tenant VLAN must still traverse userspace OVS
# at the entire wire MTU in BOTH directions. The test bridge owns only L2.
ip -n "$host" address add 198.18.0.1/30 dev wire0
ip -n "$dpu" address add 198.18.0.2/30 dev br-vpc
ip -n "$dpu" link set br-vpc mtu "$mtu"
ip netns exec "$host" ping -c 2 -W 1 -M do -s "$((mtu-28))" -I wire0 198.18.0.2
ip netns exec "$dpu" ping -c 2 -W 1 -M do -s "$((mtu-28))" -I br-vpc 198.18.0.1
for tag in 802.1Q:123 802.1Q:2051 802.1ad:123; do
  printf 'PF VLAN transparency: %s\n' "$tag"
  protocol=${tag%:*}; vid=${tag#*:}
  ip -n "$host" link add link wire0 name tenant123 type vlan protocol "$protocol" id "$vid"
  ip -n "$dpu" link add link br-vpc name tenant123 type vlan protocol "$protocol" id "$vid"
  for ns in "$host" "$dpu"; do ip -n "$ns" link set tenant123 up; done
  ip -n "$host" address add 198.19.0.1/30 dev tenant123
  ip -n "$dpu" address add 198.19.0.2/30 dev tenant123
  ip netns exec "$host" ping -c 2 -W 1 -M do -s "$((mtu-28))" -I tenant123 198.19.0.2
  ip netns exec "$dpu" ping -c 2 -W 1 -M do -s "$((mtu-28))" -I tenant123 198.19.0.1
  for ns in "$host" "$dpu"; do ip -n "$ns" link delete tenant123; done
done
echo "PASS ($mode): real userspace OVS packet checks"
