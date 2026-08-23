#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/nico-local-defaults
. /etc/vm/environment
: "${ENDPOINT_ADDRESS:?ENDPOINT_ADDRESS is required}"
: "${NICO_HOST_ADMIN_FALLBACK_ADDRESS:?NICO_HOST_ADMIN_FALLBACK_ADDRESS is required}"

interface_for_pci_slot() {
  for net_path in /sys/bus/pci/devices/*:"$1"/net/*; do
    [ -e "$net_path" ] || continue
    basename "$net_path"
    return 0
  done
  return 1
}

rename_interface() {
  current=$1
  target=$2
  [ "$current" = "$target" ] && return 0
  ip link set dev "$current" down
  ip link set dev "$current" name "$target"
}

append_environment() {
  while [ "$#" -gt 0 ]; do
    name=$1
    value=$2
    shift 2
    case "$value" in
      *[!A-Za-z0-9_./,:=-]*)
        echo "unsafe value for $name" >&2
        exit 1
        ;;
    esac
    printf '%s=%s\n' "$name" "$value"
  done >>/etc/vm/environment
  chmod 0600 /etc/vm/environment
}

admin_interface=$(interface_for_pci_slot 01:00.0) || {
  echo "admin interface was not found in PCI slot 1" >&2
  exit 1
}
endpoint_interface=$(interface_for_pci_slot 02:00.0) || {
  echo "host interface was not found in PCI slot 2" >&2
  exit 1
}
admin_mac=$(cat "/sys/class/net/$admin_interface/address")
endpoint_mac=$(cat "/sys/class/net/$endpoint_interface/address")
host_serial=$(cat /sys/class/dmi/id/product_serial)

rename_interface "$admin_interface" admin0
rename_interface "$endpoint_interface" host0

ip address flush dev host0
ip address add "$ENDPOINT_ADDRESS" dev host0
ip link set dev host0 up
ip link set dev admin0 up
dhclient -4 -nw admin0
ip route replace "$NICO_CORE_ADDRESS/32" dev admin0

append_environment \
  ENDPOINT_INTERFACE host0 \
  ENDPOINT_MAC "$endpoint_mac" \
  ENDPOINT_MANAGEMENT_DHCP true \
  ENDPOINT_MANAGEMENT_MAC "$admin_mac" \
  NICO_CORE_ADDRESS "$NICO_CORE_ADDRESS" \
  NICO_CORE_API "$NICO_CORE_API" \
  NICO_HOST_DISCOVERY_MAC "$admin_mac" \
  NICO_HOST_DISCOVERY_SERIAL "$host_serial" \
  NICO_PXE_URL "$NICO_PXE_URL"

systemctl enable --now nico-host-discovery.service
touch /run/vm-nico-local-node-ready
