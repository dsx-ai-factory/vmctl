#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
script=$example_dir/src/hbn-chart/files/configure-uplink-mtu.sh
fixture=$(mktemp -d /tmp/nico-hbn-uplink-mtu.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT

exercise() (
  scenario=$1
  # Match the observed run: pod endpoints have MTU9216 while the paired
  # uplink transports retain CNI's 1550 and the host transport retains 1500.
  # No real namespace or OVS is touched.
  declare -A mtus=([p0]=9216 [p1]=9216 [pf0sf50]=1550 [pf0sf17]=1550 [pf0sf20]=1500 [tenant]=1500)
  cat() {
    case "$1" in
      /sys/class/net/p0_if/iflink) echo 113 ;;
      /sys/class/net/pf0hpf_if/iflink) echo 88 ;;
      /sys/class/net/p1_if/iflink)
        [[ $scenario != missing ]] || return 1
        echo 47 ;;
      *) echo 'unexpected sysfs read' >&2; return 1 ;;
    esac
  }
  chroot() {
    [[ $1 == /host && $2 == /usr/bin/ovs-vsctl && $3 == --timeout=15 ]] || return 1
    shift 3
    if [[ $1 == --format=csv ]]; then
      [[ "$*" == '--format=csv --data=bare --no-headings --columns=name find Interface ifindex='*' type=system' ]] || return 1
      case "$7" in
        ifindex=113) echo pf0sf50 ;;
        ifindex=88)
          [[ $scenario != missing-host ]] || return 1
          if [[ $scenario == duplicate-host ]]; then echo pf0sf50; else echo pf0sf20; fi ;;
        ifindex=47)
          case "$scenario" in
            absent) return 0 ;;
            ambiguous) printf 'pf0sf17\npf0sf18\n' ;;
            unrelated) echo tenant ;;
            duplicate) echo pf0sf50 ;;
            lookup-error) return 1 ;;
            *) echo pf0sf17 ;;
          esac ;;
        *) return 1 ;;
      esac
      return
    fi
    printf 'update\n' >>"$fixture/$scenario-writes"
    [[ $scenario != update-error ]] || return 1
    while (( $# )); do
      [[ $1 == set && $2 == interface && $4 == mtu_request=9216 ]] || return 1
      mtus[$3]=${4#mtu_request=}
      shift 4
      if (( $# )); then [[ $1 == -- ]] || return 1; shift; fi
    done
  }
  set -- 9216
  source "$script"
  [[ ${mtus[pf0sf50]} == 9216 && ${mtus[pf0sf17]} == 9216 ]]
  [[ ${mtus[pf0sf20]} == 9216 ]]
  [[ ${mtus[tenant]} == 1500 ]]
)

exercise valid
[[ $(<"$fixture/valid-writes") == update ]]
for scenario in missing missing-host absent ambiguous unrelated duplicate duplicate-host lookup-error update-error; do
  if exercise "$scenario" >"$fixture/$scenario.log" 2>&1; then
    echo "Invalid uplink configuration unexpectedly succeeded: $scenario" >&2
    exit 1
  fi
  grep -Fq 'Cannot configure modeled HBN uplinks:' "$fixture/$scenario.log"
  if [[ $scenario != update-error ]]; then
    [[ ! -e $fixture/$scenario-writes ]]
  fi
done
echo 'HBN uplink transports retain hardware MTU; invalid peers fail before mutation'

# Native SFs have no veth peer: match SF number and PCI parent, allowing udev names.
mkdir -p "$fixture/native/0000:03:00.0" "$fixture/pod" "$fixture/host"
for spec in p0_if:38:en3f0pf0sf38 p1_if:7:en3f0pf0sf7 pf0hpf_if:20:en3f0pf0sf20 pf0vf0_if:9:en3f0pf0sf9; do
  IFS=: read -r endpoint number representor <<<"$spec"
  mkdir -p "$fixture/native/0000:03:00.0/sf.$number" "$fixture/pod/$endpoint" "$fixture/host/$representor"
  echo "$number" >"$fixture/native/0000:03:00.0/sf.$number/sfnum"
  ln -s "$fixture/native/0000:03:00.0/sf.$number" "$fixture/pod/$endpoint/device"
  ln -s "$fixture/native/0000:03:00.0" "$fixture/host/$representor/device"
  echo "pf0sf$number" >"$fixture/host/$representor/phys_port_name"
done
(
  export NICO_LOCAL_NET_SYSFS_ROOT="$fixture/pod" NICO_LOCAL_HOST_NET_SYSFS_ROOT="$fixture/host"
  chroot() { printf '%s\n' "$*" >"$fixture/native-update"; }
  set -- 9216
  source "$script"
)
grep -Fq 'set interface en3f0pf0sf38 mtu_request=9216 -- set interface en3f0pf0sf7 mtu_request=9216' "$fixture/native-update"

grep -Fq "set interface en3f0pf0sf20 mtu_request=9216" "$fixture/native-update"
grep -Fq "set interface en3f0pf0sf9 mtu_request=9216" "$fixture/native-update"
