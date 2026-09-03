#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
. "$example_dir/host-platform.sh"

assert_platform() {
  requested=$1
  expected_arch=$2
  expected_firmware=$3
  nico_local_select_host_platform "$requested"
  [[ "$NICO_LOCAL_HOST_ARCH" == "$expected_arch" ]]
  [[ "$NICO_LOCAL_HOST_FIRMWARE" == "$expected_firmware" ]]
}

assert_platform x86_64 x86_64 /usr/share/ovmf/OVMF.fd
assert_platform amd64 x86_64 /usr/share/ovmf/OVMF.fd
assert_platform aarch64 aarch64 /usr/share/qemu-efi-aarch64/QEMU_EFI.fd
assert_platform arm64 aarch64 /usr/share/qemu-efi-aarch64/QEMU_EFI.fd

if nico_local_select_host_platform riscv64 2>/dev/null; then
  printf 'NICo-local accepted an unsupported host architecture.\n' >&2
  exit 1
fi

host_recipe=$example_dir/host/Image.pkr.hcl
stack=$example_dir/vm.yaml
grep -Fq 'host_is_aarch64 = var.nico_host_arch == "aarch64"' "$host_recipe"
grep -Fq 'library/ubuntu-26.04-arm64:latest' "$host_recipe"
grep -Fq 'library/ubuntu-26.04-amd64:latest' "$host_recipe"
grep -Fq '"vm.arch"       = var.nico_host_arch' "$host_recipe"
[[ $(grep -Fc 'arch: host' "$stack") -eq 3 ]]
[[ $(grep -Fc 'firmware: host/output/host-firmware.fd' "$stack") -eq 3 ]]
grep -Fq 'PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH"' \
  "$example_dir/prepare.sh"
grep -Fq 'interface_for_pci_slot "$admin_pci_slot"' \
  "$example_dir/host/first-boot.sh"
grep -Fq 'admin_pci_slot=00:03.0' "$example_dir/host/first-boot.sh"
grep -Fq 'admin_pci_slot=01:00.0' "$example_dir/host/first-boot.sh"

printf 'NICo-local selects a native tenant-host image, firmware, and PCI layout.\n'
