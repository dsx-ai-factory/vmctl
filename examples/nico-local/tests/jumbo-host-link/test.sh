#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)

# Validate this example's existing scalar MTU settings. No stack-schema or
# tenant-OS changes: the transparent modeled wire must carry NICo's DHCP MTU.
if ! awk '
  /^  nico-local-dpf-host-link-[12]:$/ {
    count++; getline
    if ($1 != "mtu:" || $2 != "9000") bad=1
  }
  END {exit !(count==2 && !bad)}
' "$example_dir/vm.yaml"; then
  echo 'Both modeled host-link networks must support MTU 9000' >&2
  exit 1
fi
if ! grep -Fxq 'MTUBytes=9000' "$example_dir/dpu/build/00-vm-nico-host.network"; then
  echo 'DPU host0 networkd configuration must preserve MTU 9000' >&2
  exit 1
fi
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
grep -Fxq 'DHCP=no' "$example_dir/dpu/build/00-vm-nico-host.network"
echo 'Jumbo-capable modeled host wires; existing uplink capacity and management MTUs preserved'
