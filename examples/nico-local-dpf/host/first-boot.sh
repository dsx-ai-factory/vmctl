#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/environment
. /usr/local/libexec/vm-interface-discovery

: "${ENDPOINT_ADDRESS:?ENDPOINT_ADDRESS is required}"
: "${NICO_HOST_ADMIN_FALLBACK_ADDRESS:?NICO_HOST_ADMIN_FALLBACK_ADDRESS is required}"

/usr/local/libexec/vm-library-authorize-key

case "$(uname -m)" in
  x86_64|amd64)
    admin_pci_slot=01:00.0
    host_pci_slot=02:00.0
    ;;
  aarch64|arm64)
    admin_pci_slot=00:03.0
    host_pci_slot=00:04.0
    ;;
  *)
    echo "NICo host architecture is not supported: $(uname -m)" >&2
    exit 1
    ;;
esac

admin_interface=$(interface_for_pci_slot "$admin_pci_slot") || {
  echo "NICo host admin interface was not found in PCI slot $admin_pci_slot" >&2
  exit 1
}
host_interface=$(interface_for_pci_slot "$host_pci_slot") || {
  echo "NICo host-link interface was not found in PCI slot $host_pci_slot" >&2
  exit 1
}
admin_mac=$(cat "/sys/class/net/$admin_interface/address")
host_mac=$(cat "/sys/class/net/$host_interface/address")

/usr/local/libexec/vm-nico-stage-host-pxe "$admin_mac"

for address in "$ENDPOINT_ADDRESS" "$NICO_HOST_ADMIN_FALLBACK_ADDRESS"; do
  case "$address" in
    *[!0-9./]*|'') echo "invalid NICo host address: $address" >&2; exit 1 ;;
  esac
done

rm -f /etc/netplan/50-vm-library.yaml
cat >/etc/netplan/90-vm-nico-host.yaml <<EOF
network:
  version: 2
  ethernets:
    admin:
      match:
        macaddress: "$admin_mac"
      set-name: admin0
      addresses: [$NICO_HOST_ADMIN_FALLBACK_ADDRESS]
      dhcp4: true
      dhcp-identifier: mac
      optional: true
    host:
      match:
        macaddress: "$host_mac"
      set-name: host0
      addresses: [$ENDPOINT_ADDRESS]
      optional: true
EOF

netplan apply
ip -4 -o address show dev host0 | grep -F "inet ${ENDPOINT_ADDRESS%/*}/" >/dev/null
install -d -m 0755 /var/lib/vm-nico-local-host
install -m 0644 /dev/null /var/lib/vm-nico-local-host/configured
install -m 0644 /dev/null /run/vm-nico-local-host-ready
