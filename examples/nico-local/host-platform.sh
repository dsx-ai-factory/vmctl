#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

nico_local_select_host_platform() {
  host_architecture=${1:-$(uname -m)}
  case "$host_architecture" in
    x86_64|amd64)
      NICO_LOCAL_HOST_ARCH=x86_64
      NICO_LOCAL_IMAGE_ARCH=amd64
      NICO_LOCAL_HOST_FIRMWARE=/usr/share/ovmf/OVMF.fd
      ;;
    aarch64|arm64)
      NICO_LOCAL_HOST_ARCH=aarch64
      NICO_LOCAL_IMAGE_ARCH=arm64
      NICO_LOCAL_HOST_FIRMWARE=/usr/share/qemu-efi-aarch64/QEMU_EFI.fd
      ;;
    *)
      echo "NICo-local DPF does not support host architecture $host_architecture" >&2
      return 1
      ;;
  esac
  export NICO_LOCAL_HOST_ARCH NICO_LOCAL_IMAGE_ARCH NICO_LOCAL_HOST_FIRMWARE
}
