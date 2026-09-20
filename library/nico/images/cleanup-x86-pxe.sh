#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 3 ]] || {
  echo "usage: $0 SOURCE_DIR OUTPUT_DIR CACHE_DIR" >&2
  exit 2
}

source_dir=$1
output_dir=$2
cache_dir=$3
static_dir=$source_dir/pxe/static/blobs/internal/x86_64

# Check the complete published bundle before removing any build files. The
# lab consumes OUTPUT_DIR and rebuilds its ARM installers from the PXE source.
for artifact in ipxe.efi scout.efi scout.squashfs; do
  if [[ ! -s "$output_dir/$artifact" ]]; then
    printf 'published NICo x86 PXE artifact is missing or empty\n  expected path: %s\n' \
      "$output_dir/$artifact" >&2
    exit 1
  fi
  if ! cmp -s -- "$static_dir/$artifact" "$output_dir/$artifact"; then
    printf 'published NICo x86 PXE artifact could not be verified\n  build artifact: %s\n  published artifact: %s\n  hint: publish an identical copy before cleaning the build files\n' \
      "$static_dir/$artifact" "$output_dir/$artifact" >&2
    exit 1
  fi
done

# Docker pruning cannot reclaim these bind-mounted Cargo/sccache files or
# mkosi's package cache. Drop them before this immutable layer is captured and
# before a child lab copies the PXE source tree. Keep the source and profiles.
rm -rf -- \
  "$cache_dir/cargo" \
  "$cache_dir/sccache" \
  "$source_dir/pxe/.mkosi-package-cache" \
  "$static_dir"
