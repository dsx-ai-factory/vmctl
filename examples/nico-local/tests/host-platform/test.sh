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

printf 'NICo host architecture selection passed.\n'
