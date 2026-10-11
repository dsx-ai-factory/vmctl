#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
repo=$(cd -- "$example/../.." && pwd)
"$example/scripts/check-host.sh"
[[ $# == 1 ]] || { echo 'Usage: build-provisioning.sh OUTPUT_DIRECTORY' >&2; exit 2; }
[[ ! -e $1 ]] || { printf 'Output already exists: %s\n' "$1" >&2; exit 1; }
mkdir -p -- "$1"
output=$(cd -- "$1" && pwd)
inputs=$(mktemp -d)
trap 'rm -rf -- "$inputs"' EXIT
source "$repo/library/nico/source.env"
cd "$repo"
for name in installer-media firmware-installer bmc-proxy; do
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$inputs/$name" "./examples/nico-local/src/$name"
done
install -m 0755 "$inputs/bmc-proxy" "$output/bmc-proxy"
vm image export --flatten dpf/dpu-os:latest --output "$inputs/dpu.vmi"
PKR_VAR_dpu_archive="$inputs/dpu.vmi" \
PKR_VAR_installer_media="$inputs/installer-media" \
PKR_VAR_firmware_installer="$inputs/firmware-installer" \
PKR_VAR_artifact_directory="$output" \
PKR_VAR_nico_revision="$NICO_UPSTREAM_COMMIT" \
  vm build --no-cache -t dpf/provisioning-artifacts:latest "$example/images/provisioning"
(cd "$output" && sha256sum bmc-proxy dpu.bfb dpu-installer-template.img >SHA256SUMS)
printf 'DPF provisioning artifacts: %s\n' "$output"
