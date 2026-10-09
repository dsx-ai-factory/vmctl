#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Export the unchanged vendor image in the example's existing artifact format.
set -euo pipefail
[[ $# == 1 && -d $1 ]] || { echo 'usage: export-stock.sh EMPTY_OUTPUT_DIRECTORY' >&2; exit 2; }
output=$(realpath -- "$1")
for file in cni-image.tar.gz cni-image.id cni-image.ref; do
  [[ ! -e $output/$file ]] || { echo "output already exists: $output/$file" >&2; exit 1; }
done
base=nvcr.io/nvidia/doca/ovs-cni-plugin@sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e
docker pull --platform linux/arm64 "$base"
platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$base")
[[ $platform == linux/arm64 ]] || { echo 'vendor CNI image must be linux/arm64' >&2; exit 1; }
# This tag satisfies the existing publisher; no layers or binaries are modified.
digest=${base##*@sha256:}
image=localhost/nico-local-ovs-cni:${digest:0:16}
docker tag "$base" "$image"
docker image save "$image" | gzip -1 > "$output/cni-image.tar.gz"
script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
id=$(bash "$script_dir/archive-config-id.sh" "$output/cni-image.tar.gz")
printf '%s\n' "$id" > "$output/cni-image.id"
printf '%s\n' "$image" > "$output/cni-image.ref"
echo "Exported unchanged vendor CNI: $base"
