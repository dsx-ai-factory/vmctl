#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu

fail() { echo "Cannot configure native HBN uplinks: $*" >&2; exit 1; }
[ "$#" -eq 1 ] || fail 'expected the hardware MTU'
mtu=$1
case "$mtu" in ''|*[!0-9]*) fail 'invalid hardware MTU' ;; esac
[ "$mtu" -ge 1280 ] && [ "$mtu" -le 65535 ] || fail 'invalid hardware MTU'
net_sysfs=${NICO_LOCAL_NET_SYSFS_ROOT:-/sys/class/net}

# The endpoint has no veth peer index. Its native auxiliary parent identifies
# the SF number and PCI PF; devlink identifies its representor in the DPU OS.
# The representors remain in the DPU network namespace. chroot alone leaves
# netlink in the pod namespace, where only the allocated SF endpoints exist.
# Validate both before one OVSDB update. Tenant endpoint MTUs stay unchanged.
ports=$(chroot /host /usr/bin/nsenter --net=/proc/1/ns/net /usr/sbin/devlink -j port show) || fail 'cannot read native devlink ports'
set -- set interface p0 "mtu_request=$mtu" -- set interface p1 "mtu_request=$mtu"
ovs_ports='p0 p1'
previous=
for endpoint in p0_if p1_if; do
  auxiliary=$(readlink -f "$net_sysfs/$endpoint/device") || fail "cannot resolve $endpoint parent"
  [ -f "$auxiliary/sfnum" ] || fail "$endpoint has no native SF number"
  number=$(cat "$auxiliary/sfnum") || fail "cannot read $endpoint SF number"
  case "$number" in ''|*[!0-9]*) fail "invalid $endpoint SF number" ;; esac
  pci=$(basename "$(dirname "$auxiliary")")
  peer=$(printf '%s\n' "$ports" | jq -er --arg device "pci/$pci/" --argjson number "$number" '
    [.port | to_entries[] | select(.key | startswith($device)) |
     select(.value.flavour == "pcisf" and .value.sfnum == $number) | .value.netdev] |
    if length == 1 and (.[0] | type == "string" and length > 0) then .[0]
    else error("expected one native SF representor") end') || fail "cannot resolve $endpoint representor"
  case "$peer" in ''|*[!A-Za-z0-9_.:-]*) fail "invalid $endpoint representor" ;; esac
  [ "$peer" != "$previous" ] || fail 'uplinks share a representor'
  previous=$peer
  ovs_ports="$ovs_ports $peer"
  set -- "$@" -- set interface "$peer" "mtu_request=$mtu"
done
chroot /host /usr/bin/ovs-vsctl --timeout=15 "$@" || fail 'OVSDB MTU update failed'

# The example uses OVS's AF_PACKET userspace datapath without userspace TSO.
# Kernel GRO can merge valid Ethernet frames beyond its receive buffer, which
# OVS then drops as truncated packets. Disable aggregation only on the OVS
# ingress ports; the native SF endpoints inside HBN retain their offloads.
for port in $ovs_ports; do
  chroot /host /usr/bin/nsenter --net=/proc/1/ns/net /usr/sbin/ethtool -K "$port" gro off ||
    fail "cannot disable GRO on $port"
done
