#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
VM_BIN=${VM_BIN:-vm}
for guest in "${@:-nico-local-dpf-dpu-1}"; do
  "$VM_BIN" shell "$guest" -- sudo sh -ceu '
    test "$(findmnt -n -T /sys/bus/pci/devices -o FSTYPE)" = sysfs
    test ! -e /sys/bus/pci/devices/0000:03:00.0
    for function in 0 1; do
      path=/sys/bus/pci/devices/0000:01:00.$function
      test "$(cat "$path/vendor")" = 0x15b3
      test "$(cat "$path/device")" = 0xa2d6
      test "$(basename "$(readlink -f "$path/driver")")" = mlx5_core
    done
    printf "NATIVE_DPU_PCI_PASSED\n"
  '
done
