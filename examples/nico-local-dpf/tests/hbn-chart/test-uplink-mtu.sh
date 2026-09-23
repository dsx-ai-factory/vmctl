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
  # transport ports retain CNI's1550. No real namespace or OVS is touched.
  declare -A mtus=([p0]=9216 [p1]=9216 [pf0sf50]=1550 [pf0sf17]=1550 [tenant]=1500)
  cat() {
    case "$1" in
      /sys/class/net/p0_if/iflink) echo 113 ;;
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
  [[ ${mtus[tenant]} == 1500 ]]
)

exercise valid
[[ $(<"$fixture/valid-writes") == update ]]
for scenario in missing absent ambiguous unrelated duplicate lookup-error update-error; do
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
