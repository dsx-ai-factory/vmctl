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

# CNI sets both ends of an SF veth to the initial service MTU. Native HBN may
# subsequently raise the pod endpoint to 9216. The userspace OVS transport
# enforces the representor MTU, dropping larger BGP updates and
# encapsulated traffic if it stays at 1550. Keep the two uplink transports at
# hardware capacity; do not change any tenant endpoint or routing policy.
# Resolve the paired OVS ports by kernel ifindex, not allocation-order names.
# Validate both before making one atomic OVSDB update.
set -- set interface p0 "mtu_request=$mtu" -- set interface p1 "mtu_request=$mtu"
previous=
for endpoint in p0_if p1_if; do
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
  [ "$peer" != "$previous" ] || fail 'uplinks share a representor'
  previous=$peer
  set -- "$@" -- set interface "$peer" "mtu_request=$mtu"
done
chroot /host /usr/bin/ovs-vsctl --timeout=15 "$@" || fail 'OVSDB MTU update failed'
