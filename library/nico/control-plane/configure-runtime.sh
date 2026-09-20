#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
network_dir=${VM_NICO_SYSTEMD_NETWORK_DIR:-/etc/systemd/network}
sys_class_net=${VM_NICO_SYS_CLASS_NET:-/sys/class/net}

. "$environment_file"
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
  for address_file in "$sys_class_net"/*/address; do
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
oob_interface=
if [ -n "${NICO_OOB_MAC:-}" ]; then
  oob_interface=$(interface_for_mac "$NICO_OOB_MAC") || {
    echo "NICo OOB underlay interface was not found for MAC $NICO_OOB_MAC" >&2
    exit 1
  }
fi
fabric_interface=$(interface_for_mac "$NICO_FABRIC_MAC") || {
  echo "NICo fabric interface was not found for MAC $NICO_FABRIC_MAC" >&2
  exit 1
}

# The image's generic cloud-init netplan matches every Ethernet interface. An
# imperative bridge survives ordinary boot, but a later systemd-networkd
# restart applies that generic definition again and detaches every physical
# port. Persist more-specific networkd definitions before creating the live
# topology so package upgrades and daemon restarts preserve the same bridges.
install -d -m 0755 "$network_dir"
write_bridge_network() {
  role=$1
  bridge=$2
  interface=$3
  mac=$4
  address=${5:-}

  cat >"$network_dir/05-vm-nico-$role.netdev" <<EOF
[NetDev]
Name=$bridge
Kind=bridge
MTUBytes=$mtu

[Bridge]
STP=false
EOF
  cat >"$network_dir/05-vm-nico-$role.network" <<EOF
[Match]
Name=$bridge

[Link]
MTUBytes=$mtu
RequiredForOnline=no

[Network]
ConfigureWithoutCarrier=yes
KeepConfiguration=yes
LinkLocalAddressing=ipv6
EOF
  if [ -n "$address" ]; then
    printf 'Address=%s\n' "$address" >>"$network_dir/05-vm-nico-$role.network"
  fi
  cat >"$network_dir/05-vm-nico-$role-port.network" <<EOF
[Match]
MACAddress=$mac
Type=ether

[Link]
MTUBytes=$mtu
RequiredForOnline=no

[Network]
Bridge=$bridge
LinkLocalAddressing=no
EOF
}

write_bridge_network admin nico-vm-admin "$admin_interface" \
  "$NICO_ADMIN_MAC" "$NICO_ADMIN_ADDRESS"
write_bridge_network fabric nico-vm-fabric "$fabric_interface" \
  "$NICO_FABRIC_MAC"
if [ -n "$oob_interface" ]; then
  write_bridge_network oob nico-vm-oob "$oob_interface" "$NICO_OOB_MAC"
else
  rm -f \
    "$network_dir/05-vm-nico-oob.netdev" \
    "$network_dir/05-vm-nico-oob.network" \
    "$network_dir/05-vm-nico-oob-port.network"
fi

bridges="nico-vm-admin nico-vm-fabric"
if [ -n "$oob_interface" ]; then
  bridges="$bridges nico-vm-oob"
fi
for bridge in $bridges; do
  ip link show dev "$bridge" >/dev/null 2>&1 || ip link add name "$bridge" type bridge
  ip link set dev "$bridge" mtu "$mtu" up
done
interfaces_and_bridges="$admin_interface:nico-vm-admin $fabric_interface:nico-vm-fabric"
if [ -n "$oob_interface" ]; then
  interfaces_and_bridges="$interfaces_and_bridges $oob_interface:nico-vm-oob"
fi
for interface_and_bridge in $interfaces_and_bridges; do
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
if [ -n "$oob_interface" ]; then
  ip -d link show dev nico-vm-oob | grep -q ' bridge '
fi
test "$(basename "$(readlink "$sys_class_net/$admin_interface/master")")" = nico-vm-admin
test "$(basename "$(readlink "$sys_class_net/$fabric_interface/master")")" = nico-vm-fabric
if [ -n "$oob_interface" ]; then
  test "$(basename "$(readlink "$sys_class_net/$oob_interface/master")")" = nico-vm-oob
fi
