#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
VM_BIN=${VM_BIN:-vm}
for guest in "${@:-nico-local-dpf-dpu-1}"; do
  "$VM_BIN" shell "$guest" -- sudo sh -ceu '
    systemctl is-active nico-local-native-network.service
    test -d /sys/module/mlx5_ib
    links=$(rdma link show)
    for port in 0 1; do
      pci=$(basename "$(readlink -f /sys/class/net/p$port/device)")
      devlink dev eswitch show pci/$pci | grep -q "mode switchdev"
      printf "%s\n" "$links" | grep -E " netdev p${port}( |$)"
    done
    printf "NATIVE_RDMA_SWITCHDEV_PFS_PASSED\n"
  '
done
