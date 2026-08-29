#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

interface_for_mac() {
  wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
  for address_file in /sys/class/net/*/address; do
    test "$(cat "$address_file")" = "$wanted" || continue
    basename "$(dirname "$address_file")"
    return 0
  done
  return 1
}

admin_mac=02:00:00:00:00:01
fabric_mac=02:00:00:00:00:02
admin_interface=$(interface_for_mac "$admin_mac") || {
  echo "NICo admin interface was not found for MAC $admin_mac" >&2
  exit 1
}
fabric_interface=$(interface_for_mac "$fabric_mac") || {
  echo "NICo fabric interface was not found for MAC $fabric_mac" >&2
  exit 1
}

for bridge in nico-vm-admin nico-vm-fabric; do
  ip link show dev "$bridge" >/dev/null 2>&1 || ip link add name "$bridge" type bridge
  ip link set dev "$bridge" mtu 1500 up
done
for interface_and_bridge in \
  "$admin_interface:nico-vm-admin" \
  "$fabric_interface:nico-vm-fabric"; do
  interface=${interface_and_bridge%%:*}
  bridge=${interface_and_bridge#*:}
  ip address flush dev "$interface"
  ip link set dev "$interface" master "$bridge"
  ip link set dev "$interface" mtu 1500 up
done
ip address replace 192.168.49.250/24 dev nico-vm-admin

for firewall in iptables ip6tables; do
  "$firewall" -w -C FORWARD \
    -m physdev --physdev-is-bridged \
    -m comment --comment nico-local-l2-transit \
    -j ACCEPT 2>/dev/null ||
    "$firewall" -w -I FORWARD 1 \
      -m physdev --physdev-is-bridged \
      -m comment --comment nico-local-l2-transit \
      -j ACCEPT
done

ip -d link show dev nico-vm-admin | grep -q ' bridge '
ip -d link show dev nico-vm-fabric | grep -q ' bridge '
