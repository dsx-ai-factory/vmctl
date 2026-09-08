#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
service=$example_dir/dpu/nico-local-dpf-media-seed.service
debug_sshd=$example_dir/dpu/01-nico-local-debug.conf
image_recipe=$example_dir/dpu/Image.pkr.hcl

(cd "$repo_root" && go test ./examples/nico-local-dpf/src/firmware-media)
grep -Fq 'variable "nico_local_firmware_media_binary"' \
  "$image_recipe"
grep -Fq 'source      = var.nico_local_firmware_media_binary' \
  "$image_recipe"
test ! -e "$example_dir/dpu/dpf-media-seed.sh"

grep -Fq 'Before=cloud-init-local.service' "$service"
grep -Fq 'RequiredBy=cloud-init-local.service' "$service"
grep -Fq 'DefaultDependencies=no' "$service"
grep -Fq 'RestrictAddressFamilies=AF_UNIX' "$service"
if grep -Eq '^After=.*local-fs.target' "$service"; then
  echo 'DPU media consumer cannot depend on local-fs.target before cloud-init-local' >&2
  exit 1
fi

grep -Fq 'PasswordAuthentication yes' "$debug_sshd"
grep -Fq 'PermitRootLogin no' "$debug_sshd"
grep -Fq 'source      = "01-nico-local-debug.conf"' "$image_recipe"
grep -Fq '/etc/ssh/sshd_config.d/01-nico-local-debug.conf' "$image_recipe"
grep -Fq "sudo usermod --password '\$6\$nico-local\$" "$image_recipe"

if rg -n \
    'skip-dpu-provisioning|host_kube patch dpu[[:space:]]|join-dpf-cluster|create-dpf-join-data|kubeadm join|vm shell.*dpu' \
    "$example_dir/provision-dpf.sh"; then
  echo "DPF watcher must not provision or enter a DPU guest" >&2
  exit 1
fi
grep -Fq 'wait_for_dpu_node "$dpu"' "$example_dir/provision-dpf.sh"
grep -Fq 'dpu_kube get "node/$dpu" -o name' "$example_dir/provision-dpf.sh"
grep -Fq "'.status.phase // empty'" "$example_dir/provision-dpf.sh"

echo 'NICo-local DPF removable media is consumed independently through a strict Go firmware boundary.'
