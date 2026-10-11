#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

interface_for_pci_slot() {
  pci_slot=$1
  class_net_dir=${VM_SYS_CLASS_NET_DIR:-/sys/class/net}

  for net_path in "$class_net_dir"/*; do
    [ -e "$net_path" ] || continue
    if ! device_path=$(readlink -f "$net_path/device"); then
      continue
    fi
    case "$device_path" in
      */????:"$pci_slot"|*/????:"$pci_slot"/*)
        if ! printf '%s\n' "${net_path##*/}"; then
          return 1
        fi
        return 0
        ;;
    esac
  done
  return 1
}

# The host-facing NIC's PCI slot shifts whenever native device attachments
# (e.g. the mlx5 mock) are added ahead of it. Resolve the explicitly modeled
# hardware identity instead of a fixed PCI slot.
host_link_mac() {
  case "$1" in
    02:00:00:0[1-8]:00:02)
      number=${1#02:00:00:0}
      number=${number%:00:02}
      printf '52:54:00:21:00:%02x\n' "$((32 + number))"
      ;;
    *) echo "unknown DPU factory identity: $1" >&2; return 1 ;;
  esac
}

# A second uplink must not be confused with the egress NIC occupying that PCI
# slot in an older stack. Resolve the explicitly modeled hardware identity.
secondary_fabric_mac() {
  # Keep the renderer's deterministic hardware identities; no image rebuild
  # or new config-drive input is needed when changing the host count.
  case "$1" in
    02:00:00:0[1-8]:00:02)
      number=${1#02:00:00:0}
      number=${number%:00:02}
      printf '52:54:00:22:00:%02x\n' "$((32 + number))"
      ;;
    *) echo "unknown DPU factory identity: $1" >&2; return 1 ;;
  esac
}

interface_for_mac() {
  wanted_mac=$1
  class_net_dir=${VM_SYS_CLASS_NET_DIR:-/sys/class/net}
  matched_interface=
  for net_path in "$class_net_dir"/*; do
    [ -e "$net_path/address" ] || continue
    if ! net_mac=$(cat "$net_path/address"); then
      echo "cannot read interface address: $net_path/address" >&2
      return 1
    fi
    [ "$net_mac" = "$wanted_mac" ] || continue
    if [ -n "$matched_interface" ]; then
      echo "ambiguous interface MAC: $wanted_mac" >&2
      return 1
    fi
    matched_interface=${net_path##*/}
  done
  [ -n "$matched_interface" ] || return 1
  printf '%s\n' "$matched_interface"
}
