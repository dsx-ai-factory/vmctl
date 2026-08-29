#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/environment
configure_runtime=${NICO_CONFIGURE_RUNTIME:-true}
case "$configure_runtime" in
  true) ;;
  false) exit 0 ;;
  *) echo "NICO_CONFIGURE_RUNTIME must be true or false" >&2; exit 1 ;;
esac
: "${NICO_ADMIN_MAC:?NICO_ADMIN_MAC is required}"
: "${NICO_FABRIC_MAC:?NICO_FABRIC_MAC is required}"
: "${NICO_ADMIN_ADDRESS:?NICO_ADMIN_ADDRESS is required}"

mtu=${NICO_NETWORK_MTU:-1500}
case "$mtu" in
  *[!0-9]*|'') echo "NICO_NETWORK_MTU must be a positive integer" >&2; exit 1 ;;
esac
case "$NICO_ADMIN_ADDRESS" in
  *[!0-9A-Fa-f:./]*|'') echo "NICO_ADMIN_ADDRESS is invalid" >&2; exit 1 ;;
  */*) ;;
  *) echo "NICO_ADMIN_ADDRESS must include a prefix length" >&2; exit 1 ;;
esac

interface_for_mac() {
  wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
  for address_file in /sys/class/net/*/address; do
    test "$(cat "$address_file")" = "$wanted" || continue
    basename "$(dirname "$address_file")"
    return 0
  done
  return 1
}

admin_interface=$(interface_for_mac "$NICO_ADMIN_MAC") || {
  echo "NICo admin interface was not found for MAC $NICO_ADMIN_MAC" >&2
  exit 1
}
fabric_interface=$(interface_for_mac "$NICO_FABRIC_MAC") || {
  echo "NICo fabric interface was not found for MAC $NICO_FABRIC_MAC" >&2
  exit 1
}

for bridge in nico-vm-admin nico-vm-fabric; do
  ip link show dev "$bridge" >/dev/null 2>&1 || ip link add name "$bridge" type bridge
  ip link set dev "$bridge" mtu "$mtu" up
done
for interface_and_bridge in \
  "$admin_interface:nico-vm-admin" \
  "$fabric_interface:nico-vm-fabric"; do
  interface=${interface_and_bridge%%:*}
  bridge=${interface_and_bridge#*:}
  ip address flush dev "$interface"
  ip link set dev "$interface" master "$bridge"
  ip link set dev "$interface" mtu "$mtu" up
done
ip address replace "$NICO_ADMIN_ADDRESS" dev nico-vm-admin

for firewall in iptables ip6tables; do
  "$firewall" -w -C FORWARD \
    -m physdev --physdev-is-bridged \
    -m comment --comment vm-nico-l2-transit \
    -j ACCEPT 2>/dev/null ||
    "$firewall" -w -I FORWARD 1 \
      -m physdev --physdev-is-bridged \
      -m comment --comment vm-nico-l2-transit \
      -j ACCEPT
done

ip -d link show dev nico-vm-admin | grep -q ' bridge '
ip -d link show dev nico-vm-fabric | grep -q ' bridge '
