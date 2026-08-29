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
