#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
host_recipe=$example_dir/host/Image.pkr.hcl
host_os_recipe=$example_dir/host-os/Image.pkr.hcl
dpu_target_recipe=$example_dir/dpu-target/Image.pkr.hcl
stack=$example_dir/vm.yaml

for recipe in "$host_recipe" "$dpu_target_recipe"; do
  grep -Fq 'source "file"' "$recipe"
  grep -Fq 'vm_boot_once  = "network"' "$recipe"
  if rg -n 'source "qemu"|vm_parent_url|provisioner "shell"|ssh_username[[:space:]]+=' "$recipe"; then
    echo "bare target recipe contains a preinstalled operating system path: $recipe" >&2
    exit 1
  fi
done

grep -Fq 'vm_from         = local.host_is_aarch64 ? "library/ubuntu-26.04-arm64:latest" : "library/ubuntu-26.04-amd64:latest"' "$host_os_recipe"
grep -Fq 'apt-get install -y --no-install-recommends curl netcat-openbsd' "$host_os_recipe"
grep -Fq 'cloud-init clean --logs' "$host_os_recipe"
grep -Fq 'PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH"' "$example_dir/prepare.sh"
grep -Fq -- '-t nico-local-dpf/host-os "$example_dir/host-os"' "$example_dir/prepare.sh"
grep -Fq 'image export --flatten nico-local-dpf/host-os' "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_local_host_image="$host_image_archive"' "$example_dir/prepare.sh"
grep -Fq 'source      = var.nico_local_host_image' "$repo_root/library/nico/lab/Image.pkr.hcl"
grep -Fq 'source      = var.nico_local_firmware_installer_binary' "$repo_root/library/nico/lab/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/nico-local-configure-host-os' "$repo_root/library/nico/lab/finalize.sh"
grep -Fq '/usr/local/libexec/nico-local-configure-dpf-bfb' "$repo_root/library/nico/lab/finalize.sh"
grep -Fq 'rootFsLabel:"cloudimg-rootfs"' "$repo_root/library/nico/lab/configure-host-os.sh"
grep -Fq 'imageDisk:"/dev/sda"' "$repo_root/library/nico/lab/configure-host-os.sh"
grep -Fq 'image_disk=/dev/vda' "$repo_root/library/nico/lab/boot-artifacts/disk-imaging.sh"
grep -Fq 'userData:$user_data' "$repo_root/library/nico/lab/configure-host-os.sh"
grep -Fq 'imageBasedOperatingSystem":true' "$repo_root/library/nico/lab/configure-host-os.sh"
grep -Fq 'host_destination=$artifact_root/host-image' "$repo_root/library/nico/lab/k8s/pxe-dpf-patch.json"
grep -Fq 'dpu_destination=$artifact_root/dpu-image' "$repo_root/library/nico/lab/k8s/pxe-dpf-patch.json"

test "$(grep -Fc 'image: nico-local-dpf/host' "$stack")" -eq 3
test "$(grep -Fc 'image: nico-local-dpf/dpu-target' "$stack")" -eq 3
test "$(grep -Fc 'image: nico-local-dpf/dpu-os' "$stack")" -eq 0
grep -Fq 'NICO_LOCAL_PXE_ADMIN_ORIGIN:' "$stack"
grep -Fq 'NICO_LOCAL_PXE_BMC_BOOT_URL:' "$stack"
grep -Fq 'aarch64/scout.efi' "$stack"

for stale in \
  first-boot.sh interface-discovery.sh restore-ready.sh stage-pxe-boot.sh \
  vm-nico-local-host-ready.service; do
  test ! -e "$example_dir/host/$stale"
done

grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_DPF=true' "$example_dir/enroll.sh"
if rg -n 'vm shell|provision-lab|attach-nico|kubectl' "$example_dir/enroll.sh"; then
  echo 'public enrollment helper contains a guest or private control path' >&2
  exit 1
fi

if rg -n 'vm shell|guest-kubectl|kubectl' "$example_dir/get-token.sh"; then
  echo 'token helper bypasses the published Keycloak endpoint' >&2
  exit 1
fi
grep -Fq 'http://127.0.0.1:18082' "$example_dir/get-token.sh"
grep -Fq '"$example_dir/configure-tenant.sh"' "$example_dir/run.sh"
grep -Fq 'operatingSystemId: $os' "$repo_root/library/nico/lab/configure-vpc.sh"
grep -Fq 'phoneHomeEnabled: true' "$repo_root/library/nico/lab/configure-vpc.sh"
if rg -n 'ipxeScript|rest DELETE|release_current_instance' \
    "$repo_root/library/nico/lab/configure-vpc.sh"; then
  echo 'initial tenant provisioning retains a fake or destructive lifecycle shortcut' >&2
  exit 1
fi
grep -Fq 'curl --fail --silent --show-error --retry 20' "$example_dir/verify-tenant.sh"
grep -Fq 'nc -l 18080' "$example_dir/verify-tenant.sh"

echo 'NICo-local DPF host and DPU targets begin empty and enter production provisioning flows.'
