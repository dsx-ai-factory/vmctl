#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
VM_BIN=${VM_BIN:-vm}
for guest in "${@:-nico-local-dpf-dpu-1}"; do
  "$VM_BIN" shell "$guest" -- sudo sh -ceu '
    systemctl is-enabled nico-local-native-network.service
    systemctl is-active nico-local-native-network.service
    test "$(findmnt -n -T /sys/bus/auxiliary/devices -o FSTYPE)" = sysfs
    test "$(findmnt -n -T /sys/bus/auxiliary/drivers -o FSTYPE)" = sysfs
    for port in 0 1; do
      pci=0000:01:00.$port
      test "$(basename "$(readlink -f /sys/class/net/p$port/device)")" = "$pci"
      test "$(basename "$(readlink -f /sys/class/net/p${port}virt/device/driver)")" = virtio_net
      test "$(findmnt -n -T /sys/class/net/p$port -o FSTYPE)" = sysfs
      devlink dev eswitch show pci/$pci | grep -q "mode switchdev"
      devlink port show | grep -q "^pci/$pci/"
    done
    printf "NATIVE_SWITCHDEV_NAMING_PASSED\n"
  '
done
