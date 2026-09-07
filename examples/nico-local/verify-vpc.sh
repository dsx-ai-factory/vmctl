#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-600}
RETRY_DELAY_SECONDS=${NICO_LOCAL_VPC_RETRY_DELAY_SECONDS:-5}
HOST_1_ADDRESS=${NICO_LOCAL_HOST_1_ADDRESS:-10.123.0.3}
HOST_2_ADDRESS=${NICO_LOCAL_HOST_2_ADDRESS:-10.123.0.4}
HOST_3_ADDRESS=${NICO_LOCAL_HOST_3_ADDRESS:-10.123.0.5}

dpu_vni() {
  number=$1
  "$VM_BIN" shell "nico-local-dpu-$number" -- sh -ec '
    sudo -n ovs-vsctl show >/dev/null
    if ! sudo -n ovs-vsctl br-exists br-vpc >/dev/null 2>&1; then
      printf "null\n"
      exit 0
    fi
    sudo -n ovs-vsctl get interface vxlan0 options:key | sed "s/\"//g"
  '
}

require_host_address() {
	number=$1
	expected=$2
	if ! addresses=$("$VM_BIN" shell "nico-local-host-$number" -- \
		ip -4 -o address show dev host0); then
		echo "could not inspect NICo-local host $number" >&2
		exit 1
	fi
	if ! printf '%s\n' "$addresses" | grep -Fq " inet $expected/"; then
		echo "NICo-local host $number does not own expected address $expected" >&2
		exit 1
	fi
}

wait_for_host_ready() {
	number=$1
	machine=nico-local-host-$number
	deadline=$(( $(date +%s) + WAIT_SECONDS ))
	while ! "$VM_BIN" shell "$machine" -- \
		test -f /run/vm-nico-local-host-ready >/dev/null 2>&1; do
		[ "$(date +%s)" -lt "$deadline" ] || {
			echo "$machine did not become ready within ${WAIT_SECONDS}s" >&2
			return 1
		}
		sleep "$RETRY_DELAY_SECONDS"
	done
}

host_ping_state() {
  source=$1
  destination=$2
	if ! state=$("$VM_BIN" shell "nico-local-host-$source" -- \
		sh -ec 'command -v ping >/dev/null; if ping -c 3 -W 1 "$1" >/dev/null 2>&1; then printf "reachable\n"; else printf "unreachable\n"; fi' \
		_ "$destination"); then
		echo "could not test connectivity from NICo-local host $source" >&2
		return 1
	fi
	case "$state" in
		reachable|unreachable) printf '%s\n' "$state" ;;
		*) echo "NICo-local host $source returned an invalid connectivity result: $state" >&2; return 1 ;;
	esac
}

for number in 1 2 3; do
	wait_for_host_ready "$number"
done

require_host_address 1 "$HOST_1_ADDRESS"
require_host_address 2 "$HOST_2_ADDRESS"
require_host_address 3 "$HOST_3_ADDRESS"

deadline=$(( $(date +%s) + WAIT_SECONDS ))
while :; do
	if ! vni1=$(dpu_vni 1); then
		echo "could not inspect NICo-local DPU 1" >&2
		exit 1
	fi
	if ! vni2=$(dpu_vni 2); then
		echo "could not inspect NICo-local DPU 2" >&2
		exit 1
	fi
	if ! vni3=$(dpu_vni 3); then
		echo "could not inspect NICo-local DPU 3" >&2
		exit 1
	fi

	if [ "$vni1" != null ] && [ "$vni1" = "$vni2" ] && [ "$vni3" != "$vni1" ]; then
		for number in 1 3; do
			if ! "$VM_BIN" shell "nico-local-host-$number" -- \
				sudo -n ip neigh flush dev host0 >/dev/null; then
				echo "could not flush neighbors on NICo-local host $number" >&2
				exit 1
			fi
		done
		ping_1_to_2=$(host_ping_state 1 "$HOST_2_ADDRESS") || exit 1
		ping_1_to_3=$(host_ping_state 1 "$HOST_3_ADDRESS") || exit 1
		ping_3_to_1=$(host_ping_state 3 "$HOST_1_ADDRESS") || exit 1
		if [ "$ping_1_to_2" = reachable ] && \
			[ "$ping_1_to_3" = unreachable ] && \
			[ "$ping_3_to_1" = unreachable ]; then
			break
		fi
  fi

  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "VPC dataplane did not converge within ${WAIT_SECONDS}s" >&2
    printf 'dpu1_vni=%s\ndpu2_vni=%s\ndpu3_vni=%s\n' "$vni1" "$vni2" "$vni3" >&2
    exit 1
  }
  sleep 5
done

for number in 1 2 3; do
  case $number in
    1) vni=$vni1 ;;
    2) vni=$vni2 ;;
		3) vni=$vni3 ;;
	esac
	if [ "$vni" = null ]; then
		continue
	fi
  if ! flows=$("$VM_BIN" shell "nico-local-dpu-$number" -- \
      sudo -n ovs-ofctl -O OpenFlow13 dump-flows br-vpc); then
    echo "could not inspect NICo-local DPU $number flows" >&2
    exit 1
  fi
  if printf '%s\n' "$flows" | grep -Eq 'dl_vlan|mod_vlan_vid|strip_vlan|push_vlan|pop_vlan'; then
    echo "DPU $number unexpectedly programs host-side VLAN actions" >&2
    printf '%s\n' "$flows" >&2
    exit 1
  fi
done

echo "hosts 1 and 2 share VNI $vni1 and can communicate"
if [ "$vni3" != null ]; then
  echo "host 3 remains isolated on VNI $vni3"
else
  echo "host 3 remains isolated with no allocated dataplane"
fi
