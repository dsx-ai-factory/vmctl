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

# CNI sets both ends of an SF veth to the initial service MTU. Native HBN may
# subsequently raise the pod endpoint to 9216. The userspace OVS transport
# enforces the representor MTU, dropping larger BGP updates and
# encapsulated traffic if it stays at 1550. Keep the two uplink transports at
# hardware capacity; do not change any tenant endpoint or routing policy.
# Resolve native SFs by SF number and PCI parent; legacy veths use ifindex.
# Validate both before making one atomic OVSDB update.
set -- set interface p0 "mtu_request=$mtu" -- set interface p1 "mtu_request=$mtu"
previous=
for endpoint in p0_if p1_if; do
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
  [ "$peer" != "$previous" ] || fail 'uplinks share a representor'
  previous=$peer
  set -- "$@" -- set interface "$peer" "mtu_request=$mtu"
done
chroot /host /usr/bin/ovs-vsctl --timeout=15 "$@" || fail 'OVSDB MTU update failed'
