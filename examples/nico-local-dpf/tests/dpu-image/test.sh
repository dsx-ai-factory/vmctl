#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
image=$example_dir/dpu/Image.pkr.hcl

# Check the shell payload without invoking an image builder or booting a VM.
awk '/content     = <<-SCRIPT/ {inside=1; next}
  inside && /^    SCRIPT$/ {exit}
  inside {sub(/^      /, ""); gsub(/\$\$\{/, "${"); print}' "$image" | sh -n

if rg -n 'standalone\)|nico-dpu-agent\)|nico_local_nvue_binary|NVUE_USERNAME|NVUE_PASSWORD|prepare-nico-dpu-containers|configure-nico-dpu-container-pull-policy|vm-nico-dpu-scout.service|vm-nico-dpu-agent-scout.conf' "$image" ||
  rg -n 'nvue_binary|src/nico-hardware-shim' "$example_dir/prepare.sh"; then
  echo 'DPF image must not package the legacy NVUE/Podman control path' >&2
  exit 1
fi
for retired in \
  src/nico-hardware-shim/main.go src/nico-hardware-shim/main_test.go \
  dpu/prepare-containers.sh dpu/configure-container-pull-policy.sh \
  dpu/vm-nico-dpu-scout.service dpu/vm-nico-dpu-agent-scout.conf; do
  test ! -e "$example_dir/$retired"
done

grep -Fq 'DPU_CONTROL_MODE=$${DPU_CONTROL_MODE:-dpf}' "$image"
grep -Fq '[ "$DPU_CONTROL_MODE" = dpf ]' "$image"
grep -Fq 'systemctl restart nico-local-hardware-init.service' "$image"
grep -Fq 'systemctl enable --now nico-local-host-link.service' "$image"
grep -Fq 'systemctl disable --now nico-hardware-shim.service' "$image"
grep -Fq '/usr/local/libexec/run-nico-dpu-scout' "$image"
for adapter in hbn_ip platform_detect firmware_media; do
  grep -Fq "source      = var.nico_local_${adapter}_binary" "$image"
done
echo 'DPU image has one native DPF path; hardware adapters and Scout are retained'
