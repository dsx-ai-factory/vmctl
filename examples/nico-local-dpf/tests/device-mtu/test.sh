#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)

# This example configures host MTU 1500; fabric wires retain VXLAN headroom.
! grep -q 'nico-local-dpf-host-link-' "$example_dir/vm.yaml"
grep -Fxq 'MTUBytes=1500' "$example_dir/dpu/00-vm-nico-host.network"
awk '
  /^  nico-local-dpf-uplink-[12]b?:$/ {
    count++; getline
    if ($1 != "mtu:" || $2 != "9216") bad=1
  }
  END {exit !(count==4 && !bad)}
' "$example_dir/vm.yaml"
awk '
  /^  nico-local-dpf-(admin|oob-underlay|fabric):$/ {
    count++; getline
    if ($1 != "mtu:" || $2 != "1500") bad=1
  }
  END {exit !(count==3 && !bad)}
' "$example_dir/vm.yaml"
grep -Fxq 'DHCP=no' "$example_dir/dpu/00-vm-nico-host.network"
echo 'mlx5 host MTU and fabric encapsulation headroom checked'
