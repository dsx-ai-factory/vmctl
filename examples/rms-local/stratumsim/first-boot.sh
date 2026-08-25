#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
. /etc/vm/environment

required=(
  RMS_LOCAL_BMC_ADDRESS RMS_LOCAL_NVOS_ADDRESS
  STRATUMSIM_DEVICE_TYPE STRATUMSIM_DEVICE_LABEL STRATUMSIM_DEVICE_NAME
  STRATUMSIM_BMC_MAC STRATUMSIM_NVOS_MAC STRATUMSIM_HOSTNAME
  STRATUMSIM_SERIAL_NUMBER STRATUMSIM_CHASSIS_SERIAL
  STRATUMSIM_SLOT_NUMBER STRATUMSIM_TRAY_INDEX STRATUMSIM_TOPOLOGY_ID
)
for name in "${required[@]}"; do
  [[ -n "${!name:-}" ]] || {
    echo "$name is required" >&2
    exit 1
  }
done

interface_for_pci_slot() {
  local slot=$1 net_path
  for net_path in \
    /sys/bus/pci/devices/*:"$slot"/net/* \
    /sys/bus/pci/devices/*:"$slot"/virtio*/net/*; do
    [[ -e "$net_path" ]] || continue
    basename "$net_path"
    return 0
  done
  return 1
}

bmc_interface=$(interface_for_pci_slot 01:00.0) || {
  echo "RMS local BMC interface was not found in PCI slot 1" >&2
  exit 1
}
nvos_interface=$(interface_for_pci_slot 02:00.0) || {
  echo "RMS local NVOS interface was not found in PCI slot 2" >&2
  exit 1
}

python3 - "$RMS_LOCAL_BMC_ADDRESS" "$RMS_LOCAL_NVOS_ADDRESS" <<'PY'
import ipaddress
import sys
for value in sys.argv[1:]:
    ipaddress.ip_interface(value)
PY

cat >/etc/netplan/90-rms-local.yaml <<EOF
network:
  version: 2
  ethernets:
    $bmc_interface:
      addresses: [$RMS_LOCAL_BMC_ADDRESS]
    $nvos_interface:
      addresses: [$RMS_LOCAL_NVOS_ADDRESS]
EOF
chmod 0600 /etc/netplan/90-rms-local.yaml
netplan apply

/usr/local/libexec/rms-local-configure-device \
  --output /etc/rms-local/device.yaml \
  --device-type "$STRATUMSIM_DEVICE_TYPE" \
  --label "$STRATUMSIM_DEVICE_LABEL" \
  --name "$STRATUMSIM_DEVICE_NAME" \
  --bmc-address "$RMS_LOCAL_BMC_ADDRESS" \
  --bmc-mac "$STRATUMSIM_BMC_MAC" \
  --nvos-address "$RMS_LOCAL_NVOS_ADDRESS" \
  --nvos-mac "$STRATUMSIM_NVOS_MAC" \
  --hostname "$STRATUMSIM_HOSTNAME" \
  --serial-number "$STRATUMSIM_SERIAL_NUMBER" \
  --chassis-serial "$STRATUMSIM_CHASSIS_SERIAL" \
  --slot-number "$STRATUMSIM_SLOT_NUMBER" \
  --tray-index "$STRATUMSIM_TRAY_INDEX" \
  --topology-id "$STRATUMSIM_TOPOLOGY_ID"

bmc_ip=${RMS_LOCAL_BMC_ADDRESS%/*}
nvos_ip=${RMS_LOCAL_NVOS_ADDRESS%/*}
cat >/etc/nftables.conf <<EOF
#!/usr/sbin/nft -f
flush ruleset
table inet rms_local {
  chain prerouting {
    type nat hook prerouting priority dstnat; policy accept;
    ip daddr $bmc_ip tcp dport 443 dnat to $bmc_ip:18443
    ip daddr $nvos_ip tcp dport 443 dnat to $nvos_ip:10443
    ip daddr $nvos_ip tcp dport 22 dnat to $nvos_ip:10022
    ip daddr $nvos_ip tcp dport 9370 dnat to $nvos_ip:19370
    ip daddr $nvos_ip tcp dport 9339 dnat to $nvos_ip:19339
  }
  chain output {
    type nat hook output priority -100; policy accept;
    ip daddr $bmc_ip tcp dport 443 dnat to $bmc_ip:18443
    ip daddr $nvos_ip tcp dport 443 dnat to $nvos_ip:10443
    ip daddr $nvos_ip tcp dport 22 dnat to $nvos_ip:10022
    ip daddr $nvos_ip tcp dport 9370 dnat to $nvos_ip:19370
    ip daddr $nvos_ip tcp dport 9339 dnat to $nvos_ip:19339
  }
}
EOF
nft -f /etc/nftables.conf
systemctl enable --now nftables.service

/usr/local/libexec/rms-local-verify-inventory
systemctl enable --now rms-local-stratumsim-ready.service
