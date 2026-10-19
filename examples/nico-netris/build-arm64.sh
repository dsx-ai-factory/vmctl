#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$example/../.." && pwd)
[[ $(uname -m) == aarch64 ]] || { echo 'This workflow requires native ARM64.' >&2; exit 1; }
client=$(readlink -f "$(command -v vm)")
pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
[[ $pid != 0 && $(readlink -f "/proc/$pid/exe") == "$client" ]] || {
  echo 'The installed vm client must match the running user daemon.' >&2; exit 1;
}
cmp --silent "$client" "/proc/$pid/exe"
[[ -r /dev/kvm && -w /dev/kvm ]] || { echo 'KVM is not accessible.' >&2; exit 1; }

# Parents must already exist. Pass hashes to record precisely selected inputs.
: "${NICO_NETRIS_UBUNTU_PARENT:=library/ubuntu-26.04-arm64:latest}"
build_image() { bash "$example/build-image.sh" "$@"; }
# Device descriptors require the boot ROM even when image layers are cached.
bash "$repo/devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh"
build_image nico-netris/compute-target "$repo/examples/nico-local/host/build" --arg nico_host_arch=aarch64
build_image nico-netris/dpu-target "$repo/examples/nico-local/dpu-target/build"
build_image nico-netris/nfs-storage "$example/nfs-storage/build" --arg "image_parent=$NICO_NETRIS_UBUNTU_PARENT"
build_image nico-netris/compute-os "$example/compute-os/build" --arg "image_parent=$NICO_NETRIS_UBUNTU_PARENT"
build_image nico-netris/bmc "$repo/examples/nico-local/bmc/build" --arg nico_bmc_arch=aarch64
build_image nico-netris/bmc-cached "$example/bmc-cached/build"
if [[ -n ${NICO_NETRIS_ARM_SWITCH_PAYLOAD:-} ]]; then
  PKR_VAR_payload_dir=$NICO_NETRIS_ARM_SWITCH_PAYLOAD build_image \
    nico-netris/arm-switch:nfs-r3-20261016 "$example/tests/arm-switch/build"
fi
echo 'ARM64 build stages completed. DPU payload reuse and controller/vendor qualification are separate steps.'
