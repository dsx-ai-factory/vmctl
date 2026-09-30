#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu

fail() { echo "Cannot configure modeled HBN uplinks: $*" >&2; exit 1; }
[ "$#" -eq 1 ] || fail 'expected the hardware MTU'
mtu=$1
case "$mtu" in ''|*[!0-9]*) fail 'invalid hardware MTU' ;; esac
[ "$mtu" -ge 1280 ] && [ "$mtu" -le 65535 ] || fail 'invalid hardware MTU'
net_sysfs=${NICO_LOCAL_NET_SYSFS_ROOT:-/sys/class/net}
host_net_sysfs=${NICO_LOCAL_HOST_NET_SYSFS_ROOT:-/host/sys/class/net}

# CNI initially requests MTU 1500. HBN subsequently raises its SF endpoints,
# but software OVS still enforces the representor's original MTU. Give uplink
# and host PF/VF transports hardware capacity without changing endpoint MTUs
# or routing policy. Resolve native SFs by SF number and PCI parent; legacy
# veths use ifindex. Validate every peer before one atomic OVSDB update.
set -- set interface p0 "mtu_request=$mtu" -- set interface p1 "mtu_request=$mtu"
seen=" "
for endpoint in p0_if p1_if pf0hpf_if "$net_sysfs"/pf*vf*_if; do
  case "$endpoint" in
    "$net_sysfs"/*) [ -d "$endpoint" ] || continue; endpoint=${endpoint##*/} ;;
  esac
  if [ -f "$net_sysfs/$endpoint/device/sfnum" ]; then
    sfnum=$(cat "$net_sysfs/$endpoint/device/sfnum") || fail "cannot read $endpoint SF number"
    case "$sfnum" in ''|*[!0-9]*) fail "invalid $endpoint SF number" ;; esac
    device=$(readlink -f "$net_sysfs/$endpoint/device") || fail "cannot resolve $endpoint device"
    parent=${device%/*}
    peer=
    for candidate in "$host_net_sysfs"/*; do
      [ -f "$candidate/phys_port_name" ] || continue
      identity=$(cat "$candidate/phys_port_name" 2>/dev/null) || continue
      case "$identity" in pf0sf"$sfnum"|pf1sf"$sfnum") ;; *) continue ;; esac
      candidate_device=$(readlink -f "$candidate/device") || fail 'cannot resolve representor device'
      [ "${candidate_device##*/}" = "${parent##*/}" ] || continue
      [ -z "$peer" ] || fail "$endpoint has an ambiguous SF representor"
      peer=${candidate##*/}
    done
    [ -n "$peer" ] || fail "$endpoint does not have a native SF representor"
  else
    peer_index=$(cat "$net_sysfs/$endpoint/iflink") || fail "cannot read $endpoint peer"
    case "$peer_index" in ''|*[!0-9]*|0) fail "invalid $endpoint peer index" ;; esac
    peer=$(chroot /host /usr/bin/ovs-vsctl --timeout=15 --format=csv --data=bare \
      --no-headings --columns=name find Interface "ifindex=$peer_index" type=system) ||
      fail "cannot resolve $endpoint representor"
    case "$peer" in
      pf0sf*) number=${peer#pf0sf} ;;
      pf1sf*) number=${peer#pf1sf} ;;
      *) fail "$endpoint does not have a modeled SF representor" ;;
    esac
    case "$number" in ''|*[!0-9]*) fail "$endpoint has an ambiguous SF representor" ;; esac
  fi
  case "$seen" in *" $peer "*) fail 'HBN endpoints share a representor' ;; esac
  seen="$seen$peer "
  set -- "$@" -- set interface "$peer" "mtu_request=$mtu"
done
chroot /host /usr/bin/ovs-vsctl --timeout=15 "$@" || fail 'OVSDB MTU update failed'
