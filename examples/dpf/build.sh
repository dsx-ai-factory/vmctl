#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
repo=$(cd -- "$example/../.." && pwd)
"$example/scripts/check-host.sh"
cd "$repo"
source library/nico/source.env
export PKR_VAR_vm_accelerator=kvm PKR_VAR_vm_cpu_model=host
export PKR_VAR_nico_bmc_arch=aarch64
export DPU_CC=gcc
inputs=$(mktemp -d)
trap 'rm -rf -- "$inputs"' EXIT
vm build -t library/ubuntu-26.04-arm64:latest "$repo/library/roots/ubuntu-26.04-arm64/build"
vm build -t library/ubuntu-24.04-arm64:latest "$repo/library/roots/ubuntu-24.04-arm64/build"
for role in infrastructure management control-plane host probe; do
  PKR_VAR_dpf_role=$role vm build --no-cache -t "dpf/$role:latest" "$example/images/node"
done
library/bmc/build-inputs.sh arm64
vm build -t library/bmc-arm64:latest "$repo/library/bmc/arm64/build"
vm build -t dpf/bmc:latest "$repo/examples/nico-local-dpf/bmc"
library/nico/build-scout.sh "$NICO_UPSTREAM_COMMIT" "$inputs/forge-scout" "$inputs/nico-revision"
export PKR_VAR_nico_scout_binary="$inputs/forge-scout"
for name in firmware-media firmware-installer hardware-init; do
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$inputs/$name" "./examples/nico-local-dpf/src/$name"
  export "PKR_VAR_nico_local_${name//-/_}_binary=$inputs/$name"
done
library/dpu/build-inputs.sh
vm build --no-cache -t library/dpu:latest "$repo/library/dpu/build"
vm build --no-cache -t dpf/dpu-os:latest "$repo/examples/nico-local-dpf/dpu"
bash devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh
vm devices build "$repo/devices/mlx5/cmd/mlx5-direct"
vm devices build "$repo/devices/power_reset_controller"
printf 'All DPF topology images and devices built.\n'
