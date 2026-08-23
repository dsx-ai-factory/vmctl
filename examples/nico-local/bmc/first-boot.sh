#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/nico-local-defaults
. /etc/vm/environment
: "${NICO_BMC_IMAGE:?NICO_BMC_IMAGE is required}"

interface_for_pci_slot() {
  for net_path in /sys/bus/pci/devices/*:"$1"/net/*; do
    [ -e "$net_path" ] || continue
    basename "$net_path"
    return 0
  done
  return 1
}

append_environment() {
  while [ "$#" -gt 0 ]; do
    name=$1
    value=$2
    shift 2
    case "$value" in
      *[!A-Za-z0-9_./,:=@-]*)
        echo "unsafe value for $name" >&2
        exit 1
        ;;
    esac
    printf '%s=%s\n' "$name" "$value"
  done >>/etc/vm/environment
  chmod 0600 /etc/vm/environment
}

case $(cat /sys/class/dmi/id/product_name) in
  "Host BMC") BMC_MACHINE_ROLE=host ;;
  "DPU BMC") BMC_MACHINE_ROLE=dpu ;;
  *) echo "SMBIOS product must identify a Host BMC or DPU BMC" >&2; exit 1 ;;
esac
BMC_INSTANCE_INDEX=$(cat /sys/class/dmi/id/product_serial)
case "$BMC_INSTANCE_INDEX" in
  *[!0-9]*|'') echo "SMBIOS serial must be the numeric BMC instance index" >&2; exit 1 ;;
esac

interface=$(interface_for_pci_slot 01:00.0) || {
  echo "BMC admin interface was not found in PCI slot 1" >&2
  exit 1
}
BMC_MAC=$(cat "/sys/class/net/$interface/address")

cat >/etc/netplan/90-vm-nico-bmc.yaml <<EOF
network:
  version: 2
  ethernets:
    $interface:
      dhcp4: true
      dhcp-identifier: mac
EOF
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  install -d -m 0755 "/etc/systemd/network/10-netplan-$interface.network.d"
  cat >"/etc/systemd/network/10-netplan-$interface.network.d/10-nico-bmc.conf" <<'EOF'
[DHCPv4]
VendorClassIdentifier=NVIDIA/BF/BMC
EOF
  : "${NICO_REDFISH_SYSTEM_ID:?NICO_REDFISH_SYSTEM_ID is required for a DPU BMC}"
else
  : "${NICO_REDFISH_HOST_MAC:?NICO_REDFISH_HOST_MAC is required for a host BMC}"
fi

append_environment \
  BMC_MAC "$BMC_MAC" \
  BMC_MACHINE_ROLE "$BMC_MACHINE_ROLE" \
  BMC_INSTANCE_INDEX "$BMC_INSTANCE_INDEX" \
  NICO_BMC_IMAGE "$NICO_BMC_IMAGE" \
  NICO_REDFISH_POWER_VSOCK_PORT "$NICO_REDFISH_POWER_VSOCK_PORT"
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  append_environment NICO_REDFISH_SYSTEM_ID "$NICO_REDFISH_SYSTEM_ID"
fi

netplan apply
systemctl enable --now vm-nico-bmc.service nico-redfish-overlay.service
