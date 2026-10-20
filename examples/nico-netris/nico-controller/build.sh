#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 2 ]] || { echo 'usage: build.sh PREPARED_INPUT_DIRECTORY CNI_ARTIFACT_DIRECTORY' >&2; exit 2; }
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$directory/../../.." && pwd)
inputs=$(realpath "$1")
cni=$(realpath "$2")
[[ $(uname -m) == aarch64 ]] || { echo 'The NICo controller build requires native ARM64.' >&2; exit 1; }
client=$(readlink -f "$(command -v vm)")
pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
[[ $pid != 0 && $(readlink -f "/proc/$pid/exe") == "$client" ]] || {
  echo 'The installed vm client must match its running daemon.' >&2; exit 1;
}
cmp --silent "$client" "/proc/$pid/exe"
[[ -r /dev/kvm && -w /dev/kvm ]] || { echo 'KVM is not accessible.' >&2; exit 1; }
available=$(awk '/^MemAvailable:/ {print $2}' /proc/meminfo)
if (( available < 36 * 1024 * 1024 )); then
  echo "NICo build needs 32 GiB guest RAM plus 4 GiB headroom; only $available KiB is available." >&2
  exit 1
fi
for file in topology.json native-doca-spec.json; do test -s "$inputs/$file"; done
for file in cni-image.tar.gz cni-image.ref cni-image.id; do test -s "$cni/$file"; done
[[ $(bash "$repo/library/nico/lab-arm64/build/cni-image/archive-config-id.sh" "$cni/cni-image.tar.gz") == "$(cat "$cni/cni-image.id")" ]]
# Never reuse an export from a previous selection of either input image.
staging=$(mktemp -d "$inputs/exports.XXXXXXXX")
trap 'rm -rf -- "$staging"' EXIT
vm image export --flatten nico-netris/dpu-os --output "$staging/dpu-image.vmi"
vm image export --flatten nico-netris/compute-os --output "$staging/host-image.vmi"
# Topology belongs to the runtime stack, not to the reusable image.
# Stage every imported payload and helper source before vm hashes the recipe.
PKR_VAR_nico_local_native_doca_spec="$inputs/native-doca-spec.json" \
PKR_VAR_nico_local_ovs_cni_artifacts="$cni" \
PKR_VAR_nico_local_dpu_image="$staging/dpu-image.vmi" \
PKR_VAR_nico_local_host_image="$staging/host-image.vmi" \
  bash "$directory/../build-image.sh" nico-netris/nico-controller-lab \
    "$repo/library/nico/lab-arm64/build" \
    --arg nico_build_cpus=16 --arg nico_build_memory_mib=32768

# A small final child packages example-owned startup and the default probes.
PKR_VAR_nico_shared_startup="$repo/examples/nico-local" \
  bash "$directory/../build-image.sh" nico-netris/nico-controller "$directory/build"
