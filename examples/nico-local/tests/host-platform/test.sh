#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
. "$example_dir/host-platform.sh"

assert_platform() {
  requested=$1
  expected_arch=$2
  expected_image_arch=$3
  expected_firmware=$4
  nico_local_select_host_platform "$requested"
  [[ "$NICO_LOCAL_HOST_ARCH" == "$expected_arch" ]]
  [[ "$NICO_LOCAL_IMAGE_ARCH" == "$expected_image_arch" ]]
  [[ "$NICO_LOCAL_HOST_FIRMWARE" == "$expected_firmware" ]]
}

assert_platform x86_64 x86_64 amd64 /usr/share/ovmf/OVMF.fd
assert_platform amd64 x86_64 amd64 /usr/share/ovmf/OVMF.fd
assert_platform aarch64 aarch64 arm64 /usr/share/qemu-efi-aarch64/QEMU_EFI.fd
assert_platform arm64 aarch64 arm64 /usr/share/qemu-efi-aarch64/QEMU_EFI.fd

if nico_local_select_host_platform riscv64 2>/dev/null; then
  printf 'NICo-local DPF accepted an unsupported host architecture.\n' >&2
  exit 1
fi

host_recipe=$example_dir/host/Image.pkr.hcl
bmc_recipe=$example_dir/bmc/Image.pkr.hcl
control_plane_recipe=$repo_root/library/nico/lab/Image.pkr.hcl
arm_root_recipe=$repo_root/library/roots/ubuntu-26.04-arm64/build/Image.pkr.hcl
dpu_root_recipe=$repo_root/library/roots/ubuntu-24.04-arm64/build/Image.pkr.hcl
dpu_recipe=$repo_root/library/dpu/build/Image.pkr.hcl
example_dpu_recipe=$example_dir/dpu/Image.pkr.hcl
stack=$example_dir/vm.yaml
grep -Fq 'error_message = "NICo host architecture must be x86_64 or aarch64."' \
  "$host_recipe"
grep -Fq 'vm_arch       = var.nico_host_arch' "$host_recipe"
grep -Fq 'source "file" "host"' "$host_recipe"
grep -Fq 'vm_boot_once  = "network"' "$host_recipe"
grep -Fq 'qemu-img create -f qcow2 output/host/host.qcow2 20G' "$host_recipe"
if rg -n 'source "qemu"|vm_parent_url|provisioner "shell"|cloud-init' "$host_recipe"; then
  printf 'NICo-local DPF host target is not an empty PXE-installed disk.\n' >&2
  exit 1
fi
grep -Fq 'vm_arch       = var.nico_bmc_arch' "$bmc_recipe"
grep -Fq 'variable "nico_dpu_bsp_firmware"' "$bmc_recipe"
grep -Fq "BMC_DPU_BSP_FIRMWARE='\${var.nico_dpu_bsp_firmware}'" "$bmc_recipe"
grep -Fq 'BMC_DPU_BSP_FIRMWARE "$BMC_DPU_BSP_FIRMWARE"' \
  "$example_dir/bmc/first-boot.sh"
grep -Fq -- '--dpu-bsp-firmware "$BMC_DPU_BSP_FIRMWARE"' \
  "$repo_root/library/bmc/run-bmc-mock.sh"
grep -Fq 'vm_arch       = var.nico_control_plane_arch' \
  "$control_plane_recipe"
for recipe in "$arm_root_recipe" "$dpu_root_recipe" "$dpu_recipe" "$example_dpu_recipe"; do
  grep -Eq 'accelerator[[:space:]]+= var.vm_accelerator' "$recipe"
  grep -Eq 'cpu_model[[:space:]]+= var.vm_cpu_model' "$recipe"
done
grep -Fq 'file:/tmp/vm-nico-local-dpf-dpu-serial.log' "$example_dpu_recipe"
if grep -Fq 'file:output/' "$example_dpu_recipe"; then
  printf 'NICo-local DPF DPU diagnostics must not pollute the image artifact directory.\n' >&2
  exit 1
fi
[[ $(grep -Fc 'arch: host' "$stack") -eq 3 ]]
[[ $(grep -Fc 'firmware: host/output/host-firmware.fd' "$stack") -eq 6 ]]
[[ $(grep -Fc 'firmware: /opt/qemu-efi-aarch64/QEMU_EFI.fd' "$stack") -eq 2 ]]
grep -Fq 'PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH"' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_control_plane_arch="$NICO_LOCAL_HOST_ARCH"' \
  "$example_dir/prepare.sh"
grep -Fq 'library/nico-dpf-${NICO_LOCAL_IMAGE_ARCH}:latest' \
  "$example_dir/prepare.sh"
grep -Fq 'library/bmc-${NICO_LOCAL_IMAGE_ARCH}:latest' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_vm_accelerator=kvm PKR_VAR_vm_cpu_model=host' \
  "$example_dir/prepare.sh"
firmware_setup_line=$(grep -Fn 'ln -sfn -- "$NICO_LOCAL_HOST_FIRMWARE"' \
  "$example_dir/prepare.sh" | cut -d: -f1)
stack_up_line=$(grep -Fn 'stack up -f "$stack_file"' \
  "$example_dir/prepare.sh" | cut -d: -f1)
test "$firmware_setup_line" -lt "$stack_up_line"
grep -Fq 'VM_BIN=${VM_BIN:-$(command -v vm || true)}' \
  "$example_dir/prepare.sh"
grep -Fq 'systemctl --user show vm-daemon.service' \
  "$example_dir/prepare.sh"
grep -Fq 'bmc_admin_pci_slot=00:03.0' "$example_dir/bmc/first-boot.sh"
grep -Fq 'bmc_admin_pci_slot=01:00.0' "$example_dir/bmc/first-boot.sh"
grep -Fq '. "$example_dir/host-platform.sh"' "$example_dir/verify.sh"
grep -Fq 'if [ "$NICO_LOCAL_HOST_ARCH" = x86_64 ]; then' \
  "$example_dir/verify.sh"
grep -Fq 'test ! -e /forge-boot-artifacts/blobs/internal/x86_64' \
  "$example_dir/verify.sh"

printf 'NICo-local DPF selects native control-plane, tenant-host, and BMC images.\n'
