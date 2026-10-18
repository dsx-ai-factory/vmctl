#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/bmc-defaults
. /etc/vm/nico-local-defaults
. /etc/vm/environment
. /usr/local/libexec/vm-interface-discovery
: "${BMC_MOCK_IMAGE:?BMC_MOCK_IMAGE is required}"
: "${BMC_HARDWARE_PROFILE:?BMC_HARDWARE_PROFILE is required}"
: "${BMC_DPU_COUNT:?BMC_DPU_COUNT is required}"
: "${BMC_DPU_BMC_FIRMWARE:?BMC_DPU_BMC_FIRMWARE is required}"
: "${BMC_DPU_UEFI_FIRMWARE:?BMC_DPU_UEFI_FIRMWARE is required}"
: "${BMC_DPU_BSP_FIRMWARE:?BMC_DPU_BSP_FIRMWARE is required}"
: "${BMC_DPU_CEC_FIRMWARE:?BMC_DPU_CEC_FIRMWARE is required}"
: "${BMC_DPU_NIC_FIRMWARE:?BMC_DPU_NIC_FIRMWARE is required}"

/usr/local/libexec/vm-library-authorize-key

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

case "$(uname -m)" in
  x86_64|amd64) bmc_admin_pci_slot=01:00.0 ;;
  aarch64|arm64) bmc_admin_pci_slot=00:03.0 ;;
  *) echo "NICo BMC architecture is not supported: $(uname -m)" >&2; exit 1 ;;
esac

interface=$(interface_for_pci_slot "$bmc_admin_pci_slot") || {
  echo "BMC admin interface was not found in PCI slot $bmc_admin_pci_slot" >&2
  exit 1
}
BMC_MAC=$(cat "/sys/class/net/$interface/address")

rm -f /etc/netplan/50-vm-library.yaml
cat >/etc/netplan/90-vm-nico-bmc.yaml <<EOF
network:
  version: 2
  ethernets:
    $interface:
      dhcp4: true
      link-local: [ipv6]
      dhcp-identifier: mac
EOF
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  install -d -m 0755 "/etc/systemd/network/10-netplan-$interface.network.d"
  cat >"/etc/systemd/network/10-netplan-$interface.network.d/10-nico-bmc.conf" <<'EOF'
[DHCPv4]
VendorClassIdentifier=NVIDIA/BF/BMC
EOF
fi

append_environment \
  BMC_MAC "$BMC_MAC" \
  BMC_MOCK_IMAGE "$BMC_MOCK_IMAGE" \
  BMC_HARDWARE_PROFILE "$BMC_HARDWARE_PROFILE" \
  BMC_DPU_COUNT "$BMC_DPU_COUNT" \
  BMC_DPU_BMC_FIRMWARE "$BMC_DPU_BMC_FIRMWARE" \
  BMC_DPU_UEFI_FIRMWARE "$BMC_DPU_UEFI_FIRMWARE" \
  BMC_DPU_BSP_FIRMWARE "$BMC_DPU_BSP_FIRMWARE" \
  BMC_DPU_CEC_FIRMWARE "$BMC_DPU_CEC_FIRMWARE" \
  BMC_DPU_NIC_FIRMWARE "$BMC_DPU_NIC_FIRMWARE" \
  BMC_MACHINE_ROLE "$BMC_MACHINE_ROLE" \
  BMC_INSTANCE_INDEX "$BMC_INSTANCE_INDEX"

if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  append_environment BMC_PORT 8443
fi
netplan apply
systemctl enable --now vm-bmc-mock.service
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  systemctl enable --now nico-local-bmc-proxy.service
fi
